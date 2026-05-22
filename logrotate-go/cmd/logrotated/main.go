package main

import (
    "encoding/json"
    "flag"
    "fmt"
    "log"
    "net/http"
    "os"
    "time"

    lg "logrotate-go/internal"
)

func main() {
    confDir := flag.String("conf-dir", "/opt/logrotated/conf.d", "configuration directory")
    interval := flag.Int("interval", 30, "scan interval seconds")
    listen := flag.String("listen", "127.0.0.1:18082", "HTTP listen address")
    logFile := flag.String("log-file", "/opt/logrotated/logs/logrotated.log", "daemon log file")
    stateFile := flag.String("state-file", "/opt/logrotated/state/services.json", "state file")
    once := flag.Bool("once", false, "run one scan and exit")
    force := flag.Bool("force", false, "force rotation in once mode")
    flag.Parse()

    mgr := lg.NewManager(*confDir, *logFile, *stateFile)
    if err := mgr.Reload(); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

    if *once {
        writeJSON(os.Stdout, mgr.RunOnce(*force, ""))
        return
    }

    mux := http.NewServeMux()
    mux.HandleFunc("/api/logs", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodGet { http.Error(w, "method not allowed", 405); return }
        respond(w, mgr.Snapshot())
    })
    mux.HandleFunc("/api/reload", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost { http.Error(w, "method not allowed", 405); return }
        if err := mgr.Reload(); err != nil { http.Error(w, err.Error(), 500); return }
        respond(w, map[string]string{"status":"ok"})
    })
    mux.HandleFunc("/api/rotate", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost { http.Error(w, "method not allowed", 405); return }
        name := r.URL.Query().Get("name")
        force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
        respond(w, mgr.RunOnce(force, name))
    })
    mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })

    go func() {
        for {
            mgr.RunOnce(false, "")
            time.Sleep(time.Duration(*interval) * time.Second)
        }
    }()

    mgr.Log("logrotated started on " + *listen)
    log.Fatal(http.ListenAndServe(*listen, mux))
}

func respond(w http.ResponseWriter, v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
func writeJSON(f *os.File, v any) { b,_ := json.MarshalIndent(v,"","  "); _,_ = f.Write(append(b,'\n')) }
