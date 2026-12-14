package operator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/station"
	"dna-vault/lab/internal/vault"
)

const (
	password  = "operator-secret"
	jobID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	packageID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// fakeDesk stands in for the station: a waiting list, and a record of the
// decisions the page passed on.
type fakeDesk struct {
	waiting     []station.Waiting
	approved    []string
	readOptions station.ReadOptions // what the last Approve was given
	rejected    map[string]string
	approveErr  error

	decisions       []station.Decision
	preview         station.Preview // what a preview answers
	previewErr      error
	previewedJobs   []string
	previewedStored []string
}

func (f *fakeDesk) Decisions() []station.Decision { return f.decisions }

func (f *fakeDesk) PreviewJob(_ context.Context, id string) (station.Preview, error) {
	if f.previewErr != nil {
		return station.Preview{}, f.previewErr
	}
	f.previewedJobs = append(f.previewedJobs, id)
	return f.preview, nil
}

func (f *fakeDesk) PreviewStored(id string) (station.Preview, error) {
	if f.previewErr != nil {
		return station.Preview{}, f.previewErr
	}
	f.previewedStored = append(f.previewedStored, id)
	return f.preview, nil
}

func (f *fakeDesk) Waiting() []station.Waiting { return f.waiting }

func (f *fakeDesk) Approve(_ context.Context, id string, read station.ReadOptions) error {
	if f.approveErr != nil {
		return f.approveErr
	}
	f.approved = append(f.approved, id)
	f.readOptions = read
	return nil
}

func (f *fakeDesk) Reject(_ context.Context, id, reason string) error {
	f.rejected[id] = reason
	return nil
}

// testNow is "now" for the page under test: a few seconds after the job of
// newPage was claimed.
var testNow = time.Date(2026, 12, 14, 9, 0, 30, 0, time.UTC)

// newAt builds the page with its clock set to testNow.
func newAt(desk Desk, v VaultLister) http.Handler {
	return newHandler(desk, v, password, func() time.Time { return testNow })
}

type fakeVault struct{ items []vault.Item }

func (f fakeVault) List() ([]vault.Item, error) { return f.items, nil }

func newPage() (http.Handler, *fakeDesk) {
	desk := &fakeDesk{
		rejected: map[string]string{},
		waiting: []station.Waiting{{Job: platform.Job{
			ID: jobID, Kind: "write", PackageID: packageID, StrandCount: 4454,
			ClaimedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		}}},
	}
	return newAt(desk, fakeVault{}), desk
}

// request sends one request; pass "" as the password to send no credentials.
func request(h http.Handler, method, path, pass string, form url.Values) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if pass != "" {
		req.SetBasicAuth("operator", pass)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestThePageNeedsTheOperatorPassword(t *testing.T) {
	h, desk := newPage()

	for name, pass := range map[string]string{"no password": "", "a wrong password": "guess"} {
		for _, r := range []struct{ method, path string }{
			{http.MethodGet, "/"},
			{http.MethodPost, "/jobs/" + jobID + "/approve"},
			{http.MethodPost, "/jobs/" + jobID + "/reject"},
		} {
			rec := request(h, r.method, r.path, pass, nil)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s, %s %s: status %d, want 401", name, r.method, r.path, rec.Code)
			}
			// This header is what makes a browser show its password box.
			if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Basic") {
				t.Errorf("%s: no WWW-Authenticate header", name)
			}
			if strings.Contains(rec.Body.String(), packageID) {
				t.Errorf("%s: the refused page shows a job", name)
			}
		}
	}
	if len(desk.approved) != 0 {
		t.Errorf("a job was approved without the password")
	}
}

