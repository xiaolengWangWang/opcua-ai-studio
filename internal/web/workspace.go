package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"opcua-ai-studio/internal/ai"
	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/opcua"
	"opcua-ai-studio/internal/service"
	"opcua-ai-studio/internal/update"
	"opcua-ai-studio/internal/viscada"
)

type pointRequest struct {
	Nodes      []string        `json:"nodes"`
	Type       device.DataType `json:"type"`
	Count      int             `json:"count"`
	IntervalMS int64           `json:"interval_ms"`
}

func (s *server) readPoints(r *http.Request, q pointRequest) error {
	if len(q.Nodes) == 0 || len(q.Nodes) > 60000 {
		return errors.New("请输入 1–60000 个点位")
	}
	if q.Type == "" {
		q.Type = "Auto"
	}
	if q.Count == 0 {
		q.Count = 1
	}
	points := make([]service.Point, len(q.Nodes))
	for i, node := range q.Nodes {
		var a device.Address
		var err error
		if viscada.IsIdentifier(node) {
			a, err = viscada.ParseIdentifier(node)
		} else {
			a, err = device.ParseAddress(node, q.Type, q.Count)
		}
		if err != nil {
			return fmt.Errorf("第 %d 行：%w", i+1, err)
		}
		points[i] = service.Point{Address: a.NodeID, Type: a.Type, Count: a.Count}
	}
	switch r.URL.Path {
	case "/api/read":
		return s.c.Read(r.Context(), points)
	case "/api/poll":
		if q.IntervalMS < 100 || q.IntervalMS > 86400000 {
			return errors.New("轮询间隔须为 100–86400000 ms")
		}
		return s.c.StartPolling(context.Background(), points, time.Duration(q.IntervalMS)*time.Millisecond)
	}
	if len(points) != 1 {
		return errors.New("请选择一个点位")
	}
	if r.URL.Path == "/api/reference" {
		s.c.SetReference(&points[0])
		return s.c.CheckReference(r.Context())
	}
	return s.c.VerifyPoint(r.Context(), points[0])
}

// A single server can have several tabs. Sample each numeric reading only once.
type trendRecorder struct {
	mu         sync.Mutex
	generation uint64
	revision   uint64
	last       map[string]time.Time
}

