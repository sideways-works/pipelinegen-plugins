//go:build plan9

package store

import "context"

func (s *Store) Plan9(ctx context.Context) error { return s.db.Exec(ctx, "DELETE FROM plan9") }
