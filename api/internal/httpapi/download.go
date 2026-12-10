package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"dna-vault/api/internal/objectstore"
	"dna-vault/api/internal/store"
)

// download handles GET /packages/{id}/download: the restored encrypted file,
// once, then the platform's copy is deleted.
//
// # RULE 5, THE LAST STEP ON THE SERVER
//
// The worker already checked these bytes before storing them. This handler
// does not take that on trust:
//
//   - it hands out a file only for a package in the status `restored`, which
//     only a successful decode can produce;
//   - it reads the whole file, hashes it, and compares with the SHA-256
//     recorded at upload BEFORE writing the first byte to the customer. A
//     copy that changed in the object store is refused, not streamed;
//   - it sends that SHA-256 in a header, so the browser can check again.
//
// Reading the file into memory first is what makes "check, then send"
// possible. It is affordable because uploads are capped at a few megabytes.
func (h *handlers) download(c *gin.Context) {
	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", "The package id must be a UUID.")
		return
	}
	ctx := c.Request.Context()

	file, err := h.deps.Store.RestoredFile(ctx, demoOwner, id)
	var statusErr *store.PackageStatusError
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "Package not found.")
		return
	case errors.As(err, &statusErr):
		writeError(c, http.StatusConflict, "invalid_status",
			fmt.Sprintf("The file can be downloaded when the package is restored; it is %s.", statusErr.Status))
		return
	case errors.Is(err, store.ErrRestoreGone):
		restoreGone(c)
		return
	case err != nil:
		internalError(c, "find restored file", err)
		return
	}

	body, err := h.deps.Objects.Get(ctx, file.Key)
	if errors.Is(err, objectstore.ErrNotFound) {
		// Already delivered and deleted, a moment ago, by another request.
		restoreGone(c)
		return
	}
	if err != nil {
		internalError(c, "open restored file", err)
		return
	}
	// One byte more than expected is enough to notice a file that is too long.
	data, err := io.ReadAll(io.LimitReader(body, file.SizeBytes+1))
	body.Close()
	if err != nil {
		internalError(c, "read restored file", err)
		return
	}

	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != file.SHA256 {
		// Not one byte of it is sent. The copy stays for whoever looks into
		// this, and is deleted when its time is over.
		internalError(c, "check restored file",
			fmt.Errorf("restored file %s has sha256 %s, want %s", file.Key, got, file.SHA256))
		return
	}

	header := c.Writer.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.Itoa(len(data)))
	header.Set("X-Content-SHA256", file.SHA256)
	// mime.FormatMediaType quotes and escapes the file name properly.
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName}))
	// Encrypted, but still the customer's file: no cache on the way keeps it.
	header.Set("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	if _, err := c.Writer.Write(data); err != nil {
		// The customer did not get it all. Keep the copy: they can try again.
		slog.Warn("download interrupted", "package", id, "error", err)
		return
	}

	// Delivered: the platform's copy has no reason to exist any more.
	//
	// The request's context ends when the customer's connection closes,
	// which can be right now. The clean-up must not be cancelled with it, so
	// it gets a context of its own.
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// A failure below is logged, not returned: the response is already sent.
	// The copy then waits for the worker, which deletes it when it expires.
	if err := h.deps.Objects.Delete(cleanCtx, file.Key); err != nil {
		slog.Error("could not delete a downloaded file", "key", file.Key, "error", err)
		return
	}
	if err := h.deps.Store.FinishDownload(cleanCtx, file.RecoveryID); err != nil {
		slog.Error("could not record a download", "recovery", file.RecoveryID, "error", err)
	}
}

func restoreGone(c *gin.Context) {
	writeError(c, http.StatusGone, "restore_gone",
		"The restored file is no longer available. Ask for the file again.")
}
