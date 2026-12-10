// Package store is the only code that talks to PostgreSQL. The rest of the API
// sees Go values and functions, never SQL.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a package does not exist or belongs to someone
// else. The two cases are deliberately the same: an outsider must not learn
// that an id exists.
//
// GO: an error declared once as a variable is a "sentinel". Callers recognise
// it with errors.Is(err, store.ErrNotFound).
var ErrNotFound = errors.New("not found")

// ErrIDTaken is returned by CreatePackage when the id is already in use.
var ErrIDTaken = errors.New("the package id is already in use")

// Package is one row of the packages table, plus its most recent recovery.
//
// GO (pointers as "maybe"): a field of type *string is a pointer to a string.
// It can be nil, which is how a NULL column is represented. A plain string
// could not tell NULL from "".
type Package struct {
	ID             string
	Owner          string
	FileName       string
	SizeBytes      int64
	SHA256         string
	Status         string
	FailureReason  *string
	StrandCount    *int
	UploadKey      *string // where the encrypted file is; nil once purged
	DesignKey      *string // where the DNA design is; nil until encoded and once purged
	PurgedAt       *time.Time
	LatestRecovery *Recovery
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Recovery is one row of the recovery_requests table.
type Recovery struct {
	ID            string
	PackageID     string
	Status        string
	ErrorRate     *float64 // the share of wrong letters in the lab's read
	ReadSeed      *int64   // the seed of that read
	FailureReason *string
	CreatedAt     time.Time
	FinishedAt    *time.Time
	Report        *DecodeReport // what the decode counted; nil until it ran
	ExpiresAt     *time.Time    // until when the restored file can be downloaded
	DownloadedAt  *time.Time    // when the customer downloaded it
}

// NewPackage is what the upload handler knows when the bytes are stored.
type NewPackage struct {
	ID        string // chosen by the handler, so the object key can use it
	Owner     string
	FileName  string
	SizeBytes int64
	SHA256    string
	UploadKey string // where the bytes are in the object store
}

// Store gives access to the database through a pool of connections.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database and checks that it answers.
//
// GO (context): ctx is the first parameter of every function that waits on
// something (a database, a network). It carries a deadline and a "stop"
// signal: when the HTTP client goes away or the server shuts down, the context
// is cancelled and the query in progress is abandoned instead of running for
// nobody.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	// GO: &Store{...} creates the struct and returns a pointer to it, so
	// every caller shares the same pool.
	return &Store{pool: pool}, nil
}

// Close releases every connection.
//
// GO (methods): `func (s *Store) Close()` is a method on Store. `s` plays the
// role of `this`, but it is an ordinary named parameter.
func (s *Store) Close() {
	s.pool.Close()
}

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// packageColumns is the SELECT list shared by every query that returns a
// package. The LEFT JOIN LATERAL below adds its newest recovery request, or
// NULLs when it has none.
const packageColumns = `
	p.id::text, p.owner, p.file_name, p.size_bytes, p.sha256, p.status,
	p.failure_reason, p.strand_count, p.upload_key, p.design_key, p.purged_at,
	p.created_at, p.updated_at,
	r.id::text, r.status, r.error_rate, r.read_seed, r.failure_reason, r.created_at, r.finished_at,
	r.report, r.expires_at, r.downloaded_at`

const latestRecoveryJoin = `
	LEFT JOIN LATERAL (
		SELECT * FROM recovery_requests
		WHERE package_id = p.id
		ORDER BY created_at DESC
		LIMIT 1
	) r ON true`

// CreatePackage records an upload: the package, the job that will encode it,
// and the audit event, in ONE transaction.
//
// A transaction makes several statements behave as one. Either all three rows
// exist afterwards, or none does. Without it, a crash between two inserts
// could leave a package that no job will ever pick up.
func (s *Store) CreatePackage(ctx context.Context, p NewPackage) (Package, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Package{}, fmt.Errorf("begin transaction: %w", err)
	}
	// Whatever happens below, undo the transaction when we leave, unless it
	// was committed: after a successful Commit, Rollback does nothing. This
	// one line covers every early `return` in the function.
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO packages (id, owner, file_name, size_bytes, sha256, upload_key)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		p.ID, p.Owner, p.FileName, p.SizeBytes, p.SHA256, p.UploadKey)
	// 23505 is PostgreSQL's code for "unique violation": here, the primary
	// key. *pgconn.PgError is pgx's type for an error sent by the database.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Package{}, ErrIDTaken
	}
	if err != nil {
		return Package{}, fmt.Errorf("insert package: %w", err)
	}

	_, err = tx.Exec(ctx, `INSERT INTO jobs (package_id, kind) VALUES ($1, 'encode')`, p.ID)
	if err != nil {
		return Package{}, fmt.Errorf("insert encode job: %w", err)
	}

	// The detail is JSON. Facts about the file, never its content.
	detail, err := json.Marshal(map[string]any{
		"file_name":  p.FileName,
		"size_bytes": p.SizeBytes,
		"sha256":     p.SHA256,
	})
	if err != nil {
		return Package{}, fmt.Errorf("encode audit detail: %w", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_events (package_id, actor, action, detail)
		VALUES ($1, $2, 'package.uploaded', $3)`,
		p.ID, "customer:"+p.Owner, detail)
	if err != nil {
		return Package{}, fmt.Errorf("insert audit event: %w", err)
	}

	// Read the row back inside the transaction, to return what the database
	// really stored (its defaults and timestamps included).
	row := tx.QueryRow(ctx, `SELECT `+packageColumns+` FROM packages p `+latestRecoveryJoin+` WHERE p.id = $1`, p.ID)
	pkg, err := scanPackage(row)
	if err != nil {
		return Package{}, fmt.Errorf("read new package: %w", err)
	}

	// Nothing is visible to anyone else until this line succeeds.
	if err := tx.Commit(ctx); err != nil {
		return Package{}, fmt.Errorf("commit: %w", err)
	}
	return pkg, nil
}

// PackageIDTaken reports whether any package, of any owner, has this id.
// Unlike GetPackage it is not scoped to an owner: an id is taken for everyone.
func (s *Store) PackageIDTaken(ctx context.Context, id string) (bool, error) {
	var taken bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM packages WHERE id = $1)`, id).Scan(&taken)
	if err != nil {
		return false, fmt.Errorf("check package id: %w", err)
	}
	return taken, nil
}

