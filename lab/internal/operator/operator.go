// Package operator is the lab's one web page: the requests waiting for a
// decision, each with its action and a way to reject it, then what was
// decided lately and what the vault holds. It is for a person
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
	"math"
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
	Decisions() []station.Decision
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
	Problem      string
	Done         string        // a decision carried out a moment ago, said at the top
	Waiting      []waitingRow  // oldest first
	Decisions    []decisionRow // newest first
	Vault        []vaultRow
	VaultPreview *previewView // the stored sequence the operator asked to see
}

type waitingRow struct {
	ID, PackageID, ShortID string
	Strands                string // "4,454"
	StrandCount            int
	Claimed                clock
	IsNew                  bool // arrived a few seconds ago
	Busy                   bool
	LastError              string
	IsWrite                bool   // a write job: the action is Print DNA
	Printed                int    // a write being carried out: strands so far
	PrintedText            string // the same, with separators
	IsRead                 bool   // a read job: show the error rate and the seed
	IsDiscard              bool   // a discard job: show why, and that it cannot be undone
	Reason                 string // a discard job: the platform's reason
	Seed                   uint32 // the suggested seed
	MaxPercent             float64
	RejectProblem          string       // why the rejection just sent was refused
	Preview                *previewView // the preview asked for from this card
}

type vaultRow struct {
	PackageID, ShortID string
	Strands            string
	Stored             clock
}

type decisionRow struct {
	At                 clock
	Text               string
	Reason             string // a rejection: the operator's words
	PackageID, ShortID string
}

// clock is one moment, written twice: Machine for the datetime attribute of
// a <time> element, Text for a reader. The page's script rewrites Text in
// the browser's own time zone; without the script it stays in UTC.
type clock struct{ Machine, Text string }

func clockOf(t time.Time) clock {
	return clock{Machine: t.UTC().Format(time.RFC3339), Text: t.UTC().Format("15:04 MST")}
}

// previewView is a station.Preview made ready for the page.
type previewView struct {
	FromVault bool
	Shown     int
	Total     string
	Strands   []strandView
}

type strandView struct{ Title, Letters string }

func viewOf(p station.Preview) *previewView {
	view := &previewView{FromVault: p.FromVault, Shown: len(p.Strands), Total: commas(p.Total)}
	for _, strand := range p.Strands {
		view.Strands = append(view.Strands, strandView{Title: strandTitle(strand.Title), Letters: strand.Letters})
	}
	return view
}

// strandTitle turns the codec's "strand_000001" into "Strand 1". Any other
// title is shown as it is.
func strandTitle(title string) string {
	digits, found := strings.CutPrefix(title, "strand_")
	if !found {
		return title
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return title
	}
	return "Strand " + commas(n)
}

// commas writes a count with a comma between thousands: 9707 gives "9,707".
func commas(n int) string {
	digits := strconv.Itoa(n)
	if n < 0 {
		return digits
	}
	// GO: a string is cut from the right, three digits at a time.
	var groups []string
	for len(digits) > 3 {
		groups = append([]string{digits[len(digits)-3:]}, groups...)
		digits = digits[:len(digits)-3]
	}
	return strings.Join(append([]string{digits}, groups...), ",")
}

// shortID is the part of an id that the eye can hold. The whole id stays on
// the page, in a title attribute.
func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8] + "…"
}

// sentence says what a decision did, in the words of the page.
func sentence(d station.Decision) string {
	if d.Outcome == "rejected" {
		switch d.Kind {
		case "read":
			return "Rejected: read this DNA."
		case "discard":
			return "Rejected: delete this DNA. It stays in the vault."
		default:
			return "Rejected: write this DNA sequence."
		}
	}
	switch d.Kind {
	case "read":
		// One decimal at most. Rounded first: 0.07 * 100 is not exactly 7.
		percent := math.Round(d.ErrorRate*1000) / 10
		return "Read sent to the platform, with " + strconv.FormatFloat(percent, 'f', -1, 64) + "% errors."
	case "discard":
		return "Deleted. The DNA is no longer in the vault."
	default:
		return "Printed. " + commas(d.StrandCount) + " strands are now stored as DNA."
	}
}

const (
	maxReasonLength = 500
	// A decision gets this long to be carried out, even if the operator
	// closes the tab in the meantime.
	decisionTimeout = 3 * time.Minute
	// A decision is said at the top of the page for this long, and a new
	// request is marked "New" for this long.
	freshFor = 15 * time.Second
	newFor   = 10 * time.Second
)

type handlers struct {
	desk  Desk
	vault VaultLister
	now   func() time.Time
}

// show is what one rendering of the page adds to the lists.
type show struct {
	problem       string
	rejectJob     string // the job whose rejection was refused...
	rejectProblem string // ...and why
	previewJob    string // the job whose preview was asked for...
	preview       *station.Preview
}

// New builds the operator page's HTTP handler.
func New(desk Desk, v VaultLister, password string) http.Handler {
	return newHandler(desk, v, password, time.Now)
}

// newHandler is New with the clock given, so that a test can decide what
// "a moment ago" means.
func newHandler(desk Desk, v VaultLister, password string, now func() time.Time) http.Handler {
	h := &handlers{desk: desk, vault: v, now: now}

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
	h.renderWith(w, http.StatusOK, show{})
}

