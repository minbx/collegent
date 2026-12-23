package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
)

// Handler exposes the service over HTTP inside the compose network. The
// manager is looked up per request: the admin can switch modes while it runs.
func Handler(svc *Service, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) { reply(w, svc.Manager().Status(r.Context()), nil) })
	mux.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
			reply(w, nil, fmt.Errorf("%w: %v", ErrInvalid, err))
			return
		}
		if err := svc.SetMode(r.Context(), in.Mode); err != nil {
			reply(w, nil, err)
			return
		}
		log.Info("mode changed", "mode", svc.Mode(), "status", svc.Manager().Status(r.Context()))
		reply(w, map[string]string{"mode": svc.Mode()}, nil)
	})
	mux.HandleFunc("POST /exec", func(w http.ResponseWriter, r *http.Request) {
		var req ExecRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().Exec(r.Context(), req)
			if err == nil {
				log.Info("exec", "run", req.Run, "agent", req.Agent, "exit", res.ExitCode, "ms", res.DurationMS)
			}
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /files/read", func(w http.ResponseWriter, r *http.Request) {
		var req ReadRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().Read(r.Context(), req)
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /files/write", func(w http.ResponseWriter, r *http.Request) {
		var req WriteRequest
		if decode(w, r, &req) {
			p, err := svc.Manager().Write(r.Context(), req)
			reply(w, map[string]string{"path": p}, err)
		}
	})
	mux.HandleFunc("POST /files/delete", func(w http.ResponseWriter, r *http.Request) {
		var req DeleteRequest
		if decode(w, r, &req) {
			reply(w, map[string]bool{"ok": true}, svc.Manager().Delete(r.Context(), req))
		}
	})
	mux.HandleFunc("POST /files/list", func(w http.ResponseWriter, r *http.Request) {
		var req ListRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().List(r.Context(), req)
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /import", func(w http.ResponseWriter, r *http.Request) {
		var req ImportRequest
		if decode(w, r, &req) {
			p, err := svc.Manager().Import(r.Context(), req)
			reply(w, map[string]string{"path": p}, err)
		}
	})
	mux.HandleFunc("POST /search", func(w http.ResponseWriter, r *http.Request) {
		var req SearchRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().Search(r.Context(), req)
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /extract", func(w http.ResponseWriter, r *http.Request) {
		var req ExtractRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().Extract(r.Context(), req)
			if err == nil {
				log.Info("extract", "name", req.Name, "bytes", len(req.Data), "chars", res.Chars, "error", res.Error)
			}
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /tools", func(w http.ResponseWriter, r *http.Request) {
		var req ToolsRequest
		if decode(w, r, &req) {
			res, err := svc.Manager().Tools(r.Context(), req)
			reply(w, res, err)
		}
	})
	mux.HandleFunc("POST /runs/{run}/release", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, svc.Manager().Release(r.Context(), r.PathValue("run")))
	})
	mux.HandleFunc("POST /runs/{run}/purge", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, svc.Manager().Purge(r.Context(), r.PathValue("run")))
	})
	mux.HandleFunc("POST /runs/{run}/copy-nas", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			From string `json:"from"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
			reply(w, nil, fmt.Errorf("%w: %v", ErrInvalid, err))
			return
		}
		n, err := svc.Manager().CopyNAS(r.Context(), in.From, r.PathValue("run"))
		reply(w, map[string]int{"files": n}, err)
	})
	mux.HandleFunc("GET /runs/{run}/tree", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.Manager().Tree(r.Context(), r.PathValue("run"))
		reply(w, res, err)
	})
	mux.HandleFunc("GET /runs/{run}/raw", func(w http.ResponseWriter, r *http.Request) {
		m := svc.Manager()
		f, st, err := m.Open(r.PathValue("run"), r.URL.Query().Get("path"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer f.Close()
		ct := mime.TypeByExtension(path.Ext(st.Name()))
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
		_, _ = io.Copy(w, f)
	})
	return mux
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(v); err != nil {
		reply(w, nil, ErrInvalid)
		return false
	}
	return true
}

// ErrorBody is what the service returns for a failed request.
type ErrorBody struct {
	Error string `json:"error"`
	Kind  string `json:"kind"` // invalid | denied | not_found | busy | internal
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		status, kind := http.StatusInternalServerError, "internal"
		switch {
		case errors.Is(err, ErrInvalid):
			status, kind = http.StatusBadRequest, "invalid"
		case errors.Is(err, ErrDenied):
			status, kind = http.StatusForbidden, "denied"
		case errors.Is(err, ErrNotFound):
			status, kind = http.StatusNotFound, "not_found"
		case errors.Is(err, ErrBusy):
			status, kind = http.StatusServiceUnavailable, "busy"
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(ErrorBody{Error: err.Error(), Kind: kind})
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}
