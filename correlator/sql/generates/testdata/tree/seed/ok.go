package seed

import "context"

func Users(ctx context.Context, db execer) error {
	return db.Exec(ctx, "insert into users (name) values ('admin')")
}