func TestThePageListsWaitingJobsWithBothDecisions(t *testing.T) {
	h, _ := newPage()

	rec := request(h, http.MethodGet, "/", password, nil)

	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("status %d, type %q; want 200 text/html", rec.Code, rec.Header().Get("Content-Type"))
	}
	page := rec.Body.String()
	for _, want := range []string{
		packageID, "4,454",
		`action="/jobs/` + jobID + `/approve"`,
		`action="/jobs/` + jobID + `/reject"`,
		`name="reason"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
}

func TestApprovePassesTheDecisionOnAndReturnsToThePage(t *testing.T) {
	h, desk := newPage()

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/approve", password, url.Values{})

	// 303 See Other: "done; now GET this page". A reload then repeats the
	// GET, not the approval.
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("status %d to %q, want 303 to /", rec.Code, rec.Header().Get("Location"))
	}
	if len(desk.approved) != 1 || desk.approved[0] != jobID {
		t.Errorf("approved = %v, want the job", desk.approved)
	}
}

func TestRejectPassesTheOperatorsReasonOn(t *testing.T) {
	h, desk := newPage()

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/reject", password, url.Values{"reason": {" The order looks wrong. "}})

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d, want 303: %s", rec.Code, rec.Body)
	}
	if got := desk.rejected[jobID]; got != "The order looks wrong." {
		t.Errorf("reason = %q, want the operator's words, trimmed", got)
	}
}

func TestRejectWithoutAReasonIsRefused(t *testing.T) {
	h, desk := newPage()

	for name, form := range map[string]url.Values{
		"no reason":     {},
		"blank":         {"reason": {"   "}},
		"over 500 long": {"reason": {strings.Repeat("x", 501)}},
	} {
		rec := request(h, http.MethodPost, "/jobs/"+jobID+"/reject", password, form)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	if len(desk.rejected) != 0 {
		t.Errorf("a job was rejected without a valid reason")
	}
}

func TestADecisionIsNeverTakenByAGetOrFromAnotherSite(t *testing.T) {
	h, desk := newPage()

	// A link or an image tag can only make a GET: it must not approve.
	if rec := request(h, http.MethodGet, "/jobs/"+jobID+"/approve", password, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET on approve: status %d, want 405", rec.Code)
	}

	// A form on another website, submitted by the operator's own browser
	// (which would attach the password by itself). The browser labels such a
	// request; the page refuses it.
	req := httptest.NewRequest(http.MethodPost, "/jobs/"+jobID+"/approve", nil)
	req.SetBasicAuth("operator", password)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a cross-site POST: status %d, want 403", rec.Code)
	}

	if len(desk.approved) != 0 {
		t.Errorf("approved = %v, want nothing", desk.approved)
	}
}

func TestTextFromOutsideIsEscaped(t *testing.T) {
	h, desk := newPage()
	// An error message comes from the platform, over the network. If the page
	// pasted it in as it is, this one would run a script in the operator's
	// browser.
	desk.waiting[0].LastError = `<script>alert("owned")</script>`

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if strings.Contains(page, "<script>alert") {
		t.Errorf("the page contains the script tag as HTML")
	}
	if !strings.Contains(page, "&lt;script&gt;alert(&#34;owned&#34;)&lt;/script&gt;") {
		t.Errorf("the message is not shown as escaped text")
	}
}

func TestAnApprovalThatFailsSaysSo(t *testing.T) {
	h, desk := newPage()
	desk.approveErr = errors.New("the platform did not answer")

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/approve", password, url.Values{})

	// Not a redirect: the operator (and a script) must see it did not work.
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "the platform did not answer") {
		t.Errorf("status %d, want 502 with the reason: %s", rec.Code, rec.Body)
	}

	desk.approveErr = station.ErrNotWaiting
	if rec := request(h, http.MethodPost, "/jobs/"+jobID+"/approve", password, url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown job: status %d, want 404", rec.Code)
	}
	desk.approveErr = station.ErrBusy
	// A second click on a job being carried out is no failure: see
	// TestASecondClickOnABusyJobIsNotAnError.
}

func TestThePageShowsWhatIsInTheVault(t *testing.T) {
	desk := &fakeDesk{rejected: map[string]string{}}
	h := newAt(desk, fakeVault{items: []vault.Item{{PackageID: packageID, Size: 548712, Strands: 4454}}})

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if !strings.Contains(page, packageID) || !strings.Contains(page, "4,454 strands") {
		t.Errorf("the vault's content is not listed")
	}
}

func TestHealthNeedsNoPassword(t *testing.T) {
	h, _ := newPage()
	if rec := request(h, http.MethodGet, "/healthz", "", nil); rec.Code != http.StatusOK {
		t.Errorf("status %d, want 200", rec.Code)
	}
}

const readJobID = "99999999-9999-4999-8999-999999999999"

// newReadPage is a page with one READ job waiting, with a suggested seed.
func newReadPage() (http.Handler, *fakeDesk) {
	desk := &fakeDesk{
		rejected: map[string]string{},
		waiting: []station.Waiting{{
			Job:  platform.Job{ID: readJobID, Kind: "read", PackageID: packageID, StrandCount: 4454},
			Seed: 271828,
		}},
	}
	return newAt(desk, fakeVault{}), desk
}

func TestAReadJobShowsTheErrorRateAndTheSeed(t *testing.T) {
	h, _ := newReadPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		`name="error_rate"`, `value="1"`, `max="10"`, // percent, default 1, at most 10
		`name="seed"`, `value="271828"`, // the random seed, shown before it is used
		`action="/jobs/` + readJobID + `/approve"`,
		`action="/jobs/` + readJobID + `/reject"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %s", want)
		}
	}
	// A write job has nothing to tune.
	writePage, _ := newPage()
	if strings.Contains(request(writePage, http.MethodGet, "/", password, nil).Body.String(), `name="error_rate"`) {
		t.Errorf("a write job shows an error-rate field")
	}
}

