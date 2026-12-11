package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"dna-vault/api/internal/store"
)

// sha256Pattern matches 64 lower-case hex characters, as in the contract.
// MustCompile panics on a bad pattern, which is right for a constant: the
// mistake would be ours, found at start-up.
var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// uuidPattern matches a UUID in its canonical lower-case form only.
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// upload handles POST /packages.
//
// The order matters: the bytes go to the object store first, and the database
// rows are written only once the bytes are safely there and checked. Whatever
// goes wrong after the object is written, the object is deleted, so a refused
// upload leaves nothing behind.
func (h *handlers) upload(c *gin.Context) {
	ctx := c.Request.Context()
	max := h.deps.MaxUploadBytes

	fileName := c.Query("file_name")
	if fileName == "" || len(fileName) > 255 {
		writeError(c, http.StatusBadRequest, "bad_request", "The query parameter file_name is required (1 to 255 characters).")
		return
	}
	claimed := c.GetHeader("X-Content-SHA256")
	if !sha256Pattern.MatchString(claimed) {
		writeError(c, http.StatusBadRequest, "bad_request", "The header X-Content-SHA256 must be 64 lower-case hex characters.")
		return
	}
	// If the client announced a size above the limit, refuse before reading.
	if c.Request.ContentLength > max {
		writeError(c, http.StatusRequestEntityTooLarge, "too_large", tooLargeMessage(max))
		return
	}

	// The id is normally chosen here. The browser may choose it instead, so
	// that it can write the id in the key file and hand that file to the
	// customer BEFORE sending anything: nobody should end up with an uploaded
	// file and no key for it.
	//
	// An id from outside is checked twice, because the object key below is
	// built from it:
	//   - its form: a canonical lower-case UUID and nothing else, so it can
	//     never be read as a path;
	//   - its use: an id already taken is refused BEFORE storing anything.
	//     Otherwise the Put below would overwrite another package's file.
	id := c.Query("id")
	if id == "" {
		id = uuid.NewString()
	} else {
		if !uuidPattern.MatchString(id) {
			writeError(c, http.StatusBadRequest, "bad_request", "The query parameter id must be a lower-case UUID.")
			return
		}
		taken, err := h.deps.Store.PackageIDTaken(ctx, id)
		if err != nil {
			internalError(c, "check package id", err)
			return
		}
		if taken {
			writeError(c, http.StatusConflict, "id_taken", "This package id is already in use. Choose another one.")
			return
		}
	}
	key := "uploads/" + id

	// A chain of readers. Each one wraps the one before, and nothing is read
	// until the object store pulls bytes from the end of the chain:
	//
	//   request body -> limited (stops past the limit) -> tee (feeds the hash)
	//
	// So the file streams from the network to the object store, and its size
	// and SHA-256 are worked out on the way, without holding it in memory.
	hasher := sha256.New()
	limited := &limitedReader{source: c.Request.Body, max: max}
	body := io.TeeReader(limited, hasher)

	if err := h.deps.Objects.Put(ctx, key, body); err != nil {
		h.removeObject(ctx, key)
		if limited.exceeded {
			writeError(c, http.StatusRequestEntityTooLarge, "too_large", tooLargeMessage(max))
			return
		}
		internalError(c, "store upload", err)
		return
	}

	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != claimed {
		h.removeObject(ctx, key)
		writeError(c, http.StatusUnprocessableEntity, "checksum_mismatch",
			"The SHA-256 of the body differs from the X-Content-SHA256 header.")
		return
	}

	pkg, err := h.deps.Store.CreatePackage(ctx, store.NewPackage{
		ID:        id,
		Owner:     demoOwner,
		FileName:  fileName,
		SizeBytes: limited.read,
		SHA256:    actual,
		UploadKey: key,
	})
	if errors.Is(err, store.ErrIDTaken) {
		// Two uploads with the same id at the same moment, and the other
		// one won. The object under this key now belongs to that package (or
		// will be caught by its checksum check): it is NOT ours to delete.
		writeError(c, http.StatusConflict, "id_taken", "This package id is already in use. Choose another one.")
		return
	}
	if err != nil {
		// The transaction failed, so no row points at the object: delete it.
		h.removeObject(ctx, key)
		internalError(c, "create package", err)
		return
	}

	c.Header("Location", "/packages/"+pkg.ID)
	c.JSON(http.StatusCreated, toPackageJSON(pkg))
}

