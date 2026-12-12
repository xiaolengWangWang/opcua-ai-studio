package web

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"

	"opcua-ai-studio/internal/recorder"
	"opcua-ai-studio/internal/service"
)

// A detached browser tab must never fall back to the primary connection.
// Controllers outlive tab refreshes and can be reopened from the File menu.
type windowSet struct {
	mu     sync.Mutex
	items  map[string]*server
	closed bool
}

func (s *server) CloseWindows() error {
	s.windows.mu.Lock()
	s.windows.closed = true
	items := s.windows.items
	s.windows.items = nil
	s.windows.mu.Unlock()
	var err error
	for _, child := range items {
		err = errors.Join(err, child.c.Close())
	}
	return err
}

func (s *server) windowAPI(w http.ResponseWriter, r *http.Request, op string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	var q struct {
		ID string `json:"id"`
	}
	if r.Method != http.MethodPost || decode(w, r, &q) != nil {
		rejectRequest(w, "请使用 JSON POST 请求")
		return
	}
	set := &s.windows
	set.mu.Lock()
	defer set.mu.Unlock()
	var data any
	switch op {
	case "new":
		if set.closed || len(set.items) >= 8 {
			rejectRequest(w, "无法新建窗口，请先在文件菜单中关闭不用的连接窗口")
			return
		}
		root := s.c.Snapshot().RecordDir
		if root == "" {
			rejectRequest(w, "无法确定记录目录")
			return
		}
		if set.items == nil {
			set.items = make(map[string]*server)
		}
		id := rand.Text()
		c := service.New(service.Options{
			RecordDir:     filepath.Join(root, "windows", id),
			RecordProfile: recorder.ProfileWebServer,
		})
		set.items[id] = NewVersion(c, s.host, s.version)
		data = id
	case "list":
		type entry struct{ ID, Target, State string }
		list := []entry{}
		for id, child := range set.items {
			x := child.c.Snapshot()
			list = append(list, entry{id, x.Target, x.State})
		}
		data = list
	case "close":
		child := set.items[q.ID]
		if child == nil {
			rejectRequest(w, "独立窗口已经关闭")
			return
		}
		delete(set.items, q.ID)
		if err := child.c.Close(); err != nil {
			rejectRequest(w, err.Error())
			return
		}
		data = true
	default:
		rejectRequest(w, "未知窗口操作")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}
