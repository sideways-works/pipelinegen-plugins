package store

import (
	"context"
	"fmt"
)

type DB interface {
	Exec(ctx context.Context, sql string, args ...any) error
	CopyFrom(ctx context.Context, table Identifier, cols []string, rows any) (int64, error)
}

type Identifier []string

type Store struct{ db DB }

const insertNote = `INSERT INTO notes (title) VALUES ($1)`

func (s *Store) AddNote(ctx context.Context, title string) error {
	return s.db.Exec(ctx, insertNote, title)
}

func (s *Store) Rename(ctx context.Context, id int, title string) error {
	return s.db.Exec(ctx, `UPDATE app.notes SET title = $2 WHERE id = $1`, id, title)
}

func (s *Store) Tag(ctx context.Context, id int) error {
	const q = "INSERT INTO tags (note_id) " + valuesOne

	return s.db.Exec(ctx, q, id)
}

func (s *Store) Archive(ctx context.Context) error {
	return s.db.Exec(ctx, `WITH gone AS (DELETE FROM notes WHERE done RETURNING id)
		INSERT INTO archive (note_id) SELECT id FROM gone`)
}

func (s *Store) Count(ctx context.Context) error {
	return s.db.Exec(ctx, `WITH n AS (SELECT count(*) FROM notes) SELECT * FROM n`)
}

func (s *Store) Dynamic(ctx context.Context, table string) error {
	return s.db.Exec(ctx, fmt.Sprintf("DELETE FROM %s", table))
}

func (s *Store) Shadowed(ctx context.Context) error {
	insertNote := "INSERT INTO" + " " + "users (name) VALUES ('x')"

	return s.db.Exec(ctx, insertNote)
}

func (s *Store) Load(ctx context.Context, rows any) error {
	_, err := s.db.CopyFrom(ctx, Identifier{"events"}, []string{"id"}, rows)
	if err != nil {
		return err
	}

	return s.db.Exec(ctx, "COPY audit (line) FROM STDIN")
}

func (s *Store) Later(ctx context.Context) func() error {
	return func() error { return s.db.Exec(ctx, "/* later */ TRUNCATE sessions") }
}

func Label() string { return fmt.Sprint("INSERT INTO nothing, this is no SQL") }
