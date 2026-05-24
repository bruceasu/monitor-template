package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"watchdogd/internal/config"
)

type Manager struct {
	mu         sync.RWMutex
	services   map[string]*config.Service
	confDir    string
	runtimeDir string
	stateFile  string
	httpClient *http.Client
}

func New(cfg config.DaemonConfig) *Manager {
	_ = os.MkdirAll(filepath.Dir(cfg.LogFile), 0755)
	_ = os.MkdirAll(filepath.Join(cfg.RuntimeDir, "maintenance"), 0755)
	_ = os.MkdirAll(filepath.Join(cfg.RuntimeDir, "fatal"), 0755)
	_ = os.MkdirAll(filepath.Dir(cfg.StateFile), 0755)

	return &Manager{
		services:   map[string]*config.Service{},
		confDir:    cfg.ConfDir,
		runtimeDir: cfg.RuntimeDir,
		stateFile:  cfg.StateFile,
		httpClient: &http.Client{Timeout: 3 * time.Second},
	}
}

func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func parseInt(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

func (m *Manager) Reload() error {
	// map[string]Config
	configs, err := config.LoadServices((m.confDir))
	if err != nil {
		return fmt.Errorf("failed to load service configs: %w", err)
	}
	next := map[string]*config.Service{}
	var errs []string
	for name, cfg := range configs {

		svc := &config.Service{Cfg: cfg, ConfigFile: cfg.ConfigFile}
		svc.State = config.ServiceState{Name: cfg.Name, Mode: cfg.Mode, Enabled: cfg.Enabled, Status: "UNKNOWN", ConfigFile: cfg.ConfigFile}

		m.mu.RLock()
		old := m.services[name]
		m.mu.RUnlock()
		if old != nil {
			old.MU.Lock()
			svc.State = old.State
			svc.RestartTimes = old.RestartTimes
			svc.State.Mode = cfg.Mode
			svc.State.Enabled = cfg.Enabled
			svc.State.ConfigFile = cfg.ConfigFile
			old.MU.Unlock()
		}
		next[name] = svc
	}

	m.mu.Lock()
	m.services = next
	m.mu.Unlock()

	log.Printf("reload completed: %d service(s)", len(next))
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (m *Manager) Loop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Println("shutting down manager")
			return
		case <-ticker.C:
			m.mu.RLock()
			services := make([]*config.Service, 0, len(m.services))
			for _, svc := range m.services {
				services = append(services, svc)
			}
			m.mu.RUnlock()
			for _, svc := range services {
				go m.tickService(svc)
			}
		}

	}
}

func (m *Manager) tickService(s *config.Service) {
	s.MU.Lock()
	if !s.Cfg.Enabled {
		s.State.Status = "DISABLED"
		s.MU.Unlock()
		return
	}
	last := s.State.LastCheck
	interval := time.Duration(s.Cfg.CheckIntervalSeconds) * time.Second
	if !last.IsZero() && time.Since(last) < interval {
		s.MU.Unlock()
		return
	}
	s.MU.Unlock()
	m.checkService(s)
}

func (m *Manager) checkService(s *config.Service) {
	s.MU.Lock()
	cfg := s.Cfg
	s.State.Maintenance = m.flagExists("maintenance", cfg.Name)
	s.State.Fatal = m.flagExists("fatal", cfg.Name)
	if s.State.Maintenance {
		s.State.Status = "MAINTENANCE"
		s.State.LastCheck = time.Now()
		s.MU.Unlock()
		return
	}
	if s.State.Fatal {
		s.State.Status = "FATAL"
		s.State.LastCheck = time.Now()
		s.MU.Unlock()
		return
	}
	s.MU.Unlock()

	err := m.health(cfg)

	s.MU.Lock()
	defer s.MU.Unlock()
	now := time.Now()
	s.State.LastCheck = now
	s.State.Maintenance = m.flagExists("maintenance", cfg.Name)
	s.State.Fatal = m.flagExists("fatal", cfg.Name)

	if err == nil {
		s.State.Healthy = true
		s.State.Status = "RUNNING"
		s.State.FailureCount = 0
		s.State.LastError = ""
		return
	}

	s.State.Healthy = false
	s.State.LastError = err.Error()
	s.State.FailureCount++
	s.State.Status = "UNHEALTHY"
	log.Printf("%s health failed: %s count=%d", cfg.Name, err, s.State.FailureCount)

	if s.State.FailureCount >= cfg.FailureThreshold {
		s.State.FailureCount = 0
		go m.restartService(cfg.Name, "health check failed")
	}
}

