package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"opcua-ai-studio/internal/service"
)

func TestDemoWorkflow(t *testing.T) {
	controller := service.New(service.Options{RecordDir: t.TempDir()})
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := New(controller, "127.0.0.1:8787")
	for path, marker := range map[string]string{"/": "<!doctype html>", "/app.js": "/api/", "/app.css": ":root"} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(strings.ToLower(w.Body.String()), marker) {
			t.Errorf("embedded asset %s is not readable (status %d)", path, w.Code)
		}
	}
	post := func(path, body string, status int) response {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:8787")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: status %d, want %d: %s", path, w.Code, status, w.Body)
		}
		var out response
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	demo := post("demo/start", `{}`, http.StatusOK).State
	if demo.State != "connected" || demo.DemoTarget == "" || len(demo.Results) != 1 || demo.Results[0].Value.Integer != "42" {
		t.Fatalf("incorrect demo state: %+v", demo)
	}
	browse := post("browse", `{"node":"ns=2;i=85"}`, http.StatusOK).State
	if len(browse.Nodes) == 0 {
		t.Fatal("demo browse returned no nodes")
	}
	read := post("read", `{"nodes":["ns=2;s=Counter", "ns=2;s=热力站.一次供水温度"]}`, http.StatusOK).State
	if len(read.Results) != 2 || read.Results[1].Quality != "GOOD" {
		t.Fatalf("batch read: %+v", read.Results)
	}
	if refresh := post("refresh/start", `{"interval_ms":100}`, http.StatusOK).State; !refresh.Polling {
		t.Fatal("refresh did not start")
	}
	if refresh := post("refresh/stop", `{}`, http.StatusOK).State; refresh.Polling {
		t.Fatal("refresh did not stop")
	}
	write := `{"node":"ns=2;s=Counter","type":"Int32","count":1,"value":"123","generation":"` + demo.Generation + `","approved":`
	post("write", write+`false}`, http.StatusBadRequest)
	written := post("write", write+`true}`, http.StatusOK).State
	if written.WriteResult == nil || written.WriteResult.State != "CONFIRMED" || written.Readback != "一致" {
		t.Fatalf("incorrect write and readback: %+v, %q", written.WriteResult, written.Readback)
	}
	if stopped := post("demo/stop", `{}`, http.StatusOK).State; stopped.DemoTarget != "" || stopped.State != "disconnected" {
		t.Fatalf("demo still running: %+v", stopped)
	}
	post("demo/start", `{}`, http.StatusOK)
	post("write", write+`true}`, http.StatusBadRequest)
}

func TestCompactWebWorkspaceAssets(t *testing.T) {
	h := New(nil, "127.0.0.1:8787")
	get := func(path string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK { t.Fatalf("%s: HTTP %d", path, w.Code) }
		return w.Body.String()
	}
	html := get("/")
	for _, marker := range []string{
		"OPC UA AI Studio", "class=\"tool-menu\"", "id=\"tab-results\"",
		"id=\"tab-browser\"", "id=\"tab-logs\"", "id=\"read-all\"",
		"id=\"theme-select\"", "id=\"result-badge\"", "class=\"write-settings\"", "rows=\"2\"",
	} {
		if !strings.Contains(html, marker) { t.Errorf("compact web UI missing %q", marker) }
	}
	if strings.Contains(html, "v1.1.2") {
		t.Fatal("web footer must not display a stale hard-coded application version")
	}
	if strings.Contains(html, "class=\"sidebar\"") || strings.Contains(html, "class=\"metrics\"") {
		t.Fatal("legacy sidebar or metric cards remain in the compact UI")
	}
	menuAt := strings.Index(html, "class=\"tool-menu\"")
	advancedAt := strings.Index(html, "class=\"advanced\"")
	connectionAt := strings.Index(html, "class=\"connection card\"")
	if menuAt < 0 || advancedAt < menuAt || connectionAt < advancedAt {
		t.Fatal("advanced connection settings must live inside the tools menu, not the main connection bar")
	}
	css := get("/app.css")
	for _, marker := range []string{"--primary:", "[data-theme=\"mist\"]", "[data-theme=\"graphite\"]", ".operations", ".tool-menu-panel"} {
		if !strings.Contains(css, marker) { t.Errorf("compact web CSS missing %q", marker) }
	}
	js := get("/app.js") + "\n" + get("/workspace.js")
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`\$\(\s*"([^"]+)"\s*\)`),
		regexp.MustCompile(`\b(?:text|val)\(\s*"([^"]+)"`),
	} {
		for _, match := range pattern.FindAllStringSubmatch(js, -1) {
			id := match[1]
			if !strings.Contains(html, `id="`+id+`"`) {
				t.Errorf("web JavaScript references missing HTML element id %q", id)
			}
		}
	}
	for _, marker := range []string{
		"opcua-ai-studio-theme", "function applyTheme", "writeSettings.open = true",
		"$(\"theme-select\")", "状态同步暂时失败，正在自动重试",
		"缺少页面元素", "visibilitychange",
	} {
		if !strings.Contains(js, marker) { t.Errorf("web behavior missing %q", marker) }
	}
}

