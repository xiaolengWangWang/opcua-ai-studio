package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"opcua-ai-studio/internal/service"
)

func TestWorkspaceDemo(t *testing.T) {
	c := service.New(service.Options{RecordDir: t.TempDir()})
	defer c.Close()
	h := NewVersion(c, "127.0.0.1:8787", "test")
	post := func(path string, body []byte, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/"+path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if path == "workspace/import" {
			r.Header.Set("Content-Type", "application/octet-stream")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d: %.300s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	post("workspace/ai", []byte("{}"), 400)
	post("workspace/demo-sessions", []byte("{}"), 400)
	post("workspace/import", []byte("not a workbook"), 400)
	post("demo/start", []byte("{}"), 200)
	q := []byte(`{"nodes":["2::s::Counter::DINT"]}`)
	data := post("verify", q, 200)
	var out response
	if err := json.Unmarshal(data, &out); err != nil || len(out.State.Results) != 1 || out.State.Version != "test" {
		t.Fatalf("unexpected single read: %s", data)
	}
	selection := []byte(fmt.Sprintf(`{"revision":%q,"indexes":[0]}`, out.State.Revision))
	workbook := post("workspace/export", selection, 200)
	if !bytes.HasPrefix(workbook, []byte("PK")) {
		t.Fatal("missing workbook")
	}
	post("workspace/import", workbook, 200)
	post("workspace/export", selection, 400)
	post("reference", q, 200)
	post("verify", []byte(`{"nodes":["i=85","i=85"]}`), 400)
	post("poll", []byte(`{"nodes":["ns=2;s=Counter"],"interval_ms":1000}`), 200)
	post("refresh/stop", []byte("{}"), 200)
	post("workspace/packets", []byte("{}"), 200)
	post("workspace/trend", []byte(`{"ids":["ns=2;s=Counter"],"minutes":10}`), 200)
	post("demo/stop", []byte("{}"), 200)
}

func TestIndependentWindows(t *testing.T) {
	c := service.New(service.Options{RecordDir: t.TempDir()})
	defer c.Close()
	h := NewVersion(c, "127.0.0.1:8787", "test")
	defer h.CloseWindows()
	call := func(path, id, body, origin string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/"+path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-OPCUA-Window", id)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: HTTP %d %.300s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	call("windows/new", "", "{}", "https://other.example", 403)
	call("workspace/logs", "", "{}", "https://other.example", 403)
	var out struct{ Data string }
	if err := json.Unmarshal(call("windows/new", "", "{}", "", 200), &out); err != nil || out.Data == "" {
		t.Fatal("window creation failed")
	}
	call("demo/start", out.Data, "{}", "", 200)
	if x := c.Snapshot(); x.State != "disconnected" || x.DemoTarget != "" {
		t.Fatal("child session affected primary connection")
	}
	call("windows/close", "", fmt.Sprintf(`{"id":%q}`, out.Data), "", 200)
	call("demo/start", out.Data, "{}", "", 403)
}