// list handles GET /packages.
func (h *handlers) list(c *gin.Context) {
	packages, err := h.deps.Store.ListPackages(c.Request.Context(), demoOwner)
	if err != nil {
		internalError(c, "list packages", err)
		return
	}
	// make(..., 0, n) creates an empty slice with room for n items, so the
	// JSON is [] and not null when there are none.
	out := make([]packageJSON, 0, len(packages))
	for _, pkg := range packages {
		out = append(out, toPackageJSON(pkg))
	}
	c.JSON(http.StatusOK, gin.H{"packages": out})
}

// get handles GET /packages/{id}.
func (h *handlers) get(c *gin.Context) {
	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", "The package id must be a UUID.")
		return
	}

	pkg, err := h.deps.Store.GetPackage(c.Request.Context(), demoOwner, id)
	// GO (error handling): errors are values, so handling them is ordinary
	// `if` code. Check the specific cases first, then the general one.
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "Package not found.")
		return
	}
	if err != nil {
		internalError(c, "get package", err)
		return
	}
	c.JSON(http.StatusOK, toPackageJSON(pkg))
}

// designPreview handles GET /packages/{id}/design-preview: the first strands
// of the DNA design, as FASTA text.
func (h *handlers) designPreview(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", "The package id must be a UUID.")
		return
	}
	// DefaultQuery returns the fallback when the parameter is absent.
	strands, err := strconv.Atoi(c.DefaultQuery("strands", "5"))
	if err != nil || strands < 1 || strands > 50 {
		writeError(c, http.StatusBadRequest, "bad_request", "The query parameter strands must be a number from 1 to 50.")
		return
	}

	pkg, err := h.deps.Store.GetPackage(ctx, demoOwner, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "Package not found.")
		return
	}
	if err != nil {
		internalError(c, "get package", err)
		return
	}

	// No design to show: either it was deleted after vaulting, or it does not
	// exist yet. The two get different answers, so the portal can explain.
	if pkg.DesignKey == nil {
		if pkg.PurgedAt != nil {
			message := "The design was deleted when the package was vaulted."
			if pkg.Status == "failed" {
				message = "The design was deleted: the package failed, and its files are kept only for a limited time."
			}
			writeError(c, http.StatusGone, "design_purged", message)
			return
		}
		writeError(c, http.StatusConflict, "invalid_status",
			fmt.Sprintf("The design is not available while the package is %s.", pkg.Status))
		return
	}

	body, err := h.deps.Objects.Get(ctx, *pkg.DesignKey)
	if err != nil {
		internalError(c, "read design", err)
		return
	}
	defer body.Close()

	preview, err := firstStrands(body, strands)
	if err != nil {
		internalError(c, "read design", err)
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", preview)
}

