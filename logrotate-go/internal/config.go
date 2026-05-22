package internal

import (
    "bufio"
    "fmt"
    "os"
    "path/filepath"
    "strconv"
    "strings"
)

type LogConfig struct {
    Name        string `json:"name"`
    Path        string `json:"path"`
    ArchiveDir  string `json:"archive_dir"`
    MaxSizeMB   int64  `json:"max_size_mb"`
    Compress    bool   `json:"compress"`
    KeepDays    int    `json:"keep_days"`
    KeepFiles   int    `json:"keep_files"`
    Enabled     bool   `json:"enabled"`
}

func LoadConfigFile(path string) (LogConfig, error) {
    m := map[string]string{}
    f, err := os.Open(path)
    if err != nil { return LogConfig{}, err }
    defer f.Close()
    s := bufio.NewScanner(f)
    for s.Scan() {
        line := strings.TrimSpace(s.Text())
        if line == "" || strings.HasPrefix(line, "#") { continue }
        parts := strings.SplitN(line, "=", 2)
        if len(parts) != 2 { continue }
        k := strings.TrimSpace(parts[0])
        v := strings.Trim(strings.TrimSpace(parts[1]), "\"")
        m[k] = v
    }
    if err := s.Err(); err != nil { return LogConfig{}, err }
    name := get(m, "NAME", "")
    p := get(m, "PATH", "")
    if name == "" { name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) }
    if p == "" { return LogConfig{}, fmt.Errorf("%s: PATH is required", path) }
    archive := get(m, "ARCHIVE_DIR", filepath.Join(filepath.Dir(p), "archive"))
    return LogConfig{
        Name: name,
        Path: p,
        ArchiveDir: archive,
        MaxSizeMB: int64(getInt(m, "MAX_SIZE_MB", 500)),
        Compress: getBool(m, "COMPRESS", true),
        KeepDays: getInt(m, "KEEP_DAYS", 7),
        KeepFiles: getInt(m, "KEEP_FILES", 20),
        Enabled: getBool(m, "ENABLED", true),
    }, nil
}

func LoadConfigDir(dir string) ([]LogConfig, error) {
    entries, err := os.ReadDir(dir)
    if err != nil { return nil, err }
    var out []LogConfig
    for _, e := range entries {
        if e.IsDir() { continue }
        name := e.Name()
        if strings.HasPrefix(name, ".") { continue }
        if !(strings.HasSuffix(name, ".conf") || strings.HasSuffix(name, ".env")) { continue }
        cfg, err := LoadConfigFile(filepath.Join(dir, name))
        if err != nil { return nil, err }
        if cfg.Enabled { out = append(out, cfg) }
    }
    return out, nil
}

func get(m map[string]string, k, d string) string { if v, ok := m[k]; ok && v != "" { return v }; return d }
func getInt(m map[string]string, k string, d int) int { v := get(m,k,""); if v=="" { return d }; i, err := strconv.Atoi(v); if err != nil { return d }; return i }
func getBool(m map[string]string, k string, d bool) bool { v := strings.ToLower(get(m,k,"")); if v=="" { return d }; return v=="1" || v=="true" || v=="yes" || v=="on" }
