package recorder

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

// VerifyRecordedSession checks the logical session across daily volumes after
// shutdown. A rotated session is only marked ended in its last volume.
func VerifyRecordedSession(ctx context.Context, dir string, key int64) ([]string, int, error) {
	if key == unifiedSystemSession {
		return nil, 0, errors.New("缺少演示会话编号")
	}
	volumes, err := (&Recorder{root: filepath.Join(dir, "events.sqlite3"), daily: true}).Files()
	if err != nil {
		return nil, 0, err
	}
	var files []string
	var packets int
	var ended bool
	for _, path := range volumes {
		pool, err := openUnifiedReadOnly(path, ProfileDesktop)
		if err != nil {
			return nil, 0, err
		}
		var matches, n int
		var closed bool
		err = pool.db.QueryRowContext(ctx, `SELECT count(*),coalesce(max(ended_at),0)>0,
    coalesce(sum((SELECT count(*) FROM events e WHERE e.session_id=s.id AND e.direction IN ('TX','RX'))),0)
    FROM sessions s WHERE s.id<>? AND json_extract(s.config_json,'$.session_key')=?`, unifiedSystemSession, key).Scan(&matches, &closed, &n)
		if err = errors.Join(err, pool.Close()); err != nil {
			return nil, 0, fmt.Errorf("核对记录 %s: %w", path, err)
		}
		if matches == 0 {
			continue
		}
		if matches != 1 {
			return nil, 0, errors.New("演示会话编号重复")
		}
		files = append(files, path)
		ended = closed
		packets += n
	}
	if len(files) == 0 {
		return nil, 0, errors.New("未找到当前演示会话归档")
	}
	if !ended {
		return nil, 0, errors.New("记录会话未结束")
	}
	return files, packets, nil
}
