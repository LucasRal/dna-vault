package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Event is one line of the audit trail.
type Event struct {
	ID     int64
	Actor  string // 'customer:<id>', 'worker', 'lab'...
	Action string // 'package.uploaded', 'recovery.failed'...
	// GO (json.RawMessage): the detail is stored as JSON and sent as JSON.
	// RawMessage keeps the bytes as they are, instead of decoding them into
	// Go values only to encode them again.
	Detail    json.RawMessage
	CreatedAt time.Time
}

// PackageEvents returns the audit events of one package, oldest first. It
// answers ErrNotFound for a package that does not exist or belongs to someone
// else, exactly like GetPackage.
//
// The trail outlives the purge: the files are gone, what happened to them is
// not. That is what the portal's timeline is drawn from.
func (s *Store) PackageEvents(ctx context.Context, owner, id string) ([]Event, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM packages WHERE id = $1 AND owner = $2)`, id, owner).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check package: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, actor, action, detail, created_at
		FROM audit_events WHERE package_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var e Event
		err := row.Scan(&e.ID, &e.Actor, &e.Action, &e.Detail, &e.CreatedAt)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	return events, nil
}
