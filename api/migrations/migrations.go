// Package migrations carries the SQL migration files inside the program and
// applies them.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	// GO: a blank import (`_`) loads a package only for its side effect. This
	// one registers the "pgx" driver with database/sql, the standard database
	// interface that goose uses.
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// files holds every .sql file of this folder, copied into the binary when it
// is compiled. The running container needs no migration files on disk.
//
// GO: the comment below is a compiler directive, not a remark. It must sit
// right above the variable it fills.
//
//go:embed *.sql
var files embed.FS

// Run applies every migration that the database has not seen yet, in order.
// Running it again when nothing is new does nothing.
func Run(ctx context.Context, databaseURL string) error {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		// GO (wrapping): %w puts the original error inside the new one. The
		// message gains context ("open database: ...") and the cause is still
		// there for errors.Is and errors.As to find.
		return fmt.Errorf("open database: %w", err)
	}
	// GO (defer): run this when the function returns, whichever return it
	// is. It is how resources are released: close what you opened, next to
	// where you opened it.
	defer db.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, files)
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}
