package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"watchdogd/internal/config"
	"watchdogd/internal/manager"
)

type Server struct {
	cfg config.DaemonConfig
	mgr *manager.Manager
}

func New(cfg config.DaemonConfig, mgr *manager.Manager) *Server { return &Server{cfg: cfg, mgr: mgr} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/services", s.auth(s.services))
	mux.HandleFunc("/api/services/", s.auth(s.serviceAction))
	mux.HandleFunc("/api/reload", s.auth(s.reload))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.APIToken != "" {
			got := r.Header.Get("Authorization")
			if got != "Bearer "+s.cfg.APIToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter) { writeJSON(w, 200, map[string]any{"ok": true}) }
func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
}

func (s *Server) services(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/services" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, 200, s.mgr.List())
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.mgr.Reload(); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeOK(w)
}

func (s *Server) serviceAction(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/services/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	name := parts[0]
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		st, ok := s.mgr.Get(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, st)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	action := strings.Join(parts[1:], "/")
	var err error
	switch action {
	case "restart":
		err = s.mgr.Restart(name, "api request")
	case "maintenance/on":
		err = s.mgr.SetMaintenance(name, true)
	case "maintenance/off":
		err = s.mgr.SetMaintenance(name, false)
	case "fatal/clear":
		err = s.mgr.ClearFatal(name)
	case "check":
		go s.mgr.CheckOne(name)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeOK(w)
}
