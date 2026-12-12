package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dna-vault/api/internal/store"
)

const (
	testLabToken = "test-lab-token"
	labJobID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	labPackageID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// queueWriteJob puts one queued write job, and the design it is about, into
// the fakes.
func queueWriteJob(st *fakeStore, objects *fakeObjects) {
	st.labQueue = append(st.labQueue, store.LabJob{
		ID: labJobID, Kind: "write", PackageID: labPackageID, StrandCount: 10,
		CreatedAt: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	})
	st.designKeys = map[string]string{labJobID: "designs/" + labPackageID + ".fasta"}
	objects.objects["designs/"+labPackageID+".fasta"] = tenStrands()
}

// call sends a request with a bearer token and an optional body.
func call(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTheWrongTokenCannotClaim(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)

	cases := []struct{ name, token string }{
		{"no token", ""},
		{"a made-up token", "not-the-token"},
		// The customer's token is a valid token, but not for the lab's door.
		{"the customer token", testToken},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := call(h, http.MethodPost, "/lab/jobs/claim", tc.token, "")
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
				t.Errorf("status = %d, want 401 unauthorized: %s", rec.Code, rec.Body)
			}
		})
	}
	if len(st.labQueue) != 1 || len(st.claimed) != 0 {
		t.Errorf("a refused caller still took the job")
	}

	// And the other way round: the lab's token opens nothing on /packages.
	if rec := get(h, "/packages", testLabToken); rec.Code != http.StatusUnauthorized {
		t.Errorf("the lab token listed packages: status %d", rec.Code)
	}
}

func TestEveryLabEndpointNeedsTheLabToken(t *testing.T) {
	h, _, _ := testServer()
	for _, e := range []struct{ method, path string }{
		{http.MethodPost, "/lab/jobs/claim"},
		{http.MethodGet, "/lab/jobs/" + labJobID + "/design"},
		{http.MethodPost, "/lab/jobs/" + labJobID + "/complete"},
		{http.MethodPost, "/lab/jobs/" + labJobID + "/fail"},
	} {
		if rec := call(h, e.method, e.path, testToken, `{"reason":"x"}`); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with the customer token: status %d, want 401", e.method, e.path, rec.Code)
		}
	}
}

func TestClaimReturnsTheJobAndThen204(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)

	rec := call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var job map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if job["id"] != labJobID || job["kind"] != "write" || job["package_id"] != labPackageID ||
		job["strand_count"] != float64(10) || job["created_at"] == nil || job["claimed_at"] == nil {
		t.Errorf("unexpected job: %v", job)
	}
	// The lab learns what to write, never whose file it is.
	for _, secret := range []string{"owner", "file_name", "sha256", "design_key", "upload_key"} {
		if _, present := job[secret]; present {
			t.Errorf("the job tells the lab %q", secret)
		}
	}

	// Nothing else is waiting: 204 with an empty body.
	rec = call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("second claim: status %d with body %q, want an empty 204", rec.Code, rec.Body)
	}
}

func TestDesignReturnsTheWholeDesignOfAClaimedJob(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	rec := call(h, http.MethodGet, "/lab/jobs/"+labJobID+"/design", testLabToken, "")

	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("status = %d, type %q; want 200 text/plain", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Body.String() != string(tenStrands()) {
		t.Errorf("the body is not the stored design, byte for byte")
	}
}

func TestLabEndpointsAnswerTheStoresRefusals(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects) // queued, NOT claimed

	// A job that is not claimed: 409 on all three.
	for _, e := range []struct{ method, path, body string }{
		{http.MethodGet, "/design", ""},
		{http.MethodPost, "/complete", ""},
		{http.MethodPost, "/fail", `{"reason":"no"}`},
	} {
		rec := call(h, e.method, "/lab/jobs/"+labJobID+e.path, testLabToken, e.body)
		if rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
			t.Errorf("%s on a queued job: status %d, want 409 invalid_status", e.path, rec.Code)
		}
	}
	// A job that does not exist, and an id that is not even a UUID: 404.
	for _, id := range []string{"cccccccc-cccc-4ccc-8ccc-cccccccccccc", "not-a-uuid"} {
		rec := call(h, http.MethodPost, "/lab/jobs/"+id+"/complete", testLabToken, "")
		if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
			t.Errorf("complete on %s: status %d, want 404 not_found", id, rec.Code)
		}
	}
}

func TestCompleteReportsTheJobDone(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	rec := call(h, http.MethodPost, "/lab/jobs/"+labJobID+"/complete", testLabToken, "")

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if len(st.completed) != 1 || st.completed[0] != labJobID {
		t.Errorf("completed = %v, want the job", st.completed)
	}
}

