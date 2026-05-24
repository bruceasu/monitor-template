package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Name                 string
	ConfigFile           string
	Mode                 string
	Enabled              bool
	RestartCommand       string
	StartCommand         string
	StopCommand          string
	CheckIntervalSeconds int
	StartupGraceSeconds  int
	FailureThreshold     int
	RestartCooldown      int
	MaxRestartsPerHour   int
	Process              struct{ Keyword string }
	Port                 struct {
		Enabled bool
		Host    string
		Port    int
	}
	HTTP struct {
		Enabled        bool
		URL            string
		TimeoutSeconds int
	}
	Policy struct {
		RestartCooldown   int
		MaxRestartPerHour int
	}
	Cleanup struct {
		LogKeepDays   int
		DumpKeepCount int
		AppHome       string
	}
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
	MU           sync.Mutex
	Cfg          Config
	ConfigFile   string
	State        ServiceState
	RestartTimes []time.Time
}

type DaemonConfig struct {
	ListenAddr string
	APIToken   string
	ConfDir    string
	RuntimeDir string
	LogFile    string
	StateFile  string
}

func DefaultDaemonConfig() DaemonConfig {
	return DaemonConfig{
		ListenAddr: "127.0.0.1:8765",
		ConfDir:    "/opt/watchdog/conf.d",
		RuntimeDir: "/opt/watchdog/runtime",
		LogFile:    "/opt/watchdog/logs/watchdogd.log",
		StateFile:  "/opt/watchdog/state/services.json",
	}
}

func LoadDaemon(path string) (DaemonConfig, error) {
	c := DefaultDaemonConfig()
	if path == "" {
		return c, nil
	}
	kv, _, err := parseFile(path)
	if err != nil {
		return c, err
	}
	c.ListenAddr = getStr(kv, "listen_addr", c.ListenAddr)
	c.APIToken = getStr(kv, "api_token", c.APIToken)
	c.ConfDir = getStr(kv, "conf_dir", c.ConfDir)
	c.RuntimeDir = getStr(kv, "runtime_dir", c.RuntimeDir)
	c.LogFile = getStr(kv, "log_file", c.LogFile)
	c.StateFile = getStr(kv, "state_file", c.StateFile)
	return c, nil
}

func LoadServices(dir string) (map[string]Config, error) {
	result := map[string]Config{}
	files, err := filepath.Glob(filepath.Join(dir, "*.toml"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		svc, err := LoadService(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if svc.Name == "" {
			return nil, fmt.Errorf("%s: missing name", f)
		}
		result[svc.Name] = svc
	}
	return result, nil
}

func LoadService(path string) (Config, error) {
	kv, sectionKV, err := parseFile(path)
	if err != nil {
		return Config{}, err
	}
	c := Config{}
	c.Name = getStr(kv, "name", "")
	c.ConfigFile = path
	c.Mode = getStr(kv, "mode", "legacy")
	c.RestartCommand = getStr(kv, "restart_command", "systemctl restart "+c.Name)
	c.CheckIntervalSeconds = getInt(kv, "check_interval", 15)
	c.FailureThreshold = getInt(kv, "failure_threshold", 3)

	p := sectionKV["process"]
	c.Process.Keyword = getStr(p, "keyword", c.Name)

	port := sectionKV["port"]
	c.Port.Enabled = getBool(port, "enabled", false)
	c.Port.Host = getStr(port, "host", "127.0.0.1")
	c.Port.Port = getInt(port, "port", 0)

	h := sectionKV["http"]
	c.HTTP.Enabled = getBool(h, "enabled", false)
	c.HTTP.URL = getStr(h, "url", "")
	c.HTTP.TimeoutSeconds = getInt(h, "timeout_seconds", 3)

	pol := sectionKV["policy"]
	c.Policy.RestartCooldown = getInt(pol, "restart_cooldown", 60)
	c.Policy.MaxRestartPerHour = getInt(pol, "max_restart_per_hour", 5)

	cl := sectionKV["cleanup"]
	c.Cleanup.AppHome = getStr(cl, "app_home", "/opt/apps/"+c.Name)
	c.Cleanup.LogKeepDays = getInt(cl, "log_keep_days", 7)
	c.Cleanup.DumpKeepCount = getInt(cl, "dump_keep_count", 3)
	return c, nil
}

func parseFile(path string) (map[string]string, map[string]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	root := map[string]string{}
	sections := map[string]map[string]string{}
	current := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, "#"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.TrimSpace(line[1 : len(line)-1])
			if sections[current] == nil {
				sections[current] = map[string]string{}
			}
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(parts[0])
		v := strings.TrimSpace(parts[1])
		v = strings.Trim(v, "\"")
		if current == "" {
			root[k] = v
		} else {
			sections[current][k] = v
		}
	}
	return root, sections, scanner.Err()
}

func getStr(m map[string]string, k, d string) string {
	if m == nil {
		return d
	}
	if v, ok := m[k]; ok && v != "" {
		return v
	}
	return d
}
func getInt(m map[string]string, k string, d int) int {
	v := getStr(m, k, "")
	if v == "" {
		return d
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return d
	}
	return i
}
func getBool(m map[string]string, k string, d bool) bool {
	v := strings.ToLower(getStr(m, k, ""))
	if v == "" {
		return d
	}
	return v == "true" || v == "1" || v == "yes" || v == "on"
}
