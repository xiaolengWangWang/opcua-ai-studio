package recorder

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxAIDiagnosticBytes = 100_000
	maxAIErrorGroups     = 20
	maxAIFaultWindows    = 10
)

var (
	aiIPv4Pattern     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`)
	aiEndpointPattern = regexp.MustCompile(`(?i)opc\.tcp://[^\s,;]+|https?://[^\s,;]+|(?:tcp|udp)://[^\s,;]+`)
	aiNodePattern     = regexp.MustCompile(`(?i)ns=\d+;[isgb]=[^\s,;]+`)
)

type AIDiagnosticOptions struct {
	From time.Time
	To   time.Time
	// IncludeTargets is an explicit opt-in. Raw payloads are never included.
	IncludeTargets bool
}

type aiDiagnosticEvent struct {
	VolumeID   string `json:"volume_id"`
	EventID    int64  `json:"event_id"`
	SessionUID string `json:"session_uid"`
	TimeUTC    string `json:"time_utc"`
	Protocol   string `json:"protocol"`
	Direction  string `json:"direction"`
	Status     string `json:"status"`
	RTTUS      *int64 `json:"rtt_us,omitempty"`
	Summary    string `json:"summary"`
	Target     string `json:"target,omitempty"`
}

type aiDiagnosticErrorGroup struct {
	Status   string `json:"status"`
	Count    int    `json:"count"`
	FirstUTC string `json:"first_utc"`
	LastUTC  string `json:"last_utc"`
}

type aiDiagnosticPackage struct {
	FormatVersion    string                   `json:"format_version"`
	GeneratedUTC     string                   `json:"generated_utc"`
	FromUTC          string                   `json:"from_utc,omitempty"`
	ToUTC            string                   `json:"to_utc,omitempty"`
	VolumeIDs        []string                 `json:"volume_ids"`
	SessionCount     int                      `json:"session_count"`
	EventCount       int                      `json:"event_count"`
	TopErrorGroups   []aiDiagnosticErrorGroup `json:"top_error_groups"`
	FaultEvidence    []aiDiagnosticEvent      `json:"fault_evidence"`
	Truncated        bool                     `json:"truncated"`
	TruncationReason string                   `json:"truncation_reason,omitempty"`
}

type aiErrorAggregate struct {
	count       int
	first, last int64
}

