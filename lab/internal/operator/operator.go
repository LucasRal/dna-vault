// Package operator is the lab's one web page: the list of jobs waiting for a
// decision, with an Approve and a Reject button for each. It is for a person
// inside the lab. The platform never calls it, and has no address for it.
package operator

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed" // enables the //go:embed line below
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/station"
	"dna-vault/lab/internal/vault"
)

// Desk is what the page needs from the station.
type Desk interface {
	Waiting() []station.Waiting
	Approve(ctx context.Context, jobID string, read station.ReadOptions) error
	Reject(ctx context.Context, jobID, reason string) error
	PreviewJob(ctx context.Context, jobID string) (station.Preview, error)
	PreviewStored(packageID string) (station.Preview, error)
}

// VaultLister is what the page needs from the vault.
type VaultLister interface {
	List() ([]vault.Item, error)
}

// GO (embed): this comment is an instruction to the compiler. It copies
// page.html into the program at build time, so the one binary carries its
// page and no file has to be shipped next to it.
//
//go:embed page.html
var pageHTML string

// GO (html/template): the standard library's templates for HTML. The page is
// parsed once, at start-up; template.Must stops the program right away if the
// template has a mistake, instead of failing on the first visit.
//
// What makes html/template different from plain string building (and from
// its sibling text/template) is CONTEXTUAL ESCAPING. It understands the HTML
// around each {{value}} and escapes the value for that exact spot:
//
//	<p>{{.LastError}}</p>            "<script>" becomes "&lt;script&gt;"
//	<form action="/jobs/{{.ID}}/x">  escaped as part of a URL in an attribute
//
// So text that came from outside (here, an error message sent by the
// platform) is always shown as text and can never become markup or script in
// the operator's browser. This is on by default: you would have to go out of
// your way (the template.HTML type) to switch it off.
var page = template.Must(template.New("page").Parse(pageHTML))

// The data the template is filled with.
type pageData struct {
	Problem string
	Preview *station.Preview // the sequence the operator asked to look at
	Waiting []waitingRow
	Vault   []vaultRow
}

type waitingRow struct {
	ID, Kind, PackageID string
	StrandCount         int
	ClaimedAt           string
	Busy                bool
	LastError           string
	IsWrite             bool   // a write job: the approval is called Print
	Printed             int    // a write being carried out: strands so far
	IsRead              bool   // a read job: show the error rate and the seed
	IsDiscard           bool   // a discard job: show why, and what Approve does
	Reason              string // a discard job: the platform's reason
	Seed                uint32 // the suggested seed
	MaxPercent          float64
}

type vaultRow struct {
	PackageID string
	Size      int64
	StoredAt  string
}

const (
	timeFormat      = "2006-01-02 15:04 MST"
	maxReasonLength = 500
	// A decision gets this long to be carried out, even if the operator
	// closes the tab in the meantime.
	decisionTimeout = 3 * time.Minute
)

type handlers struct {
	desk  Desk
	vault VaultLister
}

// New builds the operator page's HTTP handler.
func New(desk Desk, v VaultLister, password string) http.Handler {
	h := &handlers{desk: desk, vault: v}

	// GO (net/http routing): the standard router understands a method and
	// {placeholders} in the pattern, so this small service needs no web
	// framework. "GET /{$}" matches the root path and nothing else.
	//
	// Decisions are POST only. A GET must never change anything: links,
	// images and browser prefetching all make GET requests by themselves.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.show)
	mux.HandleFunc("POST /jobs/{id}/approve", h.approve)
	mux.HandleFunc("POST /jobs/{id}/reject", h.reject)
	// Previews change nothing in the lab. The one of a job is still a POST:
	// for a write job it asks the platform for the design, and that must
	// come from a click, never from a link being followed or prefetched.
	// The one of a stored sequence only reads the vault: a plain GET.
	mux.HandleFunc("POST /jobs/{id}/preview", h.previewJob)
	mux.HandleFunc("GET /vault/{id}", h.previewStored)

	// Basic auth has one weak spot. The browser attaches the password to
	// every request to this page, including one triggered by a form on
	// another website. CrossOriginProtection refuses any POST that the
	// browser labels as coming from another site.
	protected := http.NewCrossOriginProtection().Handler(requirePassword(password, mux))

	// The health check sits outside the password: it reveals nothing.
	outer := http.NewServeMux()
	outer.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	outer.Handle("/", protected)
	return outer
}

