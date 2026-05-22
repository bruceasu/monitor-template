package internal

import (
    "compress/gzip"
    "encoding/json"
    "fmt"
    "io"
    "os"
    "path/filepath"
    "sort"
    "strings"
    "sync"
    "time"
)

type RotateResult struct {
    Name string `json:"name"`
    Path string `json:"path"`
    Rotated bool `json:"rotated"`
    Archive string `json:"archive,omitempty"`
    SizeBytes int64 `json:"size_bytes"`
    Error string `json:"error,omitempty"`
    Time time.Time `json:"time"`
}

type ServiceState struct {
    Name string `json:"name"`
    Path string `json:"path"`
    ArchiveDir string `json:"archive_dir"`
    LastCheck time.Time `json:"last_check"`
    LastRotate time.Time `json:"last_rotate,omitempty"`
    LastArchive string `json:"last_archive,omitempty"`
    SizeBytes int64 `json:"size_bytes"`
    LastError string `json:"last_error,omitempty"`
}

type Manager struct {
    ConfDir string
    LogFile string
    StateFile string
    mu sync.Mutex
    Configs []LogConfig
    States map[string]ServiceState
}

func NewManager(confDir, logFile, stateFile string) *Manager {
    return &Manager{ConfDir: confDir, LogFile: logFile, StateFile: stateFile, States: map[string]ServiceState{}}
}

func (m *Manager) Log(msg string) {
    if m.LogFile == "" { return }
    _ = os.MkdirAll(filepath.Dir(m.LogFile), 0755)
    f, err := os.OpenFile(m.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
    if err != nil { return }
    defer f.Close()
    _, _ = fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
}

func (m *Manager) Reload() error {
    cfgs, err := LoadConfigDir(m.ConfDir)
    if err != nil { return err }
    m.mu.Lock()
    defer m.mu.Unlock()
    m.Configs = cfgs
    m.Log(fmt.Sprintf("reloaded configs: %d", len(cfgs)))
    return nil
}

func (m *Manager) Snapshot() []ServiceState {
    m.mu.Lock(); defer m.mu.Unlock()
    out := make([]ServiceState, 0, len(m.States))
    for _, s := range m.States { out = append(out, s) }
    sort.Slice(out, func(i,j int) bool { return out[i].Name < out[j].Name })
    return out
}

func (m *Manager) SaveState() {
    if m.StateFile == "" { return }
    _ = os.MkdirAll(filepath.Dir(m.StateFile), 0755)
    data, _ := json.MarshalIndent(m.Snapshot(), "", "  ")
    _ = os.WriteFile(m.StateFile, data, 0644)
}

func (m *Manager) RunOnce(force bool, target string) []RotateResult {
    m.mu.Lock()
    cfgs := append([]LogConfig(nil), m.Configs...)
    m.mu.Unlock()
    var results []RotateResult
    for _, cfg := range cfgs {
        if target != "" && cfg.Name != target { continue }
        res := RotateOne(cfg, force)
        results = append(results, res)
        m.updateState(cfg, res)
        if res.Error != "" { m.Log(fmt.Sprintf("%s error: %s", cfg.Name, res.Error)) }
        if res.Rotated { m.Log(fmt.Sprintf("%s rotated: %s", cfg.Name, res.Archive)) }
    }
    m.SaveState()
    return results
}

func (m *Manager) updateState(cfg LogConfig, res RotateResult) {
    m.mu.Lock(); defer m.mu.Unlock()
    st := m.States[cfg.Name]
    st.Name = cfg.Name; st.Path = cfg.Path; st.ArchiveDir = cfg.ArchiveDir
    st.LastCheck = res.Time; st.SizeBytes = res.SizeBytes; st.LastError = res.Error
    if res.Rotated { st.LastRotate = res.Time; st.LastArchive = res.Archive }
    m.States[cfg.Name] = st
}

func RotateOne(cfg LogConfig, force bool) RotateResult {
    now := time.Now()
    res := RotateResult{Name: cfg.Name, Path: cfg.Path, Time: now}
    info, err := os.Stat(cfg.Path)
    if err != nil {
        res.Error = err.Error(); return res
    }
    if info.IsDir() { res.Error = "path is directory"; return res }
    res.SizeBytes = info.Size()
    threshold := cfg.MaxSizeMB * 1024 * 1024
    if threshold <= 0 { threshold = 500 * 1024 * 1024 }
    if !force && info.Size() < threshold { cleanupArchives(cfg); return res }
    if info.Size() == 0 { cleanupArchives(cfg); return res }
    if err := os.MkdirAll(cfg.ArchiveDir, 0755); err != nil { res.Error = err.Error(); return res }
    ts := now.Format("20060102-150405")
    base := fmt.Sprintf("%s-%s.log", cfg.Name, ts)
    archivePath := filepath.Join(cfg.ArchiveDir, base)
    if cfg.Compress { archivePath += ".gz" }
    if err := copyToArchive(cfg.Path, archivePath, cfg.Compress); err != nil { res.Error = err.Error(); return res }
    if err := truncateFile(cfg.Path); err != nil { res.Error = err.Error(); return res }
    res.Rotated = true; res.Archive = archivePath
    cleanupArchives(cfg)
    return res
}

func copyToArchive(src, dst string, compress bool) error {
    in, err := os.Open(src); if err != nil { return err }
    defer in.Close()
    out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644); if err != nil { return err }
    defer out.Close()
    if compress {
        gz := gzip.NewWriter(out)
        if _, err := io.Copy(gz, in); err != nil { _ = gz.Close(); return err }
        return gz.Close()
    }
    _, err = io.Copy(out, in)
    return err
}

func truncateFile(path string) error {
    f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0644)
    if err != nil { return err }
    return f.Close()
}

func cleanupArchives(cfg LogConfig) {
    files, err := os.ReadDir(cfg.ArchiveDir); if err != nil { return }
    type item struct{ path string; mod time.Time }
    var items []item
    for _, e := range files {
        if e.IsDir() { continue }
        n := e.Name()
        if !strings.HasPrefix(n, cfg.Name+"-") { continue }
        if !(strings.HasSuffix(n, ".log") || strings.HasSuffix(n, ".log.gz")) { continue }
        p := filepath.Join(cfg.ArchiveDir, n)
        inf, err := os.Stat(p); if err != nil { continue }
        items = append(items, item{p, inf.ModTime()})
    }
    sort.Slice(items, func(i,j int) bool { return items[i].mod.After(items[j].mod) })
    if cfg.KeepDays > 0 {
        cutoff := time.Now().Add(-time.Duration(cfg.KeepDays)*24*time.Hour)
        for _, it := range items { if it.mod.Before(cutoff) { _ = os.Remove(it.path) } }
    }
    if cfg.KeepFiles > 0 && len(items) > cfg.KeepFiles {
        for _, it := range items[cfg.KeepFiles:] { _ = os.Remove(it.path) }
    }
}