// firstStrands reads FASTA text and returns its first n strands. It stops
// reading as soon as it has them, so a large design is never read whole.
func firstStrands(fasta io.Reader, n int) ([]byte, error) {
	var out bytes.Buffer
	seen := 0
	scanner := bufio.NewScanner(fasta)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, ">") {
			seen++
			if seen > n {
				break // the title of strand n+1: we have enough
			}
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// removeObject deletes a stored object after a failure.
func (h *handlers) removeObject(ctx context.Context, key string) {
	// The request's context may already be cancelled: a client that
	// disconnects mid-upload is one of the reasons we end up here. The
	// clean-up must still happen, so it gets a context that ignores that
	// cancellation, with its own 10-second limit instead.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	// Always call cancel when done: it releases the timer.
	defer cancel()

	if err := h.deps.Objects.Delete(cleanupCtx, key); err != nil {
		// Nothing more can be done for the client; record it for us.
		slog.Error("could not delete an orphan object", "key", key, "error", err)
	}
}

func tooLargeMessage(max int64) string {
	return fmt.Sprintf("The file is larger than the %d MB limit.", max/(1024*1024))
}

// errTooLarge is what limitedReader returns once the limit is passed.
var errTooLarge = errors.New("body larger than the limit")

// limitedReader passes bytes through, counts them, and fails as soon as more
// than max have gone by.
//
// GO (io.Reader): anything with a method `Read(p []byte) (n int, err error)`
// is an io.Reader. It is the most used interface in Go: files, network
// bodies, hashes and our own types all plug into each other through it.
type limitedReader struct {
	source   io.Reader
	max      int64
	read     int64 // how many bytes have gone through
	exceeded bool  // true once more than max were read
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.source.Read(p)
	l.read += int64(n)
	if l.read > l.max {
		l.exceeded = true
		return n, errTooLarge
	}
	return n, err
}

// packageJSON is a package as the contract describes it.
//
// GO (struct tags): the text in backquotes tells the JSON encoder which name
// to use for each field. A nil pointer is written as null, which is what the
// contract asks for fields that have no value yet.
type packageJSON struct {
	ID             string        `json:"id"`
	FileName       string        `json:"file_name"`
	SizeBytes      int64         `json:"size_bytes"`
	SHA256         string        `json:"sha256"`
	Status         string        `json:"status"`
	FailureReason  *string       `json:"failure_reason"`
	StrandCount    *int          `json:"strand_count"`
	PurgedAt       *time.Time    `json:"purged_at"`
	LatestRecovery *recoveryJSON `json:"latest_recovery"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

type recoveryJSON struct {
	ID        string   `json:"id"`
	PackageID string   `json:"package_id"`
	Status    string   `json:"status"`
	ErrorRate *float64 `json:"error_rate"`
	ReadSeed  *int64   `json:"read_seed"`
	// The codec's three counts. A pointer, so it is null until a decode ran.
	Report        *store.DecodeReport `json:"report"`
	ExpiresAt     *time.Time          `json:"expires_at"`
	DownloadedAt  *time.Time          `json:"downloaded_at"`
	FailureReason *string             `json:"failure_reason"`
	CreatedAt     time.Time           `json:"created_at"`
	FinishedAt    *time.Time          `json:"finished_at"`
}

// toPackageJSON converts a database package into its API form. The owner and
// the object keys are deliberately left out.
func toPackageJSON(p store.Package) packageJSON {
	out := packageJSON{
		ID: p.ID, FileName: p.FileName, SizeBytes: p.SizeBytes, SHA256: p.SHA256,
		Status: p.Status, FailureReason: p.FailureReason, StrandCount: p.StrandCount,
		PurgedAt: p.PurgedAt, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if r := p.LatestRecovery; r != nil {
		recovery := toRecoveryJSON(*r)
		out.LatestRecovery = &recovery
	}
	return out
}

func toRecoveryJSON(r store.Recovery) recoveryJSON {
	return recoveryJSON{
		ID: r.ID, PackageID: r.PackageID, Status: r.Status, ErrorRate: r.ErrorRate,
		ReadSeed: r.ReadSeed, FailureReason: r.FailureReason,
		Report: r.Report, ExpiresAt: r.ExpiresAt, DownloadedAt: r.DownloadedAt,
		CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt,
	}
}

// requestRecovery handles POST /packages/{id}/recovery: the customer asks
// for the file back. Nothing is read here; see store.RequestRecovery for why.
func (h *handlers) requestRecovery(c *gin.Context) {
	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", "The package id must be a UUID.")
		return
	}

	recovery, err := h.deps.Store.RequestRecovery(c.Request.Context(), demoOwner, id)
	var statusErr *store.PackageStatusError
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "Package not found.")
	case errors.As(err, &statusErr):
		writeError(c, http.StatusConflict, "invalid_status",
			fmt.Sprintf("Recovery can be requested when the package is vaulted or restored; it is %s.", statusErr.Status))
	case err != nil:
		internalError(c, "request recovery", err)
	default:
		// 202 Accepted: the request is recorded, the work is not done. The
		// customer follows the package's status from here.
		c.JSON(http.StatusAccepted, toRecoveryJSON(recovery))
	}
}
