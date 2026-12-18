package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/store"
)

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	needsSetup := s.setupToken != ""
	s.setupMu.Unlock()
	st := AuthStatus{NeedsSetup: needsSetup}
	if u, ok := s.currentUser(r); ok {
		st.User = &u
	}
	writeJSON(w, http.StatusOK, st)
}

// setup creates the first admin. It needs the one-time token printed in the
// server log, so the first person to reach the page on the LAN cannot claim
// the instance.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ip := clientIP(r)
	if s.ipLimiter.Blocked(ip) {
		writeErr(w, http.StatusTooManyRequests, "Too many attempts; try again later")
		return
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupToken == "" {
		writeErr(w, http.StatusConflict, "The administrator has already been created")
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.Token)), []byte(s.setupToken)) != 1 {
		s.ipLimiter.Fail(ip)
		writeErr(w, http.StatusForbidden, "The setup code is wrong. Find it in the server log (docker compose logs server)")
		return
	}
	if err := firstErr(auth.ValidateUsername(req.Username), auth.ValidatePassword(req.Password)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.internal(w, err)
		return
	}
	u, err := s.Store.CreateUser(r.Context(), req.Username, hash, auth.RoleAdmin)
	if err != nil {
		s.internal(w, err)
		return
	}
	s.setupToken = ""
	s.Log.Info("admin account created", "username", u.Username)
	if err := s.startSession(w, r, u); err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, AuthStatus{User: &u})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ip := clientIP(r)
	key := ip + "|" + strings.ToLower(strings.TrimSpace(req.Username))
	if s.loginLimiter.Blocked(key) || s.ipLimiter.Blocked(ip) {
		writeErr(w, http.StatusTooManyRequests, "Too many failed sign-ins; try again in 15 minutes")
		return
	}
	rec, err := s.Store.GetUserByUsername(r.Context(), strings.TrimSpace(req.Username))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, err)
		return
	}
	// Hash even for unknown users so timing does not reveal which exist.
	hash := rec.PasswordHash
	if hash == "" {
		hash = dummyHash
	}
	if !auth.CheckPassword(hash, req.Password) || err != nil || rec.Disabled {
		s.loginLimiter.Fail(key)
		s.ipLimiter.Fail(ip)
		writeErr(w, http.StatusUnauthorized, "Wrong username or password")
		return
	}
	s.loginLimiter.Reset(key)
	if err := s.startSession(w, r, rec.User); err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, AuthStatus{User: &rec.User})
}

var dummyHash, _ = auth.HashPassword("dummy-password-for-timing")

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u auth.User) error {
	token, hash, err := auth.NewToken()
	if err != nil {
		return err
	}
	expires := time.Now().Add(sessionTTL)
	if err := s.Store.CreateSession(r.Context(), hash, u.ID, expires); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r),
	})
	return nil
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.Store.DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req ChangePasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	rec, err := s.Store.GetUserByUsername(r.Context(), u.Username)
	if err != nil {
		s.internal(w, err)
		return
	}
	if !auth.CheckPassword(rec.PasswordHash, req.Current) {
		writeErr(w, http.StatusForbidden, "The current password is wrong")
		return
	}
	if err := auth.ValidatePassword(req.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.New)
	if err != nil {
		s.internal(w, err)
		return
	}
	// Signs out every session, including this one.
	if err := s.Store.SetUserPassword(r.Context(), u.ID, hash); err != nil {
		s.internal(w, err)
		return
	}
	if err := s.startSession(w, r, u); err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- users (admin) ----

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, _ auth.User) {
	users, err := s.Store.ListUsers(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req CreateUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if err := firstErr(auth.ValidateUsername(req.Username), auth.ValidatePassword(req.Password)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !auth.ValidRole(string(req.Role)) {
		writeErr(w, http.StatusBadRequest, "Invalid role")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.internal(w, err)
		return
	}
	u, err := s.Store.CreateUser(r.Context(), req.Username, hash, req.Role)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "That username is taken")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, me auth.User) {
	var req UpdateUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if !auth.ValidRole(string(req.Role)) {
		writeErr(w, http.StatusBadRequest, "Invalid role")
		return
	}
	target, err := s.Store.GetUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "User not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	losingAdmin := target.Role == auth.RoleAdmin && !target.Disabled && (req.Role != auth.RoleAdmin || req.Disabled)
	if losingAdmin {
		if ok, err := s.otherAdminExists(r); err != nil {
			s.internal(w, err)
			return
		} else if !ok {
			writeErr(w, http.StatusConflict, "At least one active administrator must remain")
			return
		}
	}
	if id == me.ID && req.Disabled {
		writeErr(w, http.StatusConflict, "You cannot disable your own account")
		return
	}
	if req.Password != "" {
		if err := auth.ValidatePassword(req.Password); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			s.internal(w, err)
			return
		}
		if err := s.Store.SetUserPassword(r.Context(), id, hash); err != nil {
			s.internal(w, err)
			return
		}
	}
	u, err := s.Store.UpdateUser(r.Context(), id, req.Role, req.Disabled)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) otherAdminExists(r *http.Request) (bool, error) {
	n, err := s.Store.CountActiveAdmins(r.Context())
	return n > 1, err
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, me auth.User) {
	id := r.PathValue("id")
	if id == me.ID {
		writeErr(w, http.StatusConflict, "You cannot delete your own account")
		return
	}
	target, err := s.Store.GetUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "User not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	if target.Role == auth.RoleAdmin && !target.Disabled {
		if ok, err := s.otherAdminExists(r); err != nil || !ok {
			writeErr(w, http.StatusConflict, "At least one active administrator must remain")
			return
		}
	}
	if err := s.Store.DeleteUser(r.Context(), id); err != nil {
		s.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