// requirePassword wraps a handler with HTTP basic auth. The user name is
// always "operator".
//
// GO (middleware in net/http): a function that takes a handler and returns a
// handler. The returned one decides whether to call the next.
func requirePassword(password string, next http.Handler) http.Handler {
	// Compare fixed-size hashes in constant time, so that neither the length
	// nor the first wrong character of a guess shows in the response time.
	want := sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, given, ok := r.BasicAuth()
		got := sha256.Sum256([]byte(given))
		if !ok || user != "operator" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			// This header makes the browser show its password box.
			w.Header().Set("WWW-Authenticate", `Basic realm="Lab operator", charset="UTF-8"`)
			http.Error(w, "The operator password is required.", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// show handles GET /: the page.
func (h *handlers) show(w http.ResponseWriter, _ *http.Request) {
	h.render(w, http.StatusOK, "")
}

// previewJob handles the Preview button of a waiting job.
func (h *handlers) previewJob(w http.ResponseWriter, r *http.Request) {
	preview, err := h.desk.PreviewJob(r.Context(), r.PathValue("id"))
	h.showPreview(w, preview, err)
}

// previewStored handles the preview link of a sequence in the vault.
func (h *handlers) previewStored(w http.ResponseWriter, r *http.Request) {
	preview, err := h.desk.PreviewStored(r.PathValue("id"))
	h.showPreview(w, preview, err)
}

// showPreview renders the page with a preview on it, or says why not.
func (h *handlers) showPreview(w http.ResponseWriter, preview station.Preview, err error) {
	switch {
	case err == nil:
		h.renderWith(w, http.StatusOK, "", &preview)
	case errors.Is(err, station.ErrNotWaiting):
		h.render(w, http.StatusNotFound, "That job is no longer waiting. It may already have been decided.")
	case errors.Is(err, os.ErrNotExist):
		h.render(w, http.StatusNotFound, "That sequence is not in the vault.")
	default:
		slog.Error("preview failed", "error", err)
		h.render(w, http.StatusBadGateway, "The preview could not be shown: "+err.Error())
	}
}

// approve handles the Approve button (called Print on a write job).
func (h *handlers) approve(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := decisionContext(r)
	defer cancel()

	// r.PathValue reads the {id} placeholder of the route.
	jobID := r.PathValue("id")

	// A read job comes with two choices from the form. They are checked
	// here, on the server: the min and max written in the HTML are a
	// convenience for the operator, not a protection (curl ignores them).
	var read station.ReadOptions
	for _, wait := range h.desk.Waiting() {
		if wait.Job.ID != jobID || wait.Job.Kind != "read" {
			continue
		}
		var problem string
		read, problem = readOptions(r, wait.Seed)
		if problem != "" {
			h.render(w, http.StatusBadRequest, problem)
			return
		}
	}

	err := h.desk.Approve(ctx, jobID, read)
	h.afterDecision(w, r, "approve", err)
}

// readOptions reads the error rate (in percent) and the seed from the form.
// Left empty, they mean 1% and the seed that was suggested on the page. It
// returns a message for the operator when a value is not acceptable.
func readOptions(r *http.Request, suggestedSeed uint32) (station.ReadOptions, string) {
	maxPercent := station.MaxErrorRate * 100

	percent := 1.0
	if text := strings.TrimSpace(r.FormValue("error_rate")); text != "" {
		value, err := strconv.ParseFloat(text, 64)
		// Written this way round, the test also refuses NaN.
		if err != nil || !(value >= 0 && value <= maxPercent) {
			return station.ReadOptions{}, fmt.Sprintf("The error rate must be a number from 0 to %v (percent).", maxPercent)
		}
		percent = value
	}

	seed := suggestedSeed
	if text := strings.TrimSpace(r.FormValue("seed")); text != "" {
		// ParseUint with 32 refuses anything that does not fit in 32 bits,
		// a minus sign included.
		value, err := strconv.ParseUint(text, 10, 32)
		if err != nil {
			return station.ReadOptions{}, "The seed must be a whole number from 0 to 4294967295."
		}
		seed = uint32(value)
	}

	// The form speaks percent; the codec and the platform speak shares of 1.
	return station.ReadOptions{ErrorRate: percent / 100, Seed: seed}, ""
}

// reject handles the Reject button.
func (h *handlers) reject(w http.ResponseWriter, r *http.Request) {
	// FormValue reads a field of the submitted form.
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" || utf8.RuneCountInString(reason) > maxReasonLength {
		h.render(w, http.StatusBadRequest, "To reject a job, give a reason of 1 to 500 characters.")
		return
	}
	ctx, cancel := decisionContext(r)
	defer cancel()

	err := h.desk.Reject(ctx, r.PathValue("id"), reason)
	h.afterDecision(w, r, "reject", err)
}

// decisionContext keeps a decision going if the operator closes the tab
// half-way: a write that has started should finish. It still has a time limit.
func decisionContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), decisionTimeout)
}

