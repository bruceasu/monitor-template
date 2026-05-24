package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"watchdogd/internal/config"
)

type ServiceState struct {
	Name         string `json:"name"`
	Mode         string `json:"mode"`
	Healthy      bool   `json:"healthy"`
	Status       string `json:"status"`
	Maintenance  bool   `json:"maintenance"`
	Fatal        bool   `json:"fatal"`
	FailureCount int    `json:"failure_count"`
	RestartCount int    `json:"restart_count"`
	LastCheck    string `json:"last_check"`
	LastRestart  string `json:"last_restart"`
	LastError    string `json:"last_error"`
}

type service struct {
	cfg          config.ServiceConfig
	state        ServiceState
	restartTimes []time.Time
	nextCheck    time.Time
}

type Manager struct {
	mu       sync.Mutex
	cfg      config.DaemonConfig
	services map[string]*service
}

func New(cfg config.DaemonConfig) *Manager {
	_ = os.MkdirAll(filepath.Dir(cfg.LogFile), 0755)
	_ = os.MkdirAll(filepath.Join(cfg.RuntimeDir, "maintenance"), 0755)
	_ = os.MkdirAll(filepath.Join(cfg.RuntimeDir, "fatal"), 0755)
	_ = os.MkdirAll(filepath.Dir(cfg.StateFile), 0755)
	return &Manager{cfg: cfg, services: map[string]*service{}}
}

func (m *Manager) Log(msg string) {
	line := fmt.Sprintf("%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
	f, err := os.OpenFile(m.cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
}

func (m *Manager) Reload() error {
	cfgs, err := config.LoadServices(m.cfg.ConfDir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := map[string]*service{}
	now := time.Now()
	for name, cfg := range cfgs {
		if old, ok := m.services[name]; ok {
			old.cfg = cfg
			old.state.Mode = cfg.Mode
			next[name] = old
		} else {
			next[name] = &service{cfg: cfg, nextCheck: now, state: ServiceState{Name: name, Mode: cfg.Mode, Status: "unknown"}}
		}
	}
	m.services = next
	m.Log(fmt.Sprintf("reloaded %d service configs", len(next)))
	m.dumpStateLocked()
	return nil
}

func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.checkDue()
		}
	}
}

func (m *Manager) checkDue() {
	var names []string
	m.mu.Lock()
	now := time.Now()
	for name, svc := range m.services {
		if now.After(svc.nextCheck) || now.Equal(svc.nextCheck) {
			names = append(names, name)
		}
	}
	m.mu.Unlock()
	for _, n := range names {
		m.CheckOne(n)
	}
}

func (m *Manager) CheckOne(name string) {
	m.mu.Lock()
	svc, ok := m.services[name]
	if !ok {
		m.mu.Unlock()
		return
	}
	cfg := svc.cfg
	m.mu.Unlock()

	state, err := m.performCheck(cfg)
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()
	svc, ok = m.services[name]
	if !ok {
		return
	}
	svc.state.Name = name
	svc.state.Mode = cfg.Mode
	svc.state.LastCheck = now.Format(time.RFC3339)
	svc.state.Maintenance = m.flagExists("maintenance", name)
	svc.state.Fatal = m.flagExists("fatal", name)
	svc.nextCheck = now.Add(time.Duration(cfg.CheckInterval) * time.Second)

	if err == nil && state {
		svc.state.Healthy = true
		svc.state.Status = "running"
		svc.state.LastError = ""
		svc.state.FailureCount = 0
	} else {
		svc.state.Healthy = false
		svc.state.Status = "unhealthy"
		if err != nil {
			svc.state.LastError = err.Error()
		} else {
			svc.state.LastError = "health check failed"
		}
		svc.state.FailureCount++
		m.Log(fmt.Sprintf("%s health failed: %s", name, svc.state.LastError))
	}
	if !svc.state.Healthy && !svc.state.Maintenance && !svc.state.Fatal && svc.state.FailureCount >= cfg.FailureThreshold {
		m.restartLocked(svc, "health check threshold reached")
		svc.state.FailureCount = 0
	}
	m.cleanup(cfg)
	m.dumpStateLocked()
}

func (m *Manager) performCheck(cfg config.ServiceConfig) (bool, error) {
	if cfg.Process.Keyword != "" {
		if err := exec.Command("pgrep", "-f", cfg.Process.Keyword).Run(); err != nil {
			return false, fmt.Errorf("process not found: %s", cfg.Process.Keyword)
		}
	}
	if cfg.Port.Enabled {
		if cfg.Port.Port <= 0 {
			return false, errors.New("port enabled but port is invalid")
		}
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(cfg.Port.Host, fmt.Sprint(cfg.Port.Port)), 3*time.Second)
		if err != nil {
			return false, fmt.Errorf("port check failed: %w", err)
		}
		_ = conn.Close()
	}
	if cfg.Mode == "modern" && cfg.HTTP.Enabled {
		timeout := time.Duration(cfg.HTTP.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 3 * time.Second
		}
		client := &http.Client{Timeout: timeout}
		resp, err := client.Get(cfg.HTTP.URL)
		if err != nil {
			return false, fmt.Errorf("http check failed: %w", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return false, fmt.Errorf("http status %d", resp.StatusCode)
		}
	}
	return true, nil
}

