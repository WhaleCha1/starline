package store

import (
	"context"
	"strings"
	"time"
)

// WarningProcesses resolves a bounded set of explicit connection IDs. Do not
// attribute by timestamp alone or arbitrarily choose between reused IDs.
func (s *Store) WarningProcesses(ctx context.Context, ids []string, since, until time.Time) (map[string]string, error) {
	out := make(map[string]string)
	if len(ids) == 0 {
		return out, nil
	}
	args := []any{FormatTime(since), FormatTime(until)}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.reader().QueryContext(ctx, `SELECT conn_id, min(process) FROM conn_sessions
 WHERE close_ts >= ? AND open_ts <= ? AND conn_id IN (`+strings.Repeat("?,", len(ids)-1)+`?)
 GROUP BY conn_id HAVING count(*)=1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = UsageProcess(name)
	}
	return out, rows.Err()
}
