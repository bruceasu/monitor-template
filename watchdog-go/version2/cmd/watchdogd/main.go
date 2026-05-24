package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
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
)

type Config struct {
	Name                 string `json:"name"`
	Mode                 string `json:"mode"`
	Enabled              bool   `json:"enabled"`
	RestartCommand       string `json:"restart_command"`
	StartCommand         string `json:"start_command"`
	StopCommand          string `json:"stop_command"`
	CheckIntervalSeconds int    `json:"check_interval_seconds"`
	StartupGraceSeconds  int    `json:"startup_grace_seconds"`
	FailureThreshold     int    `json:"failure_threshold"`
	RestartCooldown      int    `json:"restart_cooldown"`
	MaxRestartsPerHour   int    `json:"max_restarts_per_hour"`
	ProcessKeyword       string `json:"process_keyword"`
	PortEnabled          bool   `json:"port_enabled"`
	PortHost             string `json:"port_host"`
	Port                 string `json:"port"`
	HTTPEnabled          bool   `json:"http_enabled"`
	HTTPURL              string `json:"http_url"`
	HTTPTimeoutSeconds   int    `json:"http_timeout_seconds"`
}

type ServiceState struct {
	Name         string    `json:"name"`
	Mode         string    `json:"mode"`
	Enabled      bool      `json:"enabled"`
	Healthy      bool      `json:"healthy"`
	Status       string    `json:"status"`
	Maintenance  bool      `json:"maintenance"`
	Fatal        bool      `json:"fatal"`
	FailureCount int       `json:"failure_count"`
	RestartCount int       `json:"restart_count"`
	LastCheck    time.Time `json:"last_check"`
	LastRestart  time.Time `json:"last_restart,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	ConfigFile   string    `json:"config_file"`
}

type Service struct {
	mu           sync.Mutex
	cfg          Config
	configFile   string
	state        ServiceState
	restartTimes []time.Time
}

type Manager struct {
	mu         sync.RWMutex
	services   map[string]*Service
	confDir    string
	runtimeDir string
	stateFile  string
	httpClient *http.Client
}

func main() {
	confDir := flag.String("conf-dir", "/opt/watchdog/conf.d", "directory containing service config files")
	runtimeDir := flag.String("runtime-dir", "/opt/watchdog/runtime", "runtime directory for maintenance/fatal flags")
	stateFile := flag.String("state-file", "/opt/watchdog/state/services.json", "state output json file")
	listen := flag.String("listen", "127.0.0.1:18080", "REST API listen address")
	logFile := flag.String("log-file", "/opt/watchdog/logs/watchdogd.log", "log file path")
	flag.Parse()

	if err := initLog(*logFile); err != nil {
		fmt.Fprintf(os.Stderr, "init log failed: %v\n", err)
		os.Exit(1)
	}

	m := &Manager{
		services:   map[string]*Service{},
		confDir:    *confDir,
		runtimeDir: *runtimeDir,
		stateFile:  *stateFile,
		httpClient: &http.Client{Timeout: 3 * time.Second},
	}
	if err := m.Reload(); err != nil {
		log.Printf("initial reload failed: %v", err)
	}

	go m.loop()
	go m.persistLoop()

	mux := http.NewServeMux()
	m.registerRoutes(mux)

	log.Printf("watchdogd listening on %s", *listen)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}

func initLog(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	log.SetOutput(io.MultiWriter(os.Stdout, f))
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	return nil
}

func (m *Manager) Reload() error {
	files, err := filepath.Glob(filepath.Join(m.confDir, "*.conf"))
	if err != nil {
		return err
	}
	sort.Strings(files)

	next := map[string]*Service{}
	var errs []string
	for _, f := range files {
		cfg, err := parseConfig(f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f, err))
			continue
		}
		if cfg.Name == "" {
			errs = append(errs, fmt.Sprintf("%s: NAME is required", f))
			continue
		}
		svc := &Service{cfg: cfg, configFile: f}
		svc.state = ServiceState{Name: cfg.Name, Mode: cfg.Mode, Enabled: cfg.Enabled, Status: "UNKNOWN", ConfigFile: f}

		m.mu.RLock()
		old := m.services[cfg.Name]
		m.mu.RUnlock()
		if old != nil {
			old.mu.Lock()
			svc.state = old.state
			svc.restartTimes = old.restartTimes
			svc.state.Mode = cfg.Mode
			svc.state.Enabled = cfg.Enabled
			svc.state.ConfigFile = f
			old.mu.Unlock()
		}
		next[cfg.Name] = svc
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

func parseConfig(path string) (Config, error) {
	cfg := Config{
		Enabled:              true,
		Mode:                 "legacy",
		CheckIntervalSeconds: 15,
		StartupGraceSeconds:  60,
		FailureThreshold:     3,
		RestartCooldown:      60,
		MaxRestartsPerHour:   5,
		PortHost:             "127.0.0.1",
		HTTPTimeoutSeconds:   3,
	}
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(parts[0])
		v := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		switch k {
		case "NAME":
			cfg.Name = v
		case "MODE":
			cfg.Mode = strings.ToLower(v)
		case "ENABLED":
			cfg.Enabled = parseBool(v, true)
		case "RESTART_COMMAND":
			cfg.RestartCommand = v
		case "START_COMMAND":
			cfg.StartCommand = v
		case "STOP_COMMAND":
			cfg.StopCommand = v
		case "CHECK_INTERVAL":
			cfg.CheckIntervalSeconds = parseInt(v, cfg.CheckIntervalSeconds)
		case "STARTUP_GRACE_SECONDS":
			cfg.StartupGraceSeconds = parseInt(v, cfg.StartupGraceSeconds)
		case "FAILURE_THRESHOLD":
			cfg.FailureThreshold = parseInt(v, cfg.FailureThreshold)
		case "RESTART_COOLDOWN":
			cfg.RestartCooldown = parseInt(v, cfg.RestartCooldown)
		case "MAX_RESTART_PER_HOUR":
			cfg.MaxRestartsPerHour = parseInt(v, cfg.MaxRestartsPerHour)
		case "PROCESS_KEYWORD":
			cfg.ProcessKeyword = v
		case "PORT_ENABLED":
			cfg.PortEnabled = parseBool(v, false)
		case "PORT_HOST":
			cfg.PortHost = v
		case "PORT":
			cfg.Port = v
		case "HTTP_ENABLED":
			cfg.HTTPEnabled = parseBool(v, false)
		case "HTTP_URL":
			cfg.HTTPURL = v
		case "HTTP_TIMEOUT_SECONDS":
			cfg.HTTPTimeoutSeconds = parseInt(v, cfg.HTTPTimeoutSeconds)
		}
	}
	if sc.Err() != nil {
		return cfg, sc.Err()
	}
	if cfg.Mode == "modern" && cfg.HTTPEnabled && cfg.HTTPURL == "" {
		return cfg, fmt.Errorf("HTTP_URL is required when MODE=modern and HTTP_ENABLED=true")
	}
	if cfg.RestartCommand == "" {
		cfg.RestartCommand = "systemctl restart " + cfg.Name
	}
	return cfg, nil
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

func (m *Manager) loop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		m.mu.RLock()
		services := make([]*Service, 0, len(m.services))
		for _, svc := range m.services {
			services = append(services, svc)
		}
		m.mu.RUnlock()
		for _, svc := range services {
			go m.tickService(svc)
		}
	}
}

func (m *Manager) tickService(s *Service) {
	s.mu.Lock()
	if !s.cfg.Enabled {
		s.state.Status = "DISABLED"
		s.mu.Unlock()
		return
	}
	last := s.state.LastCheck
	interval := time.Duration(s.cfg.CheckIntervalSeconds) * time.Second
	if !last.IsZero() && time.Since(last) < interval {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	m.checkService(s)
}

func (m *Manager) checkService(s *Service) {
	s.mu.Lock()
	cfg := s.cfg
	s.state.Maintenance = m.flagExists("maintenance", cfg.Name)
	s.state.Fatal = m.flagExists("fatal", cfg.Name)
	if s.state.Maintenance {
		s.state.Status = "MAINTENANCE"
		s.state.LastCheck = time.Now()
		s.mu.Unlock()
		return
	}
	if s.state.Fatal {
		s.state.Status = "FATAL"
		s.state.LastCheck = time.Now()
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	err := m.health(cfg)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.state.LastCheck = now
	s.state.Maintenance = m.flagExists("maintenance", cfg.Name)
	s.state.Fatal = m.flagExists("fatal", cfg.Name)

	if err == nil {
		s.state.Healthy = true
		s.state.Status = "RUNNING"
		s.state.FailureCount = 0
		s.state.LastError = ""
		return
	}

	s.state.Healthy = false
	s.state.LastError = err.Error()
	s.state.FailureCount++
	s.state.Status = "UNHEALTHY"
	log.Printf("%s health failed: %s count=%d", cfg.Name, err, s.state.FailureCount)

	if s.state.FailureCount >= cfg.FailureThreshold {
		s.state.FailureCount = 0
		go m.restartService(cfg.Name, "health check failed")
	}
}

func (m *Manager) health(cfg Config) error {
	if cfg.ProcessKeyword != "" {
		if err := checkProcess(cfg.ProcessKeyword); err != nil {
			return err
		}
	}
	if cfg.PortEnabled {
		if err := checkPort(cfg.PortHost, cfg.Port, 3*time.Second); err != nil {
			return err
		}
	}
	if cfg.Mode == "modern" && cfg.HTTPEnabled {
		if err := checkHTTP(cfg.HTTPURL, time.Duration(cfg.HTTPTimeoutSeconds)*time.Second, m.httpClient); err != nil {
			return err
		}
	}
	return nil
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

func checkPort(host, port string, timeout time.Duration) error {
	if port == "" {
		return fmt.Errorf("port is empty")
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return fmt.Errorf("port check failed %s:%s: %w", host, port, err)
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

func (m *Manager) restartService(name, reason string) error {
	m.mu.RLock()
	s := m.services[name]
	m.mu.RUnlock()
	if s == nil {
		return fmt.Errorf("service not found: %s", name)
	}

	s.mu.Lock()
	cfg := s.cfg
	if m.flagExists("maintenance", name) {
		s.state.Status = "MAINTENANCE"
		s.mu.Unlock()
		return nil
	}
	if m.flagExists("fatal", name) {
		s.state.Status = "FATAL"
		s.mu.Unlock()
		return nil
	}
	if !restartAllowedLocked(s, cfg, m.runtimeDir) {
		s.state.Fatal = true
		s.state.Status = "FATAL"
		s.mu.Unlock()
		return fmt.Errorf("restart not allowed")
	}
	s.state.Status = "RESTARTING"
	s.mu.Unlock()

	log.Printf("restarting %s: %s", name, reason)
	cmd := exec.Command("/bin/sh", "-c", cfg.RestartCommand)
	out, err := cmd.CombinedOutput()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.restartTimes = append(s.restartTimes, time.Now())
	s.state.RestartCount++
	s.state.LastRestart = time.Now()
	if err != nil {
		s.state.LastError = fmt.Sprintf("restart failed: %v output=%s", err, strings.TrimSpace(string(out)))
		s.state.Status = "UNHEALTHY"
		log.Printf("restart failed %s: %s", name, s.state.LastError)
		return err
	}
	s.state.LastError = ""
	s.state.Status = "STARTING"
	log.Printf("restart success %s", name)
	return nil
}

func restartAllowedLocked(s *Service, cfg Config, runtimeDir string) bool {
	now := time.Now()
	cutoff := now.Add(-1 * time.Hour)
	recent := s.restartTimes[:0]
	for _, t := range s.restartTimes {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	s.restartTimes = recent

	if len(s.restartTimes) >= cfg.MaxRestartsPerHour {
		fatalPath := filepath.Join(runtimeDir, "fatal", cfg.Name+".flag")
		_ = os.MkdirAll(filepath.Dir(fatalPath), 0755)
		_ = os.WriteFile(fatalPath, []byte("restart storm detected\n"), 0644)
		log.Printf("%s entered fatal: restart storm", cfg.Name)
		return false
	}
	if len(s.restartTimes) > 0 {
		last := s.restartTimes[len(s.restartTimes)-1]
		if now.Before(last.Add(time.Duration(cfg.RestartCooldown) * time.Second)) {
			log.Printf("%s restart skipped due to cooldown", cfg.Name)
			return false
		}
	}
	return true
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

func (m *Manager) snapshot() []ServiceState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.services))
	for name := range m.services {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ServiceState, 0, len(names))
	for _, name := range names {
		s := m.services[name]
		s.mu.Lock()
		st := s.state
		st.Maintenance = m.flagExists("maintenance", name)
		st.Fatal = m.flagExists("fatal", name)
		s.mu.Unlock()
		out = append(out, st)
	}
	return out
}

func (m *Manager) getState(name string) (ServiceState, bool) {
	m.mu.RLock()
	s := m.services[name]
	m.mu.RUnlock()
	if s == nil {
		return ServiceState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Maintenance = m.flagExists("maintenance", name)
	st.Fatal = m.flagExists("fatal", name)
	return st, true
}

func (m *Manager) persistLoop() {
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

func (m *Manager) registerRoutes(mux *http.ServeMux) {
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
