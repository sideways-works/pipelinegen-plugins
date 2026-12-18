package store

import "context"

func (s *Store) Translate(ctx context.Context, built string) error {
	return s.db.Exec(ctx, built, "en")
}

func (s *Store) Read(ctx context.Context, id int) error {
	return s.db.Exec(ctx, "SELECT title FROM notes WHERE id = $1", id)
}