func (m *Manager) health(cfg config.Config) error {
	if cfg.Process.Keyword != "" {
		if err := checkProcess(cfg.Process.Keyword); err != nil {
			return err
		}
	}
	if cfg.Port.Enabled {
		if err := checkPort(cfg.Port.Host, cfg.Port.Port, 3*time.Second); err != nil {
			return err
		}
	}
	if cfg.Mode == "modern" && cfg.HTTP.Enabled {
		if err := checkHTTP(cfg.HTTP.URL, time.Duration(cfg.HTTP.TimeoutSeconds)*time.Second, m.httpClient); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) restartService(name, reason string) error {
	m.mu.RLock()
	s := m.services[name]
	m.mu.RUnlock()
	if s == nil {
		return fmt.Errorf("service not found: %s", name)
	}

	s.MU.Lock()
	cfg := s.Cfg
	if m.flagExists("maintenance", name) {
		s.State.Status = "MAINTENANCE"
		s.MU.Unlock()
		return nil
	}
	if m.flagExists("fatal", name) {
		s.State.Status = "FATAL"
		s.MU.Unlock()
		return nil
	}
	if !restartAllowedLocked(s, cfg, m.runtimeDir) {
		s.State.Fatal = true
		s.State.Status = "FATAL"
		s.MU.Unlock()
		return fmt.Errorf("restart not allowed")
	}
	s.State.Status = "RESTARTING"
	s.MU.Unlock()

	log.Printf("restarting %s: %s", name, reason)
	cmd := exec.Command("/bin/sh", "-c", cfg.RestartCommand)
	out, err := cmd.CombinedOutput()

	s.MU.Lock()
	defer s.MU.Unlock()
	s.RestartTimes = append(s.RestartTimes, time.Now())
	s.State.RestartCount++
	s.State.LastRestart = time.Now()
	if err != nil {
		s.State.LastError = fmt.Sprintf("restart failed: %v output=%s", err, strings.TrimSpace(string(out)))
		s.State.Status = "UNHEALTHY"
		log.Printf("restart failed %s: %s", name, s.State.LastError)
		return err
	}
	s.State.LastError = ""
	s.State.Status = "STARTING"
	log.Printf("restart success %s", name)
	return nil
}

func (m *Manager) flagExists(kind, name string) bool {
	p := filepath.Join(m.runtimeDir, kind, name+".flag")
	_, err := os.Stat(p)
	return err == nil
}

func (m *Manager) setFlag(kind, name, body string) error {
	p := filepath.Join(m.runtimeDir, kind, name+".flag")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(body), 0644)
}

func (m *Manager) clearFlag(kind, name string) error {
	p := filepath.Join(m.runtimeDir, kind, name+".flag")
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m *Manager) snapshot() []config.ServiceState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.services))
	for name := range m.services {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]config.ServiceState, 0, len(names))
	for _, name := range names {
		s := m.services[name]
		s.MU.Lock()
		st := s.State
		st.Maintenance = m.flagExists("maintenance", name)
		st.Fatal = m.flagExists("fatal", name)
		s.MU.Unlock()
		out = append(out, st)
	}
	return out
}

func (m *Manager) getState(name string) (config.ServiceState, bool) {
	m.mu.RLock()
	s := m.services[name]
	m.mu.RUnlock()
	if s == nil {
		return config.ServiceState{}, false
	}
	s.MU.Lock()
	defer s.MU.Unlock()
	st := s.State
	st.Maintenance = m.flagExists("maintenance", name)
	st.Fatal = m.flagExists("fatal", name)
	return st, true
}

func (m *Manager) PersistLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if err := m.persist(); err != nil {
			log.Printf("persist failed: %v", err)
		}
	}
}

func (m *Manager) persist() error {
	if err := os.MkdirAll(filepath.Dir(m.stateFile), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m.snapshot(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.stateFile, b, 0644)
}

func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/api/services", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, m.snapshot())
	})
	mux.HandleFunc("/api/reload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := m.Reload(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"status": "reloaded"})
	})
	mux.HandleFunc("/api/services/", m.handleService)
}

func (m *Manager) handleService(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/services/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	name := parts[0]

	if len(parts) == 1 && r.Method == http.MethodGet {
		st, ok := m.getState(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, st)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	action := strings.Join(parts[1:], "/")
	switch action {
	case "restart":
		if err := m.restartService(name, "manual api"); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"status": "restart requested"})
	case "maintenance/on":
		if err := m.setFlag("maintenance", name, "manual maintenance\n"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "maintenance on"})
	case "maintenance/off":
		if err := m.clearFlag("maintenance", name); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "maintenance off"})
	case "fatal/clear":
		if err := m.clearFlag("fatal", name); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "fatal cleared"})
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func checkProcess(keyword string) error {
	if keyword == "" {
		return nil
	}
	if err := exec.Command("pgrep", "-f", keyword).Run(); err != nil {
		return fmt.Errorf("process not found: %s", keyword)
	}
	return nil
}

func checkPort(host string, port int, timeout time.Duration) error {
	if port == 0 {
		return fmt.Errorf("port is empty")
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)), timeout)
	if err != nil {
		return fmt.Errorf("port check failed %s:%d: %w", host, port, err)
	}
	_ = conn.Close()
	return nil
}

func checkHTTP(url string, timeout time.Duration, base *http.Client) error {
	client := *base
	client.Timeout = timeout
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("http check failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http status=%d", resp.StatusCode)
	}
	return nil
}

func restartAllowedLocked(s *config.Service, cfg config.Config, runtimeDir string) bool {
	now := time.Now()
	cutoff := now.Add(-1 * time.Hour)
	recent := s.RestartTimes[:0]
	for _, t := range s.RestartTimes {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	s.RestartTimes = recent

	if len(s.RestartTimes) >= cfg.MaxRestartsPerHour {
		fatalPath := filepath.Join(runtimeDir, "fatal", cfg.Name+".flag")
		_ = os.MkdirAll(filepath.Dir(fatalPath), 0755)
		_ = os.WriteFile(fatalPath, []byte("restart storm detected\n"), 0644)
		log.Printf("%s entered fatal: restart storm", cfg.Name)
		return false
	}
	if len(s.RestartTimes) > 0 {
		last := s.RestartTimes[len(s.RestartTimes)-1]
		if now.Before(last.Add(time.Duration(cfg.RestartCooldown) * time.Second)) {
			log.Printf("%s restart skipped due to cooldown", cfg.Name)
			return false
		}
	}
	return true
}
