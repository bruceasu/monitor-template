package main

import (
    "bytes"
    "encoding/json"
    "flag"
    "fmt"
    "io"
    "net/http"
    "os"
    "strings"
)

func main() {
    api := flag.String("api", "http://127.0.0.1:18080", "watchdogd api base url")
    flag.Parse()
    args := flag.Args()
    if len(args) < 1 {
        usage()
        os.Exit(1)
    }
    cmd := args[0]
    switch cmd {
    case "list":
        request("GET", *api+"/api/services")
    case "status":
        need(args, 2)
        request("GET", *api+"/api/services/"+args[1])
    case "restart":
        need(args, 2)
        request("POST", *api+"/api/services/"+args[1]+"/restart")
    case "maintenance":
        need(args, 3)
        action := args[1]
        name := args[2]
        if action != "on" && action != "off" {
            fmt.Println("maintenance action must be on or off")
            os.Exit(1)
        }
        request("POST", *api+"/api/services/"+name+"/maintenance/"+action)
    case "fatal":
        need(args, 3)
        if args[1] != "clear" {
            fmt.Println("fatal action must be clear")
            os.Exit(1)
        }
        request("POST", *api+"/api/services/"+args[2]+"/fatal/clear")
    case "reload":
        request("POST", *api+"/api/reload")
    default:
        usage()
        os.Exit(1)
    }
}

func usage() {
    fmt.Println(`usage:
  watchdogctl list
  watchdogctl status <service>
  watchdogctl restart <service>
  watchdogctl maintenance on <service>
  watchdogctl maintenance off <service>
  watchdogctl fatal clear <service>
  watchdogctl reload`)
}

func need(args []string, n int) {
    if len(args) < n {
        usage()
        os.Exit(1)
    }
}

func request(method, url string) {
    req, err := http.NewRequest(method, url, bytes.NewReader(nil))
    if err != nil {
        panic(err)
    }
    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        fmt.Println(err)
        os.Exit(1)
    }
    defer resp.Body.Close()
    b, _ := io.ReadAll(resp.Body)
    if resp.StatusCode >= 300 {
        fmt.Printf("error %s: %s\n", resp.Status, strings.TrimSpace(string(b)))
        os.Exit(1)
    }
    var out any
    if json.Unmarshal(b, &out) == nil {
        pretty, _ := json.MarshalIndent(out, "", "  ")
        fmt.Println(string(pretty))
        return
    }
    fmt.Println(string(b))
}
