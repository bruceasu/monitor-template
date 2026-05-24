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
	"time"
)

type State struct {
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

func main() {
	api := flag.String("api", getenv("WATCHDOGD_API", "http://127.0.0.1:8765"), "watchdogd API base URL")
	token := flag.String("token", os.Getenv("WATCHDOGD_TOKEN"), "API bearer token")
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		usage()
		os.Exit(1)
	}

	cmd := args[0]
	switch cmd {
	case "list":
		var states []State
		mustJSON(request(*api, *token, "GET", "/api/services"), &states)
		printList(states)
	case "status":
		need(args, 2)
		var st State
		mustJSON(request(*api, *token, "GET", "/api/services/"+args[1]), &st)
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
	case "restart":
		need(args, 2)
		mustOK(request(*api, *token, "POST", "/api/services/"+args[1]+"/restart"))
	case "check":
		need(args, 2)
		mustOK(request(*api, *token, "POST", "/api/services/"+args[1]+"/check"))
	case "maintenance":
		need(args, 3)
		if args[1] != "on" && args[1] != "off" {
			usage()
			os.Exit(1)
		}
		mustOK(request(*api, *token, "POST", "/api/services/"+args[2]+"/maintenance/"+args[1]))
	case "fatal-clear":
		need(args, 2)
		mustOK(request(*api, *token, "POST", "/api/services/"+args[1]+"/fatal/clear"))
	case "reload":
		mustOK(request(*api, *token, "POST", "/api/reload"))
	default:
		usage()
		os.Exit(1)
	}
}

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func need(args []string, n int) {
	if len(args) < n {
		usage()
		os.Exit(1)
	}
}

func request(base, token, method, path string) []byte {
	req, err := http.NewRequest(method, strings.TrimRight(base, "/")+path, bytes.NewReader(nil))
	if err != nil {
		die(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		die(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fmt.Fprintf(os.Stderr, "HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		os.Exit(1)
	}
	return body
}

func mustJSON(body []byte, v any) {
	if err := json.Unmarshal(body, v); err != nil {
		die(err)
	}
}
func mustOK(body []byte) { fmt.Println(strings.TrimSpace(string(body))) }
func die(err error)      { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func printList(states []State) {
	fmt.Printf("%-22s %-8s %-9s %-12s %-6s %-8s %-8s %s\n", "NAME", "MODE", "HEALTHY", "STATUS", "FAIL", "RESTART", "MAINT", "LAST_ERROR")
	for _, s := range states {
		fmt.Printf("%-22s %-8s %-9v %-12s %-6d %-8d %-8v %s\n", s.Name, s.Mode, s.Healthy, s.Status, s.FailureCount, s.RestartCount, s.Maintenance, s.LastError)
	}
}

func usage() {
	fmt.Println(`Usage:
  watchdogctl list
  watchdogctl status <service>
  watchdogctl restart <service>
  watchdogctl check <service>
  watchdogctl maintenance on <service>
  watchdogctl maintenance off <service>
  watchdogctl fatal-clear <service>
  watchdogctl reload

Options:
  --api http://127.0.0.1:8765
  --token <token>`)
}
