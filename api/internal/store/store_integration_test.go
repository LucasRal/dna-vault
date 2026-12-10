package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"dna-vault/api/migrations"
)

// These tests need a real PostgreSQL. They run when TEST_DATABASE_URL is set
// (`make test-integration` starts one and sets it) and are skipped otherwise,
// so `make test` stays fast and needs no database.

// newTestStore creates a fresh, empty database for one test, applies the
// migrations to it, and returns a Store connected to it. The database is
// dropped when the test ends.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	adminURL := os.Getenv("TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("TEST_DATABASE_URL is not set; run `make test-integration`")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("cannot connect to the test database server: %v", err)
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("cannot create the database %s: %v", name, err)
	}

	// The same server, but the new database: replace the last path segment.
	testURL := adminURL[:strings.LastIndex(adminURL, "/")+1] + name
	if i := strings.Index(adminURL, "?"); i >= 0 {
		testURL += adminURL[i:]
	}

	if err := migrations.Run(ctx, testURL); err != nil {
		t.Fatalf("migrations failed: %v", err)
	}
	st, err := Open(ctx, testURL)
	if err != nil {
		t.Fatalf("cannot open the store: %v", err)
	}

	// t.Cleanup registers work to do when the test ends, pass or fail.
	t.Cleanup(func() {
		st.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(ctx)
	})
	return st
}

func newPackage(owner, fileName string) NewPackage {
	id := uuid.NewString()
	return NewPackage{
		ID: id, Owner: owner, FileName: fileName, SizeBytes: 42,
		SHA256:    strings.Repeat("ab", 32),
		UploadKey: "uploads/" + id,
	}
}

// count returns the number of rows a query's WHERE clause matches.
func count(t *testing.T, st *Store, table, where string, args ...any) int {
	t.Helper()
	var n int
	query := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s", table, where)
	if err := st.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count on %s failed: %v", table, err)
	}
	return n
}

func TestCreatePackageWritesThePackageTheJobAndTheAuditEvent(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	in := newPackage("demo", "report.pdf.enc")

	pkg, err := st.CreatePackage(ctx, in)
	if err != nil {
		t.Fatalf("CreatePackage failed: %v", err)
	}

	if pkg.ID != in.ID || pkg.Status != "uploaded" || pkg.FileName != "report.pdf.enc" ||
		pkg.SizeBytes != 42 || pkg.SHA256 != in.SHA256 || pkg.Owner != "demo" {
		t.Errorf("unexpected package: %+v", pkg)
	}
	if pkg.CreatedAt.IsZero() || time.Since(pkg.CreatedAt) > time.Minute {
		t.Errorf("created_at = %v, want about now", pkg.CreatedAt)
	}
	if pkg.FailureReason != nil || pkg.StrandCount != nil || pkg.PurgedAt != nil || pkg.LatestRecovery != nil {
		t.Errorf("fields that have no value yet must be nil: %+v", pkg)
	}

	if n := count(t, st, "packages", "id = $1 AND upload_key = $2", in.ID, in.UploadKey); n != 1 {
		t.Errorf("%d package rows, want 1", n)
	}
	if n := count(t, st, "jobs", "package_id = $1 AND kind = 'encode' AND status = 'queued'", in.ID); n != 1 {
		t.Errorf("%d queued encode jobs, want 1", n)
	}
	if n := count(t, st, "audit_events",
		"package_id = $1 AND actor = 'customer:demo' AND action = 'package.uploaded' AND detail->>'file_name' = 'report.pdf.enc'", in.ID); n != 1 {
		t.Errorf("%d audit events, want 1", n)
	}
}

func TestCreatePackageIsAllOrNothing(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	// Make the LAST of the three inserts fail, in this test database only: a
	// trigger that refuses every new audit event.
	_, err := st.pool.Exec(ctx, `
		CREATE FUNCTION refuse() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'audit events are refused in this test'; END
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events
		FOR EACH ROW EXECUTE FUNCTION refuse();`)
	if err != nil {
		t.Fatalf("cannot install the failing trigger: %v", err)
	}

	_, err = st.CreatePackage(ctx, newPackage("demo", "a.enc"))

	if err == nil {
		t.Fatal("CreatePackage succeeded although the audit event was refused")
	}
	// The package and the job were inserted before the failure. The rollback
	// must have removed them: all three rows exist, or none.
	if n := count(t, st, "packages", "true"); n != 0 {
		t.Errorf("%d package rows left after a failed transaction, want 0", n)
	}
	if n := count(t, st, "jobs", "true"); n != 0 {
		t.Errorf("%d job rows left after a failed transaction, want 0", n)
	}
}