// ExportAIDiagnostic writes a local, bounded .ai.json package. Queries are
// read-only and parameterized. Payload BLOBs and event metadata are never read.
func (u *UnifiedRecorder) ExportAIDiagnostic(ctx context.Context, destination string, options AIDiagnosticOptions) error {
	if destination == "" {
		return errors.New("diagnostic destination is required")
	}
	if !options.To.IsZero() && !options.From.IsZero() && options.To.Before(options.From) {
		return errors.New("diagnostic range end precedes start")
	}
	pkg := aiDiagnosticPackage{
		FormatVersion:  "1.0",
		GeneratedUTC:   time.Now().UTC().Format(time.RFC3339Nano),
		VolumeIDs:      []string{},
		TopErrorGroups: []aiDiagnosticErrorGroup{},
		FaultEvidence:  []aiDiagnosticEvent{},
	}
	if !options.From.IsZero() {
		pkg.FromUTC = options.From.UTC().Format(time.RFC3339Nano)
	}
	if !options.To.IsZero() {
		pkg.ToUTC = options.To.UTC().Format(time.RFC3339Nano)
	}

	groups := make(map[string]*aiErrorAggregate)
	seenSessions := make(map[string]struct{})
	from, to := int64(0), int64(0)
	if !options.From.IsZero() {
		from = options.From.UTC().UnixMilli()
	}
	if !options.To.IsZero() {
		to = options.To.UTC().UnixMilli()
	}
	const timeRange = " WHERE (?=0 OR e.created_at>=?) AND (?=0 OR e.created_at<=?)"
	rangeArgs := []any{from, from, to, to}
	// Rotation and shutdown can replace the active read pool during export.
	err := u.visitVolumeFiles(u.withIndependentReadOnlyFile, func(_ string, db *sql.DB) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var volumeID string
		if err := tx.QueryRowContext(ctx, "SELECT volume_uid FROM volume_meta WHERE id=1").Scan(&volumeID); err != nil {
			return err
		}
		pkg.VolumeIDs = append(pkg.VolumeIDs, volumeID)

		totals, err := tx.QueryContext(ctx, "SELECT e.status, count(*), min(e.created_at), max(e.created_at) FROM events e"+timeRange+" GROUP BY e.status", rangeArgs...)
		if err != nil {
			return err
		}
		defer totals.Close()
		for totals.Next() {
			var status string
			var volume aiErrorAggregate
			if err := totals.Scan(&status, &volume.count, &volume.first, &volume.last); err != nil {
				return err
			}
			pkg.EventCount += volume.count
			if status != "SUCCESS" {
				group := groups[status]
				if group == nil {
					groups[status] = &volume
				} else {
					group.count += volume.count
					group.first = min(group.first, volume.first)
					group.last = max(group.last, volume.last)
				}
			}
		}
		if err := totals.Err(); err != nil {
			return err
		}

		const sessionJoin = " FROM events e JOIN sessions s ON s.id=e.session_id"
		sessions, err := tx.QueryContext(ctx, "SELECT DISTINCT s.session_uid"+sessionJoin+timeRange, rangeArgs...)
		if err != nil {
			return err
		}
		defer sessions.Close()
		for sessions.Next() {
			var uid string
			if err := sessions.Scan(&uid); err != nil {
				return err
			}
			seenSessions[uid] = struct{}{}
		}
		if err := sessions.Err(); err != nil {
			return err
		}

		remaining := maxAIFaultWindows - len(pkg.FaultEvidence)
		if remaining == 0 {
			return nil
		}
		query := `SELECT e.id, s.session_uid, e.created_at, s.protocol, e.direction,
			e.status, e.rtt_us, e.summary, s.target` + sessionJoin + timeRange +
			" AND e.status != 'SUCCESS' ORDER BY e.created_at DESC, e.id DESC LIMIT ?"
		rows, err := tx.QueryContext(ctx, query, append(rangeArgs, remaining)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item aiDiagnosticEvent
			var at int64
			var rtt sql.NullInt64
			var target string
			if err := rows.Scan(&item.EventID, &item.SessionUID, &at, &item.Protocol, &item.Direction, &item.Status, &rtt, &item.Summary, &target); err != nil {
				return err
			}
			item.VolumeID = volumeID
			item.TimeUTC = time.UnixMilli(at).UTC().Format(time.RFC3339Nano)
			if rtt.Valid {
				item.RTTUS = &rtt.Int64
			}
			item.Summary = redactDiagnosticText(item.Summary, target)
			if options.IncludeTargets {
				item.Target = target
			}
			pkg.FaultEvidence = append(pkg.FaultEvidence, item)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("collect AI diagnostic evidence: %w", err)
	}
	pkg.SessionCount = len(seenSessions)
	errorCount := 0
	for status, a := range groups {
		errorCount += a.count
		pkg.TopErrorGroups = append(pkg.TopErrorGroups, aiDiagnosticErrorGroup{
			Status: status, Count: a.count,
			FirstUTC: time.UnixMilli(a.first).UTC().Format(time.RFC3339Nano),
			LastUTC:  time.UnixMilli(a.last).UTC().Format(time.RFC3339Nano),
		})
	}
	sort.Slice(pkg.TopErrorGroups, func(i, j int) bool {
		if pkg.TopErrorGroups[i].Count == pkg.TopErrorGroups[j].Count {
			return pkg.TopErrorGroups[i].Status < pkg.TopErrorGroups[j].Status
		}
		return pkg.TopErrorGroups[i].Count > pkg.TopErrorGroups[j].Count
	})
	if len(pkg.TopErrorGroups) > maxAIErrorGroups {
		pkg.TopErrorGroups = pkg.TopErrorGroups[:maxAIErrorGroups]
	}

	if errorCount > len(pkg.FaultEvidence) {
		pkg.Truncated = true
		pkg.TruncationReason = "evidence_limit"
	}

	encoded, err := json.Marshal(pkg)
	if err != nil {
		return err
	}
	for len(encoded) > maxAIDiagnosticBytes && len(pkg.FaultEvidence) > 0 {
		pkg.FaultEvidence = pkg.FaultEvidence[:len(pkg.FaultEvidence)-1]
		pkg.Truncated = true
		pkg.TruncationReason = "byte_limit"
		encoded, err = json.Marshal(pkg)
		if err != nil {
			return err
		}
	}
	if len(encoded) > maxAIDiagnosticBytes {
		pkg.TopErrorGroups = nil
		pkg.Truncated = true
		pkg.TruncationReason = "byte_limit"
		encoded, err = json.Marshal(pkg)
		if err != nil {
			return err
		}
	}
	if len(encoded) > maxAIDiagnosticBytes {
		return errors.New("diagnostic metadata exceeds 100000-byte limit")
	}

	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".ai-diagnostic-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, destination); err != nil {
		return err
	}
	return nil
}

func redactDiagnosticText(s, target string) string {
	s = aiEndpointPattern.ReplaceAllString(s, "[REDACTED_ENDPOINT]")
	s = aiNodePattern.ReplaceAllString(s, "[REDACTED_NODE]")
	s = aiIPv4Pattern.ReplaceAllString(s, "[REDACTED_ADDRESS]")
	if target != "" {
		s = strings.ReplaceAll(s, target, "[REDACTED_ENDPOINT]")
	}
	if len(s) > 512 {
		s = s[:512]
	}
	return s
}
