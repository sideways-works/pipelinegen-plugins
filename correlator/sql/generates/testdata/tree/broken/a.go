package broken

import "context"

type execer interface {
	Exec(ctx context.Context, sql string) error
}

func Wipe(ctx context.Context, db execer) error { return db.Exec(ctx, "DELETE FROM notes") }