// ListPackages returns the packages of one owner, newest first.
func (s *Store) ListPackages(ctx context.Context, owner string) ([]Package, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+packageColumns+`
		FROM packages p `+latestRecoveryJoin+`
		WHERE p.owner = $1
		ORDER BY p.created_at DESC`, owner)
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	defer rows.Close()

	// An empty slice, not nil, so that an empty list becomes [] in JSON.
	packages := []Package{}
	for rows.Next() {
		pkg, err := scanPackage(rows)
		if err != nil {
			return nil, fmt.Errorf("read package: %w", err)
		}
		packages = append(packages, pkg)
	}
	// rows.Next() also stops on an error; rows.Err() tells which it was.
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	return packages, nil
}

// GetPackage returns one package of one owner, or ErrNotFound.
func (s *Store) GetPackage(ctx context.Context, owner, id string) (Package, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+packageColumns+`
		FROM packages p `+latestRecoveryJoin+`
		WHERE p.id = $1 AND p.owner = $2`, id, owner)

	pkg, err := scanPackage(row)
	// errors.Is looks through wrapped errors for a specific one. Here: "the
	// query matched no row", which is not a failure but our ErrNotFound.
	if errors.Is(err, pgx.ErrNoRows) {
		return Package{}, ErrNotFound
	}
	if err != nil {
		return Package{}, fmt.Errorf("get package: %w", err)
	}
	return pkg, nil
}

// scanner is anything a row can be read from: a single row or a row of a list.
//
// GO (interfaces): an interface lists methods. Any type that has them fits,
// without declaring it. Both pgx.Row and pgx.Rows have Scan, so both can be
// passed here.
type scanner interface {
	Scan(dest ...any) error
}

// scanPackage copies one result row into a Package.
func scanPackage(row scanner) (Package, error) {
	var pkg Package
	// The recovery columns are all NULL when there is no recovery, so they are
	// read into pointers first.
	var (
		recoveryID       *string
		recoveryStatus   *string
		recoveryRate     *float64
		recoverySeed     *int64
		recoveryReason   *string
		recoveryCreated  *time.Time
		recoveryFinished *time.Time
		recoveryReport   []byte // JSON, or nil
		recoveryExpires  *time.Time
		recoveryDownload *time.Time
	)
	// Scan needs the ADDRESS of each destination (&x) so it can write into it.
	err := row.Scan(
		&pkg.ID, &pkg.Owner, &pkg.FileName, &pkg.SizeBytes, &pkg.SHA256, &pkg.Status,
		&pkg.FailureReason, &pkg.StrandCount, &pkg.UploadKey, &pkg.DesignKey, &pkg.PurgedAt,
		&pkg.CreatedAt, &pkg.UpdatedAt,
		&recoveryID, &recoveryStatus, &recoveryRate, &recoverySeed, &recoveryReason, &recoveryCreated, &recoveryFinished,
		&recoveryReport, &recoveryExpires, &recoveryDownload,
	)
	if err != nil {
		return Package{}, err
	}
	if recoveryID != nil {
		pkg.LatestRecovery = &Recovery{
			ID:            *recoveryID, // *p reads the value a pointer points to
			PackageID:     pkg.ID,
			Status:        *recoveryStatus,
			ErrorRate:     recoveryRate,
			ReadSeed:      recoverySeed,
			FailureReason: recoveryReason,
			CreatedAt:     *recoveryCreated,
			FinishedAt:    recoveryFinished,
			ExpiresAt:     recoveryExpires,
			DownloadedAt:  recoveryDownload,
		}
		if recoveryReport != nil {
			// json.Unmarshal fills the struct from JSON text, using the
			// same tags that named the fields when it was written.
			var report DecodeReport
			if err := json.Unmarshal(recoveryReport, &report); err != nil {
				return Package{}, fmt.Errorf("read recovery report: %w", err)
			}
			pkg.LatestRecovery.Report = &report
		}
	}
	return pkg, nil
}