func TestFailPassesTheOperatorsReason(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	rec := call(h, http.MethodPost, "/lab/jobs/"+labJobID+"/fail", testLabToken, `{"reason":"  The order looks wrong.  "}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if got := st.failedReasons[labJobID]; got != "The order looks wrong." {
		t.Errorf("reason = %q, want the operator's words, trimmed", got)
	}
}

func TestFailNeedsAReason(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	for name, body := range map[string]string{
		"no body":       "",
		"not JSON":      "because",
		"no reason":     `{}`,
		"blank reason":  `{"reason":"   "}`,
		"over 500 long": `{"reason":"` + strings.Repeat("x", 501) + `"}`,
	} {
		rec := call(h, http.MethodPost, "/lab/jobs/"+labJobID+"/fail", testLabToken, body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
			t.Errorf("%s: status %d, want 400 bad_request", name, rec.Code)
		}
	}
	if len(st.failedReasons) != 0 {
		t.Errorf("a failure was recorded without a valid reason")
	}
}

func putReads(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/lab/jobs/"+labJobID+"/reads", strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestReadsAreStoredForAClaimedJob(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")
	const read = ">strand_000001\nACGT\n"

	rec := putReads(h, testLabToken, read)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
	}
	key := "reads/" + labJobID + ".fasta"
	if string(objects.objects[key]) != read {
		t.Errorf("the object %s is %q, want the body", key, objects.objects[key])
	}
	if st.readsKeys[labJobID] != key {
		t.Errorf("recorded key = %q, want %s", st.readsKeys[labJobID], key)
	}

	// Sending again replaces the previous read.
	if rec := putReads(h, testLabToken, read+">strand_000002\nTTTT\n"); rec.Code != http.StatusNoContent {
		t.Fatalf("second send: status %d", rec.Code)
	}
	if !strings.Contains(string(objects.objects[key]), "strand_000002") {
		t.Errorf("the second read did not replace the first")
	}
}

func TestReadsAreRefusedWhenTheyShouldBe(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects) // queued, not claimed yet

	if rec := putReads(h, testToken, "ACGT"); rec.Code != http.StatusUnauthorized {
		t.Errorf("the customer token: status %d, want 401", rec.Code)
	}
	if rec := putReads(h, testLabToken, "ACGT"); rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
		t.Errorf("a job that is not claimed: status %d, want 409 invalid_status", rec.Code)
	}

	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")
	if rec := putReads(h, testLabToken, ""); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
		t.Errorf("an empty body: status %d, want 400 bad_request", rec.Code)
	}
	// The limit follows the upload limit (1 KB in tests): a read of a file
	// that size is a few KB of letters, never hundreds.
	if rec := putReads(h, testLabToken, strings.Repeat("ACGT", 50_000)); rec.Code != http.StatusRequestEntityTooLarge || errorCode(t, rec) != "too_large" {
		t.Errorf("200 KB of letters: status %d, want 413 too_large", rec.Code)
	}
	if len(st.readsKeys) != 0 {
		t.Errorf("a refused read was recorded: %v", st.readsKeys)
	}
	if _, stored := objects.objects["reads/"+labJobID+".fasta"]; stored {
		t.Errorf("a refused read was left in the object store")
	}
}

func TestCompleteWithoutReadsAnswers409(t *testing.T) {
	h, st, objects := testServer()
	queueWriteJob(st, objects)
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")
	st.needReads = true

	rec := call(h, http.MethodPost, "/lab/jobs/"+labJobID+"/complete", testLabToken, "")
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
		t.Fatalf("status = %d, want 409 invalid_status: %s", rec.Code, rec.Body)
	}

	putReads(h, testLabToken, ">strand_000001\nACGT\n")
	rec = call(h, http.MethodPost, "/lab/jobs/"+labJobID+"/complete", testLabToken, "")
	if rec.Code != http.StatusNoContent {
		t.Errorf("after the reads: status %d, want 204", rec.Code)
	}
}

func TestClaimTellsTheLabWhyASequenceIsToBeDiscarded(t *testing.T) {
	h, st, _ := testServer()
	reason := "The sequence read back from the vault does not match the file."
	st.labQueue = []store.LabJob{{ID: labJobID, Kind: "discard", PackageID: "33333333-3333-4333-8333-333333333333", Reason: &reason}}

	rec := call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var job struct {
		Kind   string  `json:"kind"`
		Reason *string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.Kind != "discard" || job.Reason == nil || *job.Reason != reason {
		t.Errorf("job = %+v, want a discard with its reason", job)
	}
}

func TestClaimSendsANullReasonForOtherJobs(t *testing.T) {
	h, st, _ := testServer()
	st.labQueue = []store.LabJob{{ID: labJobID, Kind: "write", PackageID: "33333333-3333-4333-8333-333333333333"}}

	rec := call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	if !strings.Contains(rec.Body.String(), `"reason":null`) {
		t.Errorf("body = %s, want \"reason\":null", rec.Body)
	}
}

func TestADiscardJobTakesNoReads(t *testing.T) {
	h, st, objects := testServer()
	st.labQueue = []store.LabJob{{ID: labJobID, Kind: "discard", PackageID: "33333333-3333-4333-8333-333333333333"}}
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")

	rec := putReads(h, testLabToken, ">strand_000001\nACGT\n")

	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409: %s", rec.Code, rec.Body)
	}
	if len(objects.objects) != 0 {
		t.Errorf("reads for a discard job were stored: %d objects", len(objects.objects))
	}
}
