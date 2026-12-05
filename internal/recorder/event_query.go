package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const (
	defaultUnifiedEventLimit = 50
	maxUnifiedEventLimit     = 200
)

var ErrEventCursorVolumeNotFound = errors.New("SQLite event cursor volume not found")

// UnifiedEventFilter selects rows from the hot events table. It deliberately
// excludes payload BLOBs; callers fetch payloads only in an event detail view.
type UnifiedEventFilter struct {
	SessionUID string
	Direction  string
	ErrorsOnly bool
	FromMS     int64
	ToMS       int64
	Limit      int
}

// UnifiedEventCursor is volume-qualified because events.id is local to a volume.
type UnifiedEventCursor struct {
	VolumeID string
	EventID  int64
}

type UnifiedEventRecord struct {
	VolumeID   string
	EventID    int64
	SessionUID string
	Protocol   string
	Target     string
	RequestID  string
	Direction  string
	Status     string
	CreatedAt  int64
	RTTUS      sql.NullInt64
	PayloadLen int64
	Summary    string
	MetaJSON   string
}

type UnifiedEventPage struct {
	Items []UnifiedEventRecord
	Next  *UnifiedEventCursor
}

func normalizeUnifiedEventFilter(filter UnifiedEventFilter) (UnifiedEventFilter, error) {
	if filter.Direction != "" && filter.Direction != "TX" && filter.Direction != "RX" && filter.Direction != "SYS" {
		return filter, fmt.Errorf("invalid event direction %q", filter.Direction)
	}
	if filter.FromMS > 0 && filter.ToMS > 0 && filter.FromMS > filter.ToMS {
		return filter, errors.New("event time range start exceeds end")
	}
	if filter.Limit <= 0 {
		filter.Limit = defaultUnifiedEventLimit
	}
	if filter.Limit > maxUnifiedEventLimit {
		filter.Limit = maxUnifiedEventLimit
	}
	return filter, nil
}

