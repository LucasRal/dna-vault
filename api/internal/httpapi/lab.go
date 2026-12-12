package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"dna-vault/api/internal/store"
)

// PULL, NOT PUSH (rule 2)
//
// There are two ways to get work to the lab. The platform could call it
// ("push": the platform opens a connection to the lab), or the lab could ask ("pull": the lab calls
// POST /lab/jobs/claim on a timer). This project only pulls, and the reason
// is what each choice requires of the lab:
//
//   - Push needs the lab to LISTEN: an open port, reachable from the platform,
//     and code behind it that parses whatever arrives. If the platform is ever
//     taken over, the attacker inherits a ready-made line into the place where
//     the DNA is kept.
//   - Pull needs the lab to make outgoing calls only. It can sit behind a
//     firewall that accepts no incoming connection at all. A compromised
//     platform can hand out bad jobs, but it cannot reach in, and a person
//     still has to approve each job on the lab's own page.
//
// So every handler in this file answers a question the lab asked, and the
// platform keeps no address for the lab at all.

// labJobJSON is the LabJob schema of the contract.
type labJobJSON struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	PackageID   string `json:"package_id"`
	StrandCount int    `json:"strand_count"`
	// Why, for a discard job. A pointer without omitempty: sent as null for
	// the other kinds, so the field is always there.
	Reason    *string   `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
	ClaimedAt time.Time `json:"claimed_at"`
}

// labClaim handles POST /lab/jobs/claim: the next job, or 204.
func (h *handlers) labClaim(c *gin.Context) {
	job, err := h.deps.Store.ClaimLabJob(c.Request.Context())
	if errors.Is(err, store.ErrNoJob) {
		c.Status(http.StatusNoContent) // the usual answer: nothing to do
		return
	}
	if err != nil {
		internalError(c, "claim lab job", err)
		return
	}
	c.JSON(http.StatusOK, labJobJSON{
		ID: job.ID, Kind: job.Kind, PackageID: job.PackageID, StrandCount: job.StrandCount,
		Reason: job.Reason, CreatedAt: job.CreatedAt, ClaimedAt: job.ClaimedAt,
	})
}

// labDesign handles GET /lab/jobs/{id}/design: the whole design, as FASTA.
func (h *handlers) labDesign(c *gin.Context) {
	ctx := c.Request.Context()
	jobID, ok := jobIDParam(c)
	if !ok {
		return
	}

	key, err := h.deps.Store.LabJobDesignKey(ctx, jobID)
	if err != nil {
		labJobError(c, "read lab job", err)
		return
	}
	body, err := h.deps.Objects.Get(ctx, key)
	if err != nil {
		internalError(c, "read design", err)
		return
	}
	defer body.Close()

	// The design is streamed from the object store to the lab in small
	// pieces: a large design is never held whole in the API's memory.
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, body); err != nil {
		// The status line is already sent, so there is no way to answer with
		// an error any more. The lab sees a cut connection and stores nothing.
		_ = c.Error(err)
	}
}

// maxReadBytes is the largest read-back accepted. A sequence is text: about 6
// bytes of FASTA per byte of the original file (error-correction data, four
// letters per byte, strand titles). Eight times the upload limit, plus room
// for the smallest files, covers every legitimate read and nothing more.
func (h *handlers) maxReadBytes() int64 {
	return h.deps.MaxUploadBytes*8 + 64*1024
}

// labReads handles PUT /lab/jobs/{id}/reads: what the lab read back from the
// vault, as FASTA text. It is stored for the verify job to check.
func (h *handlers) labReads(c *gin.Context) {
	ctx := c.Request.Context()
	jobID, ok := jobIDParam(c)
	if !ok {
		return
	}
	max := h.maxReadBytes()
	if c.Request.ContentLength > max {
		writeError(c, http.StatusRequestEntityTooLarge, "too_large", tooLargeMessage(max))
		return
	}
	if c.Request.ContentLength == 0 {
		writeError(c, http.StatusBadRequest, "bad_request", "The body must be the sequence as FASTA text.")
		return
	}

	// Ask before accepting the bytes: a caller with no claimed job should not
	// get to fill the object store.
	kind, err := h.deps.Store.LabJobKind(ctx, jobID)
	if err != nil {
		labJobError(c, "check lab job", err)
		return
	}

	// A discard job deletes; it has nothing to send. Refused here, before
	// any byte of the body is stored.
	if kind == "discard" {
		labJobError(c, "check lab job", store.ErrNoReadsWanted)
		return
	}

	// The read made for a recovery says how it was made: the share of letters
	// damaged and the seed of the generator. A write job's read-back is the
	// sequence as stored and carries neither.
	var read *store.ReadInfo
	if kind == "read" {
		rate, rateErr := strconv.ParseFloat(c.Query("error_rate"), 64)
		seed, seedErr := strconv.ParseUint(c.Query("seed"), 10, 32)
		// `!(rate >= 0 && rate <= 1)` is also true for NaN, which every
		// comparison answers false to.
		if rateErr != nil || seedErr != nil || !(rate >= 0 && rate <= 1) {
			writeError(c, http.StatusBadRequest, "bad_request",
				"The read of a recovery needs error_rate (0 to 1) and seed (0 to 4294967295) as query parameters.")
			return
		}
		read = &store.ReadInfo{ErrorRate: rate, Seed: uint32(seed)}
	}

	// One key per job: sending again overwrites the previous read.
	key := "reads/" + jobID + ".fasta"
	limited := &limitedReader{source: c.Request.Body, max: max}
	if err := h.deps.Objects.Put(ctx, key, limited); err != nil {
		h.removeObject(ctx, key)
		if limited.exceeded {
			writeError(c, http.StatusRequestEntityTooLarge, "too_large", tooLargeMessage(max))
			return
		}
		internalError(c, "store reads", err)
		return
	}
	if limited.read == 0 {
		h.removeObject(ctx, key)
		writeError(c, http.StatusBadRequest, "bad_request", "The body must be the sequence as FASTA text.")
		return
	}

	if err := h.deps.Store.SetLabJobReads(ctx, jobID, key, read); err != nil {
		h.removeObject(ctx, key)
		labJobError(c, "record reads", err)
		return
	}
	c.Status(http.StatusNoContent)
}

// labComplete handles POST /lab/jobs/{id}/complete.
func (h *handlers) labComplete(c *gin.Context) {
	jobID, ok := jobIDParam(c)
	if !ok {
		return
	}
	// The optional body carries an error rate, which only a read job has.
	if err := h.deps.Store.CompleteLabJob(c.Request.Context(), jobID); err != nil {
		labJobError(c, "complete lab job", err)
		return
	}
	c.Status(http.StatusNoContent)
}

// maxReasonLength is the limit of the contract, in characters.
const maxReasonLength = 500

// labFail handles POST /lab/jobs/{id}/fail.
func (h *handlers) labFail(c *gin.Context) {
	jobID, ok := jobIDParam(c)
	if !ok {
		return
	}

	// GO (JSON in): Decode fills a struct from JSON. The `json:"reason"` tag
	// names the field on the wire. The body is capped first, so a huge one
	// cannot be used to fill the memory.
	var body struct {
		Reason string `json:"reason"`
	}
	limited := http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := json.NewDecoder(limited).Decode(&body); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", `The body must be JSON such as {"reason": "..."}.`)
		return
	}
	reason := strings.TrimSpace(body.Reason)
	// RuneCountInString counts characters; len would count bytes, and an
	// accented letter is two bytes.
	if reason == "" || utf8.RuneCountInString(reason) > maxReasonLength {
		writeError(c, http.StatusBadRequest, "bad_request",
			fmt.Sprintf("A reason of 1 to %d characters is required.", maxReasonLength))
		return
	}

	if err := h.deps.Store.FailLabJob(c.Request.Context(), jobID, reason); err != nil {
		labJobError(c, "fail lab job", err)
		return
	}
	c.Status(http.StatusNoContent)
}

// jobIDParam reads the job id from the path. An id that is not a UUID cannot
// be a job: it gets the same 404 as an unknown one.
func jobIDParam(c *gin.Context) (string, bool) {
	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusNotFound, "not_found", "Job not found.")
		return "", false
	}
	return id, true
}

// labJobError turns a store error into the answer of the contract.
func labJobError(c *gin.Context, what string, err error) {
	var statusErr *store.JobStatusError
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "Job not found.")
	case errors.Is(err, store.ErrNotAWriteJob):
		writeError(c, http.StatusConflict, "invalid_status", "Only a write job has a design to fetch.")
	case errors.Is(err, store.ErrNoReadsWanted):
		writeError(c, http.StatusConflict, "invalid_status", "A discard job takes no reads: report it done, or failed.")
	case errors.Is(err, store.ErrReadsMissing):
		writeError(c, http.StatusConflict, "invalid_status",
			"Send what was read back from the vault (PUT .../reads) before reporting the job done.")
	case errors.As(err, &statusErr):
		writeError(c, http.StatusConflict, "invalid_status",
			fmt.Sprintf("This needs a job claimed by the lab; the job is %s.", statusErr.Status))
	default:
		internalError(c, what, err)
	}
}
