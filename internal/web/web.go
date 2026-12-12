package web

import (
	"embed"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/opcua"
	"opcua-ai-studio/internal/service"
)

//go:embed static
var assets embed.FS

type state struct {
	Version      string              `json:"version"`
	AutoRefresh  bool                `json:"auto_refresh"`
	Reference    *device.ReadResult  `json:"reference,omitempty"`
	Dropped      int64               `json:"dropped"`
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
	version string
	windows windowSet
	trends  trendRecorder
	c       *service.Controller
	host    string
}

// New serves the local UI and its API. host is the listener's loopback address.
// Requests may use another local port (for example, through SSH -L forwarding).
func New(c *service.Controller, host string) http.Handler { return NewVersion(c, host, "") }

// NewVersion supplies the binary version for the About and Updates panels.
func NewVersion(c *service.Controller, host, version string) *server {
	return &server{c: c, host: host, version: version}
}

func loopbackHostname(authority string) (string, bool) {
	u, err := url.Parse("//" + authority)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
	}
	ip := net.ParseIP(host)
	if ip == nil {
		if host != "localhost" {
			return "", false
		}
	} else if !ip.IsLoopback() {
		return "", false
	}
	return host, true
}

func validLoopbackHost(requestHost, listenerHost string) bool {
	requestName, ok := loopbackHostname(requestHost)
	if !ok {
		return false
	}
	listenerName, ok := loopbackHostname(listenerHost)
	return ok && requestName == listenerName
}

func sameHTTPOrigin(origin, requestHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil ||
		u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "http") && strings.EqualFold(u.Host, requestHost)
}

func (s *server) snapshot() state {
	x := s.c.Snapshot()
	s.trends.record(s.c, x)
	return state{
		Version: s.version, AutoRefresh: x.AutoRefresh, Reference: x.Reference, Dropped: x.Dropped,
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
	if !validLoopbackHost(r.Host, s.host) {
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
	case "/app.js", "/workspace.js":
		name = r.URL.Path[1:]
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
	case "app.js", "workspace.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "app.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