func queryUnifiedEvents(ctx context.Context, db *sql.DB, volumeID string, filter UnifiedEventFilter, beforeID int64, match string, limit int) ([]UnifiedEventRecord, error) {
	from := `FROM events e
		JOIN sessions s ON s.id = e.session_id`
	if match != "" {
		from = `FROM events_fts
			JOIN events e ON e.id = events_fts.rowid
			JOIN sessions s ON s.id = e.session_id`
	}
	where := []string{"1=1"}
	args := make([]any, 0, 8)
	if match != "" {
		where = append(where, "events_fts MATCH ?")
		args = append(args, match)
	}
	if filter.SessionUID != "" {
		where = append(where, "s.session_uid = ?")
		args = append(args, filter.SessionUID)
	}
	if filter.Direction != "" {
		where = append(where, "e.direction = ?")
		args = append(args, filter.Direction)
	}
	if filter.ErrorsOnly {
		where = append(where, "e.status != 'SUCCESS'")
	}
	if filter.FromMS > 0 {
		where = append(where, "e.created_at >= ?")
		args = append(args, filter.FromMS)
	}
	if filter.ToMS > 0 {
		where = append(where, "e.created_at <= ?")
		args = append(args, filter.ToMS)
	}
	if beforeID > 0 {
		where = append(where, "e.id < ?")
		args = append(args, beforeID)
	}
	args = append(args, limit)
	query := `SELECT e.id, s.session_uid, s.protocol, s.target, e.request_id,
		e.direction, e.status, e.created_at, e.rtt_us, e.payload_len, e.summary, e.meta_json
	` + from + " WHERE " + strings.Join(where, " AND ") +
		" ORDER BY e.id DESC LIMIT ?"

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UnifiedEventRecord, 0, limit)
	for rows.Next() {
		var item UnifiedEventRecord
		item.VolumeID = volumeID
		if err := rows.Scan(&item.EventID, &item.SessionUID, &item.Protocol, &item.Target,
			&item.RequestID, &item.Direction, &item.Status, &item.CreatedAt,
			&item.RTTUS, &item.PayloadLen, &item.Summary, &item.MetaJSON); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// QueryEventsCursor returns a page across volumes, newest volume first and
// descending by volume-local event ID. The cursor always includes its volume UID.
func (u *UnifiedRecorder) QueryEventsCursor(ctx context.Context, filter UnifiedEventFilter, cursor *UnifiedEventCursor) (UnifiedEventPage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	filter, err := normalizeUnifiedEventFilter(filter)
	if err != nil {
		return UnifiedEventPage{}, err
	}
	if cursor != nil && (strings.TrimSpace(cursor.VolumeID) == "" || cursor.EventID <= 0) {
		return UnifiedEventPage{}, errors.New("invalid SQLite event cursor")
	}
	files, err := u.readFiles()
	if err != nil {
		return UnifiedEventPage{}, err
	}

	page := UnifiedEventPage{Items: make([]UnifiedEventRecord, 0, filter.Limit)}
	started := cursor == nil
	cursorFound := cursor == nil
	hasMore := false
	stop := false

	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return UnifiedEventPage{}, err
		}
		err := u.withReadOnlyFile(path, func(db *sql.DB) error {
			var volumeID string
			if err := db.QueryRowContext(ctx, "SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&volumeID); err != nil {
				return err
			}
			if !started {
				if volumeID != cursor.VolumeID {
					return nil
				}
				started = true
				cursorFound = true
			}

			remaining := filter.Limit - len(page.Items)
			queryLimit := remaining + 1
			if remaining <= 0 {
				queryLimit = 1
			}
			beforeID := int64(0)
			if cursor != nil && volumeID == cursor.VolumeID {
				beforeID = cursor.EventID
			}
			rows, err := queryUnifiedEvents(ctx, db, volumeID, filter, beforeID, "", queryLimit)
			if err != nil {
				return err
			}
			if remaining <= 0 {
				if len(rows) > 0 {
					hasMore = true
					stop = true
				}
				return nil
			}
			if len(rows) > remaining {
				page.Items = append(page.Items, rows[:remaining]...)
				hasMore = true
				stop = true
				return nil
			}
			page.Items = append(page.Items, rows...)
			return nil
		})
		if errors.Is(err, sql.ErrNoRows) {
			return UnifiedEventPage{}, fmt.Errorf("read volume metadata %s: %w", path, err)
		}
		if err != nil {
			return UnifiedEventPage{}, fmt.Errorf("query SQLite volume %s: %w", path, err)
		}
		if stop {
			break
		}
	}
	if !cursorFound {
		return UnifiedEventPage{}, ErrEventCursorVolumeNotFound
	}
	if hasMore && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		page.Next = &UnifiedEventCursor{VolumeID: last.VolumeID, EventID: last.EventID}
	}
	return page, nil
}

// SearchEventsFTS searches summaries across all v1.6 volumes. The MATCH value
// is bound as a SQL parameter; no raw SQL is accepted. Results never include BLOBs.
func (u *UnifiedRecorder) SearchEventsFTS(ctx context.Context, query string, filter UnifiedEventFilter) ([]UnifiedEventRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("FTS search query is empty")
	}
	if len(query) > 512 {
		return nil, errors.New("FTS search query exceeds 512 bytes")
	}
	filter, err := normalizeUnifiedEventFilter(filter)
	if err != nil {
		return nil, err
	}
	files, err := u.readFiles()
	if err != nil {
		return nil, err
	}
	out := make([]UnifiedEventRecord, 0, filter.Limit)
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(out) >= filter.Limit {
			break
		}
		err := u.withReadOnlyFile(path, func(db *sql.DB) error {
			var volumeID string
			if err := db.QueryRowContext(ctx, "SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&volumeID); err != nil {
				return err
			}
			rows, err := queryUnifiedEvents(ctx, db, volumeID, filter, 0, query, filter.Limit-len(out))
			if err != nil {
				return err
			}
			out = append(out, rows...)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("search SQLite volume %s: %w", path, err)
		}
	}
	return out, nil
}