func TestApprovingAReadPassesTheRateAndTheSeed(t *testing.T) {
	h, desk := newReadPage()

	rec := request(h, http.MethodPost, "/jobs/"+readJobID+"/approve", password,
		url.Values{"error_rate": {"4"}, "seed": {"42"}})

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d, want 303: %s", rec.Code, rec.Body)
	}
	// The form speaks percent; the lab and the codec speak shares of 1.
	if desk.readOptions.ErrorRate != 0.04 || desk.readOptions.Seed != 42 {
		t.Errorf("read options = %+v, want rate 0.04 and seed 42", desk.readOptions)
	}

	// Left empty, the fields mean: 1%, and the seed that was shown.
	h, desk = newReadPage()
	request(h, http.MethodPost, "/jobs/"+readJobID+"/approve", password, url.Values{})
	if desk.readOptions.ErrorRate != 0.01 || desk.readOptions.Seed != 271828 {
		t.Errorf("defaults = %+v, want rate 0.01 and the suggested seed 271828", desk.readOptions)
	}
}

func TestAReadOutsideTheAllowedRangeIsRefused(t *testing.T) {
	for name, form := range map[string]url.Values{
		"above 10 percent":  {"error_rate": {"10.5"}, "seed": {"42"}},
		"negative":          {"error_rate": {"-1"}, "seed": {"42"}},
		"not a number":      {"error_rate": {"lots"}, "seed": {"42"}},
		"not finite":        {"error_rate": {"NaN"}, "seed": {"42"}},
		"seed not a number": {"error_rate": {"1"}, "seed": {"lucky"}},
		"seed negative":     {"error_rate": {"1"}, "seed": {"-7"}},
		"seed too large":    {"error_rate": {"1"}, "seed": {"4294967296"}},
	} {
		h, desk := newReadPage()
		rec := request(h, http.MethodPost, "/jobs/"+readJobID+"/approve", password, form)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
		if len(desk.approved) != 0 {
			t.Errorf("%s: the read was approved anyway", name)
		}
	}
}

func TestThePageRefreshesItsListsEveryThreeSeconds(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		`id="live"`,           // the part that is replaced
		`data-refresh="3000"`, // how often, in milliseconds
		`<script>`,            // the few lines that do it
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(page, "does not refresh by itself") {
		t.Errorf("the page still says it does not refresh by itself")
	}
}

func TestTheRefreshRunsNoCodeFromOutside(t *testing.T) {
	h, desk := newPage()
	// A package id is text from the platform. Whatever it holds, the page has
	// exactly one script: ours.
	desk.waiting[0].Job.PackageID = `</section><script>alert(1)</script>`

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if n := strings.Count(page, "<script"); n != 1 {
		t.Errorf("%d script tags in the page, want 1", n)
	}
}

func TestADiscardJobShowsWhyAndAsksForNoReadSettings(t *testing.T) {
	h, desk := newPage()
	reason := `The sequence does not match <the file>.`
	desk.waiting[0].Job.Kind = "discard"
	desk.waiting[0].Job.Reason = &reason

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		"Delete this DNA from the vault",
		// The reason is text from the platform: shown, and escaped.
		"The sequence does not match &lt;the file&gt;.",
		`action="/jobs/` + jobID + `/approve"`,
		`action="/jobs/` + jobID + `/reject"`,
		"cannot be undone",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	for _, unwanted := range []string{`name="error_rate"`, `name="seed"`} {
		if strings.Contains(page, unwanted) {
			t.Errorf("a discard job shows %s", unwanted)
		}
	}
}

func TestApprovingADiscardNeedsNoReadSettings(t *testing.T) {
	h, desk := newPage()
	desk.waiting[0].Job.Kind = "discard"

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/approve", password, url.Values{})

	if rec.Code != http.StatusSeeOther || len(desk.approved) != 1 {
		t.Errorf("status %d, approved %v; want 303 and the job approved", rec.Code, desk.approved)
	}
}