// afterDecision answers the browser once a decision was carried out, or not.
func (h *handlers) afterDecision(w http.ResponseWriter, r *http.Request, decision string, err error) {
	switch {
	case err == nil:
		slog.Info("operator decision", "decision", decision, "job", r.PathValue("id"))
		// 303 See Other: "done, now GET the page". Reloading the page after
		// that repeats the GET, not the decision.
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case errors.Is(err, station.ErrNotWaiting):
		h.render(w, http.StatusNotFound, "That job is no longer waiting. It may already have been decided.")
	case errors.Is(err, station.ErrBusy):
		h.render(w, http.StatusConflict, "That job is already being processed.")
	default:
		slog.Error("operator decision failed", "decision", decision, "job", r.PathValue("id"), "error", err)
		// Not a redirect: the operator must see that it did not work. The
		// job stays on the list and can be decided again.
		h.render(w, http.StatusBadGateway, "The decision could not be carried out: "+err.Error())
	}
}

// render writes the page with the given status and an optional problem line.
func (h *handlers) render(w http.ResponseWriter, status int, problem string) {
	h.renderWith(w, status, problem, nil)
}

// renderWith is render, with a preview to show above the lists.
func (h *handlers) renderWith(w http.ResponseWriter, status int, problem string, preview *station.Preview) {
	data := pageData{Problem: problem, Preview: preview}
	for _, wait := range h.desk.Waiting() {
		data.Waiting = append(data.Waiting, waitingRow{
			ID: wait.Job.ID, Kind: wait.Job.Kind, PackageID: wait.Job.PackageID,
			StrandCount: wait.Job.StrandCount,
			ClaimedAt:   wait.Job.ClaimedAt.UTC().Format(timeFormat),
			Busy:        wait.Busy, LastError: wait.LastError,
			IsWrite: wait.Job.Kind == "write", Printed: wait.Printed,
			IsRead: wait.Job.Kind == "read", Seed: wait.Seed,
			IsDiscard: wait.Job.Kind == "discard", Reason: reasonOf(wait.Job),
			MaxPercent: station.MaxErrorRate * 100,
		})
	}
	items, err := h.vault.List()
	if err != nil {
		slog.Error("could not list the vault", "error", err)
		data.Problem = strings.TrimSpace(data.Problem + " The vault could not be listed.")
	}
	for _, item := range items {
		data.Vault = append(data.Vault, vaultRow{
			PackageID: item.PackageID, Size: item.Size,
			StoredAt: item.StoredAt.UTC().Format(timeFormat),
		})
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The page shows live state: the browser must not show an old copy.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := page.Execute(w, data); err != nil {
		slog.Error("could not render the page", "error", err)
	}
}

// reasonOf returns a job's reason, or "" when the platform sent none.
func reasonOf(job platform.Job) string {
	if job.Reason == nil {
		return ""
	}
	return *job.Reason
}
