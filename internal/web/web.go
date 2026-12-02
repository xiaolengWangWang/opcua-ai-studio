package web

import (
	"embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/opcua"
	"opcua-ai-studio/internal/service"
)

//go:embed static
var assets embed.FS

type state struct {
	Revision     string              `json:"revision"`
	Generation   string              `json:"generation"`
	State        string              `json:"state"`
	Target       string              `json:"target"`
	DemoTarget   string              `json:"demo_target"`
	LastError    string              `json:"last_error"`
	Results      []device.ReadResult `json:"results"`
	Nodes        []device.Node       `json:"nodes"`
	WriteResult  *device.WriteResult `json:"write_result"`
	Readback     string              `json:"readback"`
	Logs         []string            `json:"logs"`
	ScanStatus   string              `json:"scan_status"`
	BrowseStatus string              `json:"browse_status"`
	Polling      bool                `json:"polling"`
	RecordDir    string              `json:"record_dir"`
	RecordError  string              `json:"record_error"`
	Server       *opcua.ServerInfo   `json:"server"`
}

type response struct {
	State     state            `json:"state"`
	Error     string           `json:"error,omitempty"`
	Endpoints []opcua.Endpoint `json:"endpoints,omitempty"`
}

type server struct {
	c    *service.Controller
	host string
}

// New serves the local UI and its API. host is the exact expected HTTP Host,
// including port; callers should bind a loopback address.
func New(c *service.Controller, host string) http.Handler { return &server{c: c, host: host} }

func (s *server) snapshot() state {
	x := s.c.Snapshot()
	return state{
		Revision: strconv.FormatUint(x.Revision, 10), Generation: strconv.FormatUint(x.Generation, 10),
		State: x.State, Target: x.Target, DemoTarget: x.DemoTarget, LastError: x.LastError,
		Results: x.Results, Nodes: x.Nodes, WriteResult: x.WriteResult, Readback: x.Readback, Logs: x.Logs,
		ScanStatus: x.ScanStatus, BrowseStatus: x.BrowseStatus, Polling: x.Polling,
		RecordDir: x.RecordDir, RecordError: x.RecordError, Server: x.Server,
	}
}
func (s *server) reply(w http.ResponseWriter, status int, err error, endpoints []opcua.Endpoint) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	out := response{State: s.snapshot(), Endpoints: endpoints}
	if err != nil {
		out.Error = err.Error()
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Host != s.host {
		rejectRequest(w, "无效的 Host")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.api(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := ""
	switch r.URL.Path {
	case "/":
		name = "index.html"
	case "/app.js":
		name = "app.js"
	case "/app.css":
		name = "app.css"
	case "/favicon.ico":
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		http.NotFound(w, r)
		return
	}
	data, err := assets.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch name {
	case "index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "app.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "app.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
