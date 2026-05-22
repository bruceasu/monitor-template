package main

import (
    "bytes"
    "flag"
    "fmt"
    "io"
    "net/http"
    "os"
)

func main() {
    addr := flag.String("addr", "http://127.0.0.1:18082", "logrotated API address")
    flag.Parse()
    args := flag.Args()
    if len(args) < 1 { usage(); os.Exit(1) }
    switch args[0] {
    case "list": request("GET", *addr+"/api/logs", nil)
    case "reload": request("POST", *addr+"/api/reload", nil)
    case "rotate":
        url := *addr + "/api/rotate"
        if len(args) >= 2 { url += "?name=" + args[1] }
        request("POST", url, nil)
    case "force-rotate":
        url := *addr + "/api/rotate?force=1"
        if len(args) >= 2 { url = *addr + "/api/rotate?force=1&name=" + args[1] }
        request("POST", url, nil)
    default: usage(); os.Exit(1)
    }
}

func request(method, url string, body []byte) {
    req, err := http.NewRequest(method, url, bytes.NewReader(body)); if err != nil { fatal(err) }
    resp, err := http.DefaultClient.Do(req); if err != nil { fatal(err) }
    defer resp.Body.Close()
    b, _ := io.ReadAll(resp.Body)
    if resp.StatusCode >= 300 { fmt.Fprintln(os.Stderr, string(b)); os.Exit(1) }
    fmt.Print(string(b))
}
func usage() { fmt.Println("usage: logrotatectl [--addr http://127.0.0.1:18082] list|reload|rotate [name]|force-rotate [name]") }
func fatal(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