func TestListPackagesReturnsTheOwnersPackagesNewestFirst(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	first, second, theirs := newPackage("demo", "first.enc"), newPackage("demo", "second.enc"), newPackage("someone-else", "theirs.enc")
	for _, p := range []NewPackage{first, second, theirs} {
		if _, err := st.CreatePackage(ctx, p); err != nil {
			t.Fatalf("CreatePackage failed: %v", err)
		}
	}
	// Make the order certain whatever the clock resolution.
	if _, err := st.pool.Exec(ctx, "UPDATE packages SET created_at = created_at - interval '1 hour' WHERE id = $1", first.ID); err != nil {
		t.Fatal(err)
	}

	list, err := st.ListPackages(ctx, "demo")
	if err != nil {
		t.Fatalf("ListPackages failed: %v", err)
	}

	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Errorf("list = %+v, want second then first", list)
	}

	empty, err := st.ListPackages(ctx, "nobody")
	if err != nil || len(empty) != 0 {
		t.Errorf("list for an unknown owner = %v, %v; want empty, nil", empty, err)
	}
}

func TestGetPackageHidesOtherOwnersPackages(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	in := newPackage("demo", "mine.enc")
	if _, err := st.CreatePackage(ctx, in); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetPackage(ctx, "demo", in.ID)
	if err != nil || got.ID != in.ID {
		t.Errorf("GetPackage = %+v, %v; want the package", got, err)
	}

	// errors.Is asks "is this error, or one it wraps, ErrNotFound?".
	if _, err := st.GetPackage(ctx, "someone-else", in.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner got err = %v, want ErrNotFound", err)
	}
	if _, err := st.GetPackage(ctx, "demo", uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown id got err = %v, want ErrNotFound", err)
	}
}

func TestPackageShowsItsLatestRecovery(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	in := newPackage("demo", "a.enc")
	if _, err := st.CreatePackage(ctx, in); err != nil {
		t.Fatal(err)
	}
	// An older failed request and a newer open one.
	_, err := st.pool.Exec(ctx, `
		INSERT INTO recovery_requests (package_id, requested_by, status, failure_reason, error_rate, created_at, finished_at)
		VALUES ($1, 'demo', 'failed', 'too many errors', 0.04, now() - interval '1 hour', now() - interval '50 minutes');
		`, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO recovery_requests (package_id, requested_by) VALUES ($1, 'demo')`, in.ID); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetPackage(ctx, "demo", in.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.LatestRecovery == nil || got.LatestRecovery.Status != "requested" || got.LatestRecovery.PackageID != in.ID {
		t.Errorf("latest recovery = %+v, want the open request", got.LatestRecovery)
	}
}

func TestMigrationsCanRunTwice(t *testing.T) {
	st := newTestStore(t) // already migrated once
	url := st.pool.Config().ConnString()

	if err := migrations.Run(context.Background(), url); err != nil {
		t.Errorf("running the migrations a second time failed: %v", err)
	}
}

func TestAPackageIDCanBeUsedOnlyOnce(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	p := newPackage("demo", "a.enc")

	if taken, err := st.PackageIDTaken(ctx, p.ID); err != nil || taken {
		t.Fatalf("PackageIDTaken before = %v, %v; want false", taken, err)
	}
	if _, err := st.CreatePackage(ctx, p); err != nil {
		t.Fatal(err)
	}
	if taken, err := st.PackageIDTaken(ctx, p.ID); err != nil || !taken {
		t.Fatalf("PackageIDTaken after = %v, %v; want true", taken, err)
	}
	// Whoever asks: an id in use is in use, even by another owner.
	again := newPackage("someone-else", "b.enc")
	again.ID = p.ID
	if _, err := st.CreatePackage(ctx, again); !errors.Is(err, ErrIDTaken) {
		t.Errorf("a second package with the same id gave %v, want ErrIDTaken", err)
	}
}