func TestAWriteJobOffersPreviewAndPrint(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		`action="/jobs/` + jobID + `/preview"`,
		`>Preview DNA</button>`,
		// Print is the approval of a write: same route, another word.
		`action="/jobs/` + jobID + `/approve"`,
		`>Print DNA</button>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(page, `>Approve</button>`) {
		t.Errorf("a write job still shows an Approve button")
	}
}

func TestOtherJobsHaveNoPrintButton(t *testing.T) {
	for _, kind := range []string{"read", "discard"} {
		h, desk := newPage()
		desk.waiting[0].Job.Kind = kind

		page := request(h, http.MethodGet, "/", password, nil).Body.String()

		if strings.Contains(page, `>Print DNA</button>`) {
			t.Errorf("a %s job shows a Print button", kind)
		}
		if !strings.Contains(page, `action="/jobs/`+jobID+`/preview"`) {
			t.Errorf("a %s job has no Preview button", kind)
		}
	}
}

func TestPreviewOfAJobShowsItsFirstStrands(t *testing.T) {
	h, desk := newPage()
	desk.preview = station.Preview{
		PackageID: packageID, Total: 4454,
		Strands: []station.Strand{{Title: "strand_000001", Letters: "ACGTACGT"}, {Title: "<b>odd</b>", Letters: "TTGA"}},
	}

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/preview", password, url.Values{})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	page := rec.Body.String()
	for _, want := range []string{
		"Strand 1", "ACGTACGT",
		"First 2 of 4,454 strands",
		"not written yet", "Nothing is stored yet",
		// Text that came from outside is shown as text.
		"&lt;b&gt;odd&lt;/b&gt;",
		// The job is still there to be decided.
		`action="/jobs/` + jobID + `/approve"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if len(desk.previewedJobs) != 1 || desk.previewedJobs[0] != jobID {
		t.Errorf("previewed jobs = %v, want the one job", desk.previewedJobs)
	}
	if len(desk.approved) != 0 {
		t.Errorf("a preview approved the job")
	}
}