func (m *Manager) Restart(name, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	svc, ok := m.services[name]
	if !ok {
		return fmt.Errorf("service not found: %s", name)
	}
	return m.restartLocked(svc, reason)
}

func (m *Manager) restartLocked(svc *service, reason string) error {
	name := svc.cfg.Name
	if m.flagExists("maintenance", name) {
		return errors.New("service is in maintenance")
	}
	if m.flagExists("fatal", name) {
		return errors.New("service is in fatal state")
	}
	now := time.Now()
	cutoff := now.Add(-time.Hour)
	var recent []time.Time
	for _, t := range svc.restartTimes {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	svc.restartTimes = recent
	if len(svc.restartTimes) >= svc.cfg.Policy.MaxRestartPerHour {
		m.setFlag("fatal", name, "restart storm detected")
		svc.state.Fatal = true
		svc.state.LastError = "restart storm detected"
		m.Log(name + " fatal: restart storm detected")
		return errors.New("restart storm detected")
	}
	if len(svc.restartTimes) > 0 {
		last := svc.restartTimes[len(svc.restartTimes)-1]
		if now.Before(last.Add(time.Duration(svc.cfg.Policy.RestartCooldown) * time.Second)) {
			return errors.New("restart skipped due to cooldown")
		}
	}
	m.Log(fmt.Sprintf("%s restart requested: %s", name, reason))
	cmd := exec.Command("/bin/sh", "-c", svc.cfg.RestartCommand)
	out, err := cmd.CombinedOutput()
	svc.restartTimes = append(svc.restartTimes, now)
	svc.state.RestartCount++
	svc.state.LastRestart = now.Format(time.RFC3339)
	if err != nil {
		svc.state.LastError = strings.TrimSpace(string(out)) + ": " + err.Error()
		return err
	}
	svc.state.LastError = ""
	return nil
}

func (m *Manager) SetMaintenance(name string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	svc, ok := m.services[name]
	if !ok {
		return fmt.Errorf("service not found: %s", name)
	}
	if enabled {
		m.setFlag("maintenance", name, "maintenance")
	} else {
		m.clearFlag("maintenance", name)
	}
	svc.state.Maintenance = enabled
	m.dumpStateLocked()
	return nil
}

func (m *Manager) ClearFatal(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	svc, ok := m.services[name]
	if !ok {
		return fmt.Errorf("service not found: %s", name)
	}
	m.clearFlag("fatal", name)
	svc.state.Fatal = false
	svc.state.LastError = ""
	m.dumpStateLocked()
	return nil
}

func (m *Manager) List() []ServiceState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ServiceState, 0, len(m.services))
	for _, svc := range m.services {
		st := svc.state
		st.Maintenance = m.flagExists("maintenance", svc.cfg.Name)
		st.Fatal = m.flagExists("fatal", svc.cfg.Name)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) Get(name string) (ServiceState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	svc, ok := m.services[name]
	if !ok {
		return ServiceState{}, false
	}
	st := svc.state
	st.Maintenance = m.flagExists("maintenance", name)
	st.Fatal = m.flagExists("fatal", name)
	return st, true
}

func (m *Manager) flagPath(kind, name string) string {
	return filepath.Join(m.cfg.RuntimeDir, kind, name+".flag")
}
func (m *Manager) flagExists(kind, name string) bool {
	_, err := os.Stat(m.flagPath(kind, name))
	return err == nil
}
func (m *Manager) setFlag(kind, name, body string) {
	_ = os.MkdirAll(filepath.Join(m.cfg.RuntimeDir, kind), 0755)
	_ = os.WriteFile(m.flagPath(kind, name), []byte(body+"\n"), 0644)
}
func (m *Manager) clearFlag(kind, name string) { _ = os.Remove(m.flagPath(kind, name)) }

func (m *Manager) dumpStateLocked() {
	states := make([]ServiceState, 0, len(m.services))
	for _, svc := range m.services {
		states = append(states, svc.state)
	}
	b, _ := json.MarshalIndent(states, "", "  ")
	_ = os.MkdirAll(filepath.Dir(m.cfg.StateFile), 0755)
	_ = os.WriteFile(m.cfg.StateFile, b, 0644)
}

func (m *Manager) cleanup(cfg config.ServiceConfig) {
	appHome := cfg.Cleanup.AppHome
	if appHome == "" {
		return
	}
	logDir := filepath.Join(appHome, "logs")
	cutoff := time.Now().Add(-time.Duration(cfg.Cleanup.LogKeepDays) * 24 * time.Hour)
	entries, err := os.ReadDir(logDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || e.Name() == "current.log" || !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			p := filepath.Join(logDir, e.Name())
			info, err := os.Stat(p)
			if err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(p)
			}
		}
	}
	dumps, _ := filepath.Glob(filepath.Join(appHome, "dumps", "*.hprof"))
	sort.Slice(dumps, func(i, j int) bool {
		ai, _ := os.Stat(dumps[i])
		aj, _ := os.Stat(dumps[j])
		return ai.ModTime().After(aj.ModTime())
	})
	for _, p := range dumps[cfg.Cleanup.DumpKeepCount:] {
		_ = os.Remove(p)
	}
}
