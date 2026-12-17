package seed

import "context"

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) error
}

func Run(ctx context.Context, db execer) error {
	for _, name := range []string{"a", "b"} {
		if err := db.Exec(ctx, `INSERT INTO hosts (name) VALUES ($1) ON CONFLICT DO NOTHING`, name); err != nil {
			return err
		}
	}

	return nil
}
