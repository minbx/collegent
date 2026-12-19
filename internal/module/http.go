package module

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/minbx/collegent/internal/auth"
)

// Handler serves a signed-in user.
type Handler func(w http.ResponseWriter, r *http.Request, u auth.User)

// HTTP is what the API server lends a module for its routes: the guards
// every route goes through and the checks routes share.
type HTTP interface {
	Viewer(Handler) http.HandlerFunc
	Operator(Handler) http.HandlerFunc
	Admin(Handler) http.HandlerFunc
	// Internal logs err and answers 500.
	Internal(w http.ResponseWriter, err error)
	// ProjectFilter reads ?project= for a list ("" = every project).
	ProjectFilter(w http.ResponseWriter, r *http.Request) (string, bool)
	// ProjectFor resolves the project something new goes in.
	ProjectFor(w http.ResponseWriter, r *http.Request, id string) (string, bool)
	// ConfirmPassword checks the signed-in user's password again, for
	// actions that need it (exporting a key).
	ConfirmPassword(ctx context.Context, u auth.User, password string) (bool, error)
}

// RouteProvider serves HTTP routes. Each route is registered on mux with
// mux.HandleFunc and one of h's guards, like the API's own.
type RouteProvider interface {
	Module
	Routes(mux *http.ServeMux, h HTTP)
}

// WriteJSON answers with v as JSON.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteErr answers with {"error": msg}. msg is English; the web client
// translates it.
func WriteErr(w http.ResponseWriter, status int, msg string) {
	WriteJSON(w, status, struct {
		Error string `json:"error"`
	}{msg})
}

// DecodeBody reads a JSON body of at most 1 MiB into v, answering 400 when it
// cannot.
func DecodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		WriteErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}