func TestPreviewOfAStoredSequenceComesFromTheVault(t *testing.T) {
	h, desk := newPage()
	desk.preview = station.Preview{
		PackageID: packageID, FromVault: true, Total: 12,
		Strands: []station.Strand{{Title: "strand_000001", Letters: "ACGTACGT"}},
	}

	rec := request(h, http.MethodGet, "/vault/"+packageID, password, nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{"This DNA is stored in the vault", "First 1 of 12 strands", "ACGTACGT"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if len(desk.previewedStored) != 1 || desk.previewedStored[0] != packageID {
		t.Errorf("previewed sequences = %v, want the one package", desk.previewedStored)
	}
}

func TestTheVaultTableLinksToEachPreview(t *testing.T) {
	desk := &fakeDesk{rejected: map[string]string{}}
	h := newAt(desk, fakeVault{items: []vault.Item{{PackageID: packageID, Size: 1234, StoredAt: time.Now()}}})

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if !strings.Contains(page, `href="/vault/`+packageID+`"`) {
		t.Errorf("the vault table has no link to the preview")
	}
}

func TestAPreviewThatCannotBeShownSaysWhy(t *testing.T) {
	h, desk := newPage()

	desk.previewErr = station.ErrNotWaiting
	if rec := request(h, http.MethodPost, "/jobs/"+jobID+"/preview", password, url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("preview of a job that is gone: status %d, want 404", rec.Code)
	}
	desk.previewErr = fmt.Errorf("read sequence: %w", os.ErrNotExist)
	rec := request(h, http.MethodGet, "/vault/"+packageID, password, nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not in the vault") {
		t.Errorf("preview of a missing sequence: status %d, want 404 and a clear message", rec.Code)
	}
	desk.previewErr = errors.New("the platform is not answering")
	if rec := request(h, http.MethodPost, "/jobs/"+jobID+"/preview", password, url.Values{}); rec.Code != http.StatusBadGateway {
		t.Errorf("preview that failed: status %d, want 502", rec.Code)
	}
}

func TestAPreviewNeedsThePasswordAndAClick(t *testing.T) {
	h, desk := newPage()

	if rec := request(h, http.MethodPost, "/jobs/"+jobID+"/preview", "", url.Values{}); rec.Code != http.StatusUnauthorized {
		t.Errorf("preview without the password: status %d, want 401", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/vault/"+packageID, "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("vault preview without the password: status %d, want 401", rec.Code)
	}
	// The preview of a write job asks the platform for the design. A GET
	// (a link, a prefetch) must never set that off.
	if rec := request(h, http.MethodGet, "/jobs/"+jobID+"/preview", password, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET of a job preview: status %d, want 405", rec.Code)
	}
	if len(desk.previewedJobs)+len(desk.previewedStored) != 0 {
		t.Errorf("a refused request reached the station")
	}
}

func TestAPrintInProgressShowsHowFarItIs(t *testing.T) {
	h, desk := newPage()
	desk.waiting[0].Busy = true
	desk.waiting[0].Printed = 1200

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		"Printing strand 1,200 of 4,454",
		`<progress max="4454" value="1200"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	// No second decision while the first is carried out.
	if strings.Contains(page, `/approve"`) || strings.Contains(page, `/reject"`) {
		t.Errorf("a job being printed still shows its buttons")
	}
}

func TestThePageFollowsAPrintWithoutLeaving(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	// The Print and Preview forms are sent by the page's script, so the
	// page stays and can show the progress. Without the script they are
	// plain forms and still work.
	if strings.Count(page, "data-async") < 2 {
		t.Errorf("the Print and Preview forms are not marked for the script")
	}
	if !strings.Contains(page, `addEventListener("submit"`) {
		t.Errorf("the script does not take over those forms")
	}
}

// ----- the page after the review of December 2026 -----

func decided(ago time.Duration, d station.Decision) station.Decision {
	d.At = testNow.Add(-ago)
	d.PackageID = packageID
	return d
}

func TestADecisionJustTakenIsConfirmedAtTheTop(t *testing.T) {
	h, desk := newPage()
	desk.decisions = []station.Decision{decided(3*time.Second, station.Decision{Kind: "write", Outcome: "done", StrandCount: 9707})}

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if !strings.Contains(page, `role="status"`) || !strings.Contains(page, "Printed. 9,707 strands are now stored as DNA.") {
		t.Errorf("the page does not confirm the print that just ended")
	}
}

func TestAnOlderDecisionIsListedButNoLongerAnnounced(t *testing.T) {
	h, desk := newPage()
	desk.decisions = []station.Decision{
		decided(2*time.Minute, station.Decision{Kind: "read", Outcome: "done", ErrorRate: 0.04}),
		decided(5*time.Minute, station.Decision{Kind: "write", Outcome: "rejected", Reason: "Not <this> one."}),
		decided(9*time.Minute, station.Decision{Kind: "discard", Outcome: "done"}),
	}

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		"Recent decisions",
		"Read sent to the platform, with 4% errors.",
		"Rejected: write this DNA sequence.",
		"Not &lt;this&gt; one.",
		"Deleted. The DNA is no longer in the vault.",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(page, `class="done"`) {
		t.Errorf("a decision taken two minutes ago is still announced at the top")
	}
}

func TestASecondClickOnABusyJobIsNotAnError(t *testing.T) {
	h, desk := newPage()
	desk.approveErr = station.ErrBusy

	rec := request(h, http.MethodPost, "/jobs/"+jobID+"/approve", password, url.Values{})

	// The first click is being carried out: the second one is answered
	// like the first, with the way back to the page, and no red message.
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("status %d to %q, want 303 to /", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRejectingTakesTwoGesturesAndSaysWhoReadsTheReason(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	// The reject form sits in a closed <details>: open it, then send.
	open := strings.Index(page, "<details")
	form := strings.Index(page, `action="/jobs/`+jobID+`/reject"`)
	closing := strings.Index(page[form:], "</details>")
	if open < 0 || form < open || closing < 0 {
		t.Fatalf("the reject form is not inside a <details> block")
	}
	for _, want := range []string{
		"Reject…",
		"Reason (shown to the customer)",
		">Reject request</button>",
		"cannot be undone",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(page, "placeholder=") {
		t.Errorf("a field is labelled only by a placeholder")
	}
}

func TestEachKindOfJobNamesWhatItsButtonDoes(t *testing.T) {
	for kind, want := range map[string][]string{
		"write":   {"Write this DNA sequence to the vault", ">Print DNA</button>", ">Preview DNA</button>"},
		"read":    {"Read this DNA, so the customer can get the file back", ">Read DNA</button>", ">View stored DNA</button>", "Errors in this read (%)", "0 to 10", "Replay options"},
		"discard": {"Delete this DNA from the vault", ">Delete permanently</button>", ">View stored DNA</button>"},
	} {
		h, desk := newPage()
		desk.waiting[0].Job.Kind = kind

		page := request(h, http.MethodGet, "/", password, nil).Body.String()

		for _, text := range want {
			if !strings.Contains(page, text) {
				t.Errorf("a %s job does not show %q", kind, text)
			}
		}
		if strings.Contains(page, ">Approve</button>") {
			t.Errorf("a %s job still has a button called Approve", kind)
		}
	}
}

func TestACardShowsAShortIdAndReadableNumbers(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{
		// The whole id is there for a tool or a tooltip; the eye gets 8 characters.
		`data-package="` + packageID + `"`,
		`title="` + packageID + `"`,
		">bbbbbbbb…<",
		"4,454 strands",
		`<time datetime="2026-12-14T09:00:00Z"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
}

func TestAPreviewOpensInsideTheCardOfItsJob(t *testing.T) {
	h, desk := newPage()
	desk.preview = station.Preview{PackageID: packageID, Total: 4454, Strands: []station.Strand{{Title: "strand_000001", Letters: "ACGTACGT"}}}

	page := request(h, http.MethodPost, "/jobs/"+jobID+"/preview", password, url.Values{}).Body.String()

	card := strings.Index(page, `data-job="`+jobID+`"`)
	slot := strings.Index(page, `data-preview-for="`+jobID+`"`)
	letters := strings.Index(page, "ACGTACGT")
	end := strings.Index(page[card:], "</section>") + card
	if card < 0 || !(card < slot && slot < letters && letters < end) {
		t.Errorf("the preview is not inside the job's card (card %d, slot %d, letters %d, end %d)", card, slot, letters, end)
	}
	if !strings.Contains(page, "Strand 1") || !strings.Contains(page, "Close preview") {
		t.Errorf("the preview does not name its strand or offer to close")
	}
}

func TestTheVaultListCountsInStrandsLikeTheJobs(t *testing.T) {
	desk := &fakeDesk{rejected: map[string]string{}}
	h := newAt(desk, fakeVault{items: []vault.Item{{PackageID: packageID, Size: 1320152, Strands: 9707, StoredAt: testNow}}})

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	for _, want := range []string{"Stored as DNA (1)", "9,707 strands", ">View</a>"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(page, "1320152") {
		t.Errorf("the vault list still shows a raw number of bytes")
	}
}

func TestThePageWorksAndSaysSoWithoutItsScript(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	if !strings.Contains(page, "<noscript>") || !strings.Contains(page, "Reload the page to see new requests.") {
		t.Errorf("the page does not tell a browser without script how to see new requests")
	}
	if !strings.Contains(page, "Paused while you type.") {
		t.Errorf("the script has no word for the moment it stops refreshing")
	}
}

func TestAJobThatJustArrivedIsMarkedNew(t *testing.T) {
	h, desk := newPage()

	// newPage's job was claimed 30 seconds before testNow: not new any more.
	if page := request(h, http.MethodGet, "/", password, nil).Body.String(); strings.Contains(page, `class="new"`) {
		t.Errorf("a job claimed 30 seconds ago is still marked new")
	}

	desk.waiting[0].Job.ClaimedAt = testNow.Add(-4 * time.Second)
	if page := request(h, http.MethodGet, "/", password, nil).Body.String(); !strings.Contains(page, `class="new"`) {
		t.Errorf("a job claimed 4 seconds ago is not marked new")
	}
}

func TestARefusedRejectionSaysSoInTheCardAndKeepsItOpen(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodPost, "/jobs/"+jobID+"/reject", password, url.Values{"reason": {"   "}}).Body.String()

	card := strings.Index(page, `data-job="`+jobID+`"`)
	message := strings.Index(page, "Nothing was rejected. Give a reason (1 to 500 characters).")
	if card < 0 || message < card {
		t.Fatalf("the message is not in the job's card")
	}
	if !strings.Contains(page[card:message], "<details open") {
		t.Errorf("the reject block is closed although it holds the message")
	}
}

func TestThePageCarriesItsOwnTabIcon(t *testing.T) {
	h, _ := newPage()

	page := request(h, http.MethodGet, "/", password, nil).Body.String()

	// The icon is written inside the page: nothing is fetched, not even
	// /favicon.ico, which would be asked without the password.
	if !strings.Contains(page, `<link rel="icon" type="image/svg+xml" href="data:image/svg+xml,`) {
		t.Errorf("the page has no tab icon of its own")
	}
}
