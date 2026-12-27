package store

import (
	"context"
	"time"
)

// VisitWarnings reads only the retained slice preceding the in-memory ring.
// The first timestamp includes system lifecycle entries, even in quiet periods.
func (s *Store) VisitWarnings(ctx context.Context, since, before time.Time, needText bool, visit func(SystemLogRecord)) (time.Time, error) {
	var earliest time.Time
	err := s.withReadTx(ctx, func(q sqlQuerier) error {
		var ts string
		if err := q.QueryRowContext(ctx, "SELECT coalesce(min(ts),'') FROM system_logs").Scan(&ts); err != nil {
			return err
		}
		if ts == "" {
			return nil
		}
		var err error
		earliest, err = ParseTime(ts)
		if err != nil || !earliest.Before(before) {
			return err
		}
		fields := "ts,source,level,group_name,conn_id"
		if needText {
			fields += ",message,trace_id"
		}
		rows, err := q.QueryContext(ctx, "SELECT "+fields+" FROM system_logs WHERE ts >= ? AND ts < ? AND level IN ('warn','error')", FormatTime(since), FormatTime(before))
		if err != nil {
			return err
		}
		defer rows.Close()
		var e SystemLogRecord
		dest := []any{&ts, &e.Source, &e.Level, &e.GroupName, &e.ConnID}
		if needText {
			dest = append(dest, &e.Message, &e.TraceID)
		}
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			e.TS, err = ParseTime(ts)
			if err != nil {
				return err
			}
			visit(e)
		}
		return rows.Err()
	})
	return earliest, err
}