func (t *trendRecorder) record(c *service.Controller, x service.Snapshot) {
	if x.State != "connected" || len(x.Results) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if x.Generation < t.generation || (x.Generation == t.generation && x.Revision <= t.revision) {
		return
	}
	if x.Generation != t.generation || t.last == nil {
		t.last = make(map[string]time.Time)
	}
	t.generation, t.revision = x.Generation, x.Revision
	samples := make(map[string]service.Sample)
	for _, r := range x.Results {
		id := r.Address.NodeID
		if r.Quality == "BAD" || !r.Time.After(t.last[id]) || r.Value.Elements != nil {
			continue
		}
		var v float64
		switch r.Value.Type {
		case "Float", "Double":
			v = r.Value.Real
		case "Boolean":
			if r.Value.Boolean {
				v = 1
			}
		default:
			var err error
			v, err = strconv.ParseFloat(r.Value.Integer, 64)
			if err != nil {
				continue
			}
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		t.last[id] = r.Time
		samples[id] = service.Sample{Time: r.Time, Value: v}
		if len(samples) == 1000 {
			break
		}
	}
	c.RecordSamples(samples)
}

// Only reached after the shared POST, Host and Origin checks. No file paths,
// executable names or AI service URLs are accepted from the browser.
func (s *server) workspace(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	var q struct {
		Name     string      `json:"name"`
		Session  int64       `json:"session"`
		IDs      []string    `json:"ids"`
		Minutes  int         `json:"minutes"`
		Revision string      `json:"revision"`
		Indexes  []int       `json:"indexes"`
		Key      string      `json:"key"`
		Model    string      `json:"model"`
		Question string      `json:"question"`
		Evidence ai.Snapshot `json:"evidence"`
		Approved bool        `json:"approved"`
		Limit    int         `json:"limit"`
	}
	w.Header().Set("Cache-Control", "no-store")
	fail := func(err error) {
		status := http.StatusBadRequest
		var reqErr *requestError
		if errors.As(err, &reqErr) {
			status = reqErr.status
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	if op != "import" {
		if err := decode(w, r, &q); err != nil {
			fail(err)
			return
		}
	}
	var data any
	var err error
	switch op {
	case "packets":
		data = s.c.Snapshot().Packets
	case "connections":
		data, err = s.c.Connections(200)
	case "logs":
		data, err = s.c.LogHistory(1000)
	case "session":
		var logs []service.LogLine
		var events []device.Event
		logs, events, err = s.c.SessionRecords(q.Session, 500)
		data = map[string]any{"logs": logs, "events": events}
	case "failed":
		if q.Name == "" {
			data, err = s.c.FailedEvidenceFiles()
		} else {
			data, err = s.c.InspectFailedEvidence(q.Name)
		}
	case "trend":
		if len(q.IDs) == 0 || len(q.IDs) > 50 || q.Minutes < 1 || q.Minutes > 1440 {
			fail(errors.New("每页最多查询 50 个点位的 24 小时趋势"))
			return
		}
		data, err = s.c.History(q.IDs, time.Now().Add(-time.Duration(q.Minutes)*time.Minute))
	case "update":
		data, err = update.Latest(ctx, &http.Client{Timeout: 8 * time.Second})
	case "ai":
		if !q.Approved {
			fail(errors.New("请先确认要发送的诊断证据"))
			return
		}
		client := ai.Client{Key: q.Key, Model: q.Model}
		timeout, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		var result ai.Response
		result, err = client.Analyze(timeout, q.Evidence, q.Question)
		if err == nil {
			data = result.Result.Markdown() + "\n" + result.Metadata()
		}
	case "demo-sessions":
		target := s.c.Snapshot().DemoTarget
		if !q.Approved || target == "" || q.Limit < 1 || q.Limit > 10 {
			fail(errors.New("仅可对已启动的本机演示服务确认测试 1–10 个会话"))
			return
		}
		data, err = opcua.ProbeSessions(ctx, target, opcua.DefaultOptions(), q.Limit, func(int) {})
	case "import":
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			fail(errors.New("请选择 xlsx 属性表"))
			return
		}
		data, err = s.importSheet(ctx, http.MaxBytesReader(w, r.Body, 16<<20))
	case "export", "identifier", "verify-identifier":
		x := s.c.Snapshot()
		if q.Revision != strconv.FormatUint(x.Revision, 10) || len(q.Indexes) == 0 || len(q.Indexes) > len(x.Results) {
			fail(errors.New("请选择当前结果中的点位，数据变化时请暂停刷新后再导出"))
			return
		}
		if op == "verify-identifier" {
			i := q.Indexes[0]
			if i < 0 || i >= len(x.Results) {
				fail(errors.New("点位序号无效"))
				return
			}
			r := x.Results[i]
			if a, e := viscada.ParseIdentifier(q.Name); e == nil && a.NodeID == r.Address.NodeID {
				problem, want := viscada.Verify(q.Name, r)
				if problem == "" {
					problem = "属性标识校验通过"
				}
				if want != "" {
					problem += " · 建议标识 " + want
				}
				data = problem
			} else {
				data, err = viscada.Identifier(r.Address.NodeID, r.Kind())
			}
			break
		}
		rows := make([]viscada.Attribute, 0, len(q.Indexes))
		for _, i := range q.Indexes {
			if i < 0 || i >= len(x.Results) {
				fail(errors.New("点位序号无效"))
				return
			}
			row, e := viscada.FromResult(x.Results[i])
			if e != nil {
				fail(fmt.Errorf("%s：%w", x.Results[i].Address.NodeID, e))
				return
			}
			rows = append(rows, row)
		}
		if op == "identifier" {
			data = rows[0].Identifier
			break
		}
		var buf bytes.Buffer
		if err = viscada.WriteAttributes(ctx, &buf, rows, nil); err == nil {
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			w.Write(buf.Bytes())
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (s *server) importSheet(ctx context.Context, src io.Reader) (int, error) {
	raw, err := io.ReadAll(src)
	if err != nil {
		return 0, err
	}
	b := bytes.NewReader(raw)
	z, err := zip.NewReader(b, int64(len(raw)))
	if err != nil {
		return 0, errors.New("无效的 xlsx 属性表")
	}
	remaining := uint64(96 << 20)
	for _, f := range z.File {
		if f.UncompressedSize64 > remaining {
			return 0, errors.New("工作簿展开后超过 96 MiB")
		}
		remaining -= f.UncompressedSize64
	}
	rows, err := viscada.ReadAttributes(ctx, b, int64(len(raw)), nil)
	if err != nil {
		return 0, err
	}
	var points []service.Point
	var names []string
	for _, row := range rows {
		a, e := viscada.ParseIdentifier(row.Identifier)
		if e != nil {
			return 0, fmt.Errorf("属性表第 %d 行：%w", row.Row, e)
		}
		points = append(points, service.Point{Address: a.NodeID, Type: a.Type, Count: a.Count})
		names = append(names, row.Name)
	}
	return len(points), s.c.ValidatePoints(ctx, "viSCADA", points, names)
}