func TestRejectsCrossOriginWrites(t *testing.T) {
	controller := service.New(service.Options{RecordDir: t.TempDir()})
	t.Cleanup(func() { _ = controller.Close() })
	handler := New(controller, "127.0.0.1:8787")
	for _, tt := range []struct {
		host, origin, contentType string
		want                      int
	}{
		{"other.example:8787", "", "application/json", http.StatusForbidden},
		{"127.0.0.1:8787", "https://other.example", "application/json", http.StatusForbidden},
		{"127.0.0.1:8787", "", "text/plain", http.StatusUnsupportedMediaType},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://"+tt.host+"/api/demo/start", strings.NewReader(`{}`))
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("Content-Type", tt.contentType)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tt.want || controller.Snapshot().DemoTarget != "" {
			t.Errorf("%s / %s / %s: status %d, want %d and no demo", tt.host, tt.origin, tt.contentType, w.Code, tt.want)
		}
	}
}

func TestStateOriginCheckPrecedesSnapshot(t *testing.T) {
	host := "127.0.0.1:8787"
	handler := New(nil, host)
	for _, header := range []struct{ key, value string }{
		{"Origin", "https://other.example"},
		{"Sec-Fetch-Site", "cross-site"},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/state", nil)
		r.Header.Set(header.key, header.value)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusForbidden || len(body) != 1 || body["error"] == nil {
			t.Fatalf("unexpected rejection: HTTP %d %v", w.Code, body)
		}
	}
}


func TestAcceptsSSHForwardedLoopbackPort(t *testing.T) {
	controller := service.New(service.Options{RecordDir: t.TempDir()})
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := New(controller, "127.0.0.1:9001")
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/demo/start", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://127.0.0.1:8787")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("SSH-forwarded request returned HTTP %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	var out response
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.State.State != "connected" || out.State.DemoTarget == "" {
		t.Fatalf("SSH-forwarded demo did not start: %+v", out.State)
	}
}

func TestRejectsNonLoopbackConfiguredHost(t *testing.T) {
	handler := New(nil, "0.0.0.0:9001")
	r := httptest.NewRequest(http.MethodGet, "http://0.0.0.0:9001/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-loopback configured host returned HTTP %d, want %d", w.Code, http.StatusForbidden)
	}
}


func TestRejectsOriginUsingListenerPortWhenRequestUsesForwardedPort(t *testing.T) {
	controller := service.New(service.Options{RecordDir: t.TempDir()})
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := New(controller, "127.0.0.1:9001")
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/demo/start", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://127.0.0.1:9001")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("mismatched forwarded Origin returned HTTP %d, want %d", w.Code, http.StatusForbidden)
	}
	var out response
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Error != "跨来源请求被拒绝" {
		t.Fatalf("request was rejected by the wrong guard: %q", out.Error)
	}
}
