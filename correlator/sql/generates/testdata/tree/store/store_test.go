package store

import "context"

func seedForTests(ctx context.Context, s *Store) error {
	return s.db.Exec(ctx, `INSERT INTO fixtures (id) VALUES (1)`)
}