// previewJob handles the Preview button of a waiting job.
func (h *handlers) previewJob(w http.ResponseWriter, r *http.Request) {
	preview, err := h.desk.PreviewJob(r.Context(), r.PathValue("id"))
	h.showPreview(w, r.PathValue("id"), preview, err)
}

// previewStored handles the preview link of a sequence in the vault.
func (h *handlers) previewStored(w http.ResponseWriter, r *http.Request) {
	preview, err := h.desk.PreviewStored(r.PathValue("id"))
	h.showPreview(w, "", preview, err)
}

// showPreview renders the page with a preview on it, or says why not. The
// preview of a job opens in that job's card; the one of a stored sequence
// (jobID is "") opens next to the vault list.
func (h *handlers) showPreview(w http.ResponseWriter, jobID string, preview station.Preview, err error) {
	switch {
	case err == nil:
		h.renderWith(w, http.StatusOK, show{previewJob: jobID, preview: &preview})
	case errors.Is(err, station.ErrNotWaiting):
		h.render(w, http.StatusNotFound, "That request is no longer waiting. It may already have been decided.")
	case errors.Is(err, os.ErrNotExist):
		h.render(w, http.StatusNotFound, "That DNA sequence is not in the vault.")
	default:
		slog.Error("preview failed", "error", err)
		h.render(w, http.StatusBadGateway, "The preview could not be shown: "+err.Error())
	}
}

// approve handles the action button of a job: Print DNA, Read DNA or Delete
// permanently. The route keeps its name: all three are the operator's yes.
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
		// Said in the card of that job, next to the field, with the block
		// left open: the operator is looking there, not at the top.
		h.renderWith(w, http.StatusBadRequest, show{
			rejectJob:     r.PathValue("id"),
			rejectProblem: "Nothing was rejected. Give a reason (1 to 500 characters).",
		})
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
		h.render(w, http.StatusNotFound, "That request is no longer waiting. It may already have been decided.")
	case errors.Is(err, station.ErrBusy):
		// A second click while the first is being carried out. Nothing went
		// wrong: answer like the first click, and the page shows the work
		// in progress.
		http.Redirect(w, r, "/", http.StatusSeeOther)
	default:
		slog.Error("operator decision failed", "decision", decision, "job", r.PathValue("id"), "error", err)
		// Not a redirect: the operator must see that it did not work. The
		// job stays on the list and can be decided again.
		h.render(w, http.StatusBadGateway, "The decision could not be carried out: "+err.Error())
	}
}

// render writes the page with the given status and an optional problem line.
func (h *handlers) render(w http.ResponseWriter, status int, problem string) {
	h.renderWith(w, status, show{problem: problem})
}

// renderWith writes the page: the lists as they are now, plus what this one
// request adds (a problem, a preview).
func (h *handlers) renderWith(w http.ResponseWriter, status int, add show) {
	now := h.now()
	data := pageData{Problem: add.problem}

	for _, wait := range h.desk.Waiting() {
		row := waitingRow{
			ID: wait.Job.ID, PackageID: wait.Job.PackageID, ShortID: shortID(wait.Job.PackageID),
			StrandCount: wait.Job.StrandCount, Strands: commas(wait.Job.StrandCount),
			Claimed: clockOf(wait.Job.ClaimedAt),
			IsNew:   now.Sub(wait.Job.ClaimedAt) < newFor,
			Busy:    wait.Busy, LastError: wait.LastError,
			IsWrite: wait.Job.Kind == "write", Printed: wait.Printed, PrintedText: commas(wait.Printed),
			IsRead: wait.Job.Kind == "read", Seed: wait.Seed,
			IsDiscard: wait.Job.Kind == "discard", Reason: reasonOf(wait.Job),
			MaxPercent: station.MaxErrorRate * 100,
		}
		if wait.Job.ID == add.rejectJob {
			row.RejectProblem = add.rejectProblem
		}
		if add.preview != nil && wait.Job.ID == add.previewJob {
			row.Preview = viewOf(*add.preview)
		}
		data.Waiting = append(data.Waiting, row)
	}

	for i, d := range h.desk.Decisions() {
		// The newest one, while it is fresh, is also said at the top: that
		// is the answer to "did my click work?".
		if i == 0 && now.Sub(d.At) < freshFor {
			data.Done = sentence(d)
		}
		data.Decisions = append(data.Decisions, decisionRow{
			At: clockOf(d.At), Text: sentence(d), Reason: d.Reason,
			PackageID: d.PackageID, ShortID: shortID(d.PackageID),
		})
	}

	items, err := h.vault.List()
	if err != nil {
		slog.Error("could not list the vault", "error", err)
		data.Problem = strings.TrimSpace(data.Problem + " The vault could not be listed.")
	}
	for _, item := range items {
		data.Vault = append(data.Vault, vaultRow{
			PackageID: item.PackageID, ShortID: shortID(item.PackageID),
			Strands: commas(item.Strands), Stored: clockOf(item.StoredAt),
		})
	}
	if add.preview != nil && add.previewJob == "" {
		data.VaultPreview = viewOf(*add.preview)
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
