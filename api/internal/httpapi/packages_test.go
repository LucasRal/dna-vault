package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"dna-vault/api/internal/objectstore"
	"dna-vault/api/internal/store"
	"dna-vault/api/internal/usertoken"
)

const testToken = "test-token"

// fakeObjects stands in for the object store: it keeps objects in a map and
// remembers what was deleted.
type fakeObjects struct {
	objects map[string][]byte
	deleted []string
	putErr  error
}

func newFakeObjects() *fakeObjects {
	return &fakeObjects{objects: map[string][]byte{}}
}

func (f *fakeObjects) Put(_ context.Context, key string, body io.Reader) error {
	if f.putErr != nil {
		return f.putErr
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.objects[key] = data
	return nil
}

func (f *fakeObjects) Get(_ context.Context, key string) (io.ReadCloser, error) {
	data, found := f.objects[key]
	if !found {
		return nil, fmt.Errorf("get object %s: %w", key, objectstore.ErrNotFound)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *fakeObjects) Delete(_ context.Context, key string) error {
	delete(f.objects, key)
	f.deleted = append(f.deleted, key)
	return nil
}

// fakeStore stands in for the database.
type fakeStore struct {
	events    map[string][]store.Event // by package id
	packages  []store.Package
	created   []store.NewPackage
	createErr error

	// The lab's side: jobs waiting, jobs the lab holds, and what it reported.
	labQueue      []store.LabJob
	claimed       map[string]store.LabJob
	designKeys    map[string]string
	completed     []string
	failedReasons map[string]string
	readsKeys     map[string]string
	needReads     bool // answer like the real store: no complete without reads
	readInfo      *store.ReadInfo
	designRefusal error

	downloaded     []string // recovery ids whose file was delivered
	restoreExpired bool     // the restored file is past its time
}

func (f *fakeStore) LabJobKind(_ context.Context, jobID string) (string, error) {
	if err := f.heldByLab(jobID); err != nil {
		return "", err
	}
	return f.claimed[jobID].Kind, nil
}

func (f *fakeStore) SetLabJobReads(_ context.Context, jobID, key string, read *store.ReadInfo) error {
	if err := f.heldByLab(jobID); err != nil {
		return err
	}
	if f.readsKeys == nil {
		f.readsKeys = map[string]string{}
	}
	f.readsKeys[jobID] = key
	f.readInfo = read
	return nil
}

func (f *fakeStore) RequestRecovery(_ context.Context, owner, id string) (store.Recovery, error) {
	for i, p := range f.packages {
		if p.Owner != owner || p.ID != id {
			continue
		}
		if p.Status != "vaulted" && p.Status != "restored" {
			return store.Recovery{}, &store.PackageStatusError{Status: p.Status}
		}
		f.packages[i].Status = "recovery_requested"
		return store.Recovery{
			ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PackageID: id, Status: "requested",
			CreatedAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
		}, nil
	}
	return store.Recovery{}, store.ErrNotFound
}

func (f *fakeStore) ClaimLabJob(context.Context) (store.LabJob, error) {
	if len(f.labQueue) == 0 {
		return store.LabJob{}, store.ErrNoJob
	}
	job := f.labQueue[0]
	f.labQueue = f.labQueue[1:]
	job.ClaimedAt = time.Date(2026, 12, 13, 12, 5, 0, 0, time.UTC)
	if f.claimed == nil {
		f.claimed = map[string]store.LabJob{}
	}
	f.claimed[job.ID] = job
	return job, nil
}

// heldByLab answers like the real store: unknown job, or known but not claimed.
func (f *fakeStore) heldByLab(jobID string) error {
	if _, held := f.claimed[jobID]; held {
		return nil
	}
	for _, queued := range f.labQueue {
		if queued.ID == jobID {
			return &store.JobStatusError{Status: "queued"}
		}
	}
	return store.ErrNotFound
}

func (f *fakeStore) LabJobDesignKey(_ context.Context, jobID string) (string, error) {
	if err := f.heldByLab(jobID); err != nil {
		return "", err
	}
	if f.designRefusal != nil {
		return "", f.designRefusal
	}
	return f.designKeys[jobID], nil
}

func (f *fakeStore) CompleteLabJob(_ context.Context, jobID string) error {
	if err := f.heldByLab(jobID); err != nil {
		return err
	}
	if f.needReads && f.readsKeys[jobID] == "" {
		return store.ErrReadsMissing
	}
	f.completed = append(f.completed, jobID)
	return nil
}

func (f *fakeStore) FailLabJob(_ context.Context, jobID, reason string) error {
	if err := f.heldByLab(jobID); err != nil {
		return err
	}
	if f.failedReasons == nil {
		f.failedReasons = map[string]string{}
	}
	f.failedReasons[jobID] = reason
	return nil
}

// RestoredFile behaves like the real one: only a restored package has a file
// to download, and only until it expires.
func (f *fakeStore) RestoredFile(_ context.Context, owner, id string) (store.RestoredFile, error) {
	for _, p := range f.packages {
		if p.Owner != owner || p.ID != id {
			continue
		}
		if p.Status != "restored" {
			return store.RestoredFile{}, &store.PackageStatusError{Status: p.Status}
		}
		if f.restoreExpired {
			return store.RestoredFile{}, store.ErrRestoreGone
		}
		return store.RestoredFile{
			RecoveryID: "rec-1", Key: "restored/rec-1.bin",
			FileName: p.FileName, SHA256: p.SHA256, SizeBytes: p.SizeBytes,
		}, nil
	}
	return store.RestoredFile{}, store.ErrNotFound
}

// FinishDownload records the delivery: the package returns to vaulted.
func (f *fakeStore) FinishDownload(_ context.Context, recoveryID string) error {
	f.downloaded = append(f.downloaded, recoveryID)
	for i := range f.packages {
		if f.packages[i].Status == "restored" {
			f.packages[i].Status = "vaulted"
		}
	}
	return nil
}

func (f *fakeStore) Ping(context.Context) error { return nil }

func (f *fakeStore) PackageIDTaken(_ context.Context, id string) (bool, error) {
	for _, p := range f.packages {
		if p.ID == id {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) CreatePackage(_ context.Context, p store.NewPackage) (store.Package, error) {
	if f.createErr != nil {
		return store.Package{}, f.createErr
	}
	f.created = append(f.created, p)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pkg := store.Package{
		ID: p.ID, Owner: p.Owner, FileName: p.FileName, SizeBytes: p.SizeBytes,
		SHA256: p.SHA256, Status: "uploaded", CreatedAt: now, UpdatedAt: now,
	}
	f.packages = append(f.packages, pkg)
	return pkg, nil
}

func (f *fakeStore) PackageEvents(ctx context.Context, owner, id string) ([]store.Event, error) {
	if _, err := f.GetPackage(ctx, owner, id); err != nil {
		return nil, err
	}
	return f.events[id], nil
}

func (f *fakeStore) ListPackages(_ context.Context, owner string) ([]store.Package, error) {
	var out []store.Package
	for _, p := range f.packages {
		if p.Owner == owner {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeStore) GetPackage(_ context.Context, owner, id string) (store.Package, error) {
	for _, p := range f.packages {
		if p.Owner == owner && p.ID == id {
			return p, nil
		}
	}
	return store.Package{}, store.ErrNotFound
}

// fakeUsers stands in for the check of user tokens: a token is the name of
// a user, and "provider-down" is the provider not answering.
type fakeUsers map[string]string

func (f fakeUsers) Verify(_ context.Context, token string) (string, error) {
	if token == "provider-down" {
		return "", usertoken.ErrUnavailable
	}
	if subject, ok := f[token]; ok {
		return subject, nil
	}
	return "", usertoken.ErrInvalid
}

// signInServer is testServer when users sign in: two users, each with a token.
func signInServer() (http.Handler, *fakeStore, *fakeObjects) {
	st, objects := &fakeStore{}, newFakeObjects()
	router := NewRouter(Deps{
		Store: st, Objects: objects,
		Users:         fakeUsers{"ada-token": "user-ada", "bob-token": "user-bob"},
		CustomerToken: testToken, LabToken: testLabToken, MaxUploadBytes: 1024,
	})
	return router, st, objects
}

func TestWhenUsersSignInEachSeesOnlyTheirOwnFiles(t *testing.T) {
	h, st, _ := signInServer()
	data := []byte("encrypted bytes")
	rec := upload(h, bytes.NewReader(data), "ada.enc", sha256Hex(data), "ada-token")
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
	if len(st.created) != 1 || st.created[0].Owner != "user-ada" {
		t.Fatalf("created = %+v, want one package owned by user-ada", st.created)
	}
	var mine struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mine); err != nil {
		t.Fatal(err)
	}

	if list := get(h, "/packages", "ada-token"); !strings.Contains(list.Body.String(), "ada.enc") {
		t.Errorf("ada's list = %s, want her file", list.Body)
	}
	if list := get(h, "/packages", "bob-token"); list.Code != http.StatusOK || strings.Contains(list.Body.String(), "ada.enc") {
		t.Errorf("bob's list = %d %s, want 200 without ada's file", list.Code, list.Body)
	}
	// Knowing the id is not enough: every route answers as if it did not exist.
	for _, path := range []string{"", "/events", "/design-preview", "/download"} {
		if rec := get(h, "/packages/"+mine.ID+path, "bob-token"); rec.Code != http.StatusNotFound {
			t.Errorf("bob on ada's package%s = %d, want 404", path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/packages/"+mine.ID+"/recovery", nil)
	req.Header.Set("Authorization", "Bearer bob-token")
	recovery := httptest.NewRecorder()
	h.ServeHTTP(recovery, req)
	if recovery.Code != http.StatusNotFound {
		t.Errorf("bob asking for ada's file back = %d, want 404", recovery.Code)
	}
}

func TestWhenUsersSignInOtherTokensAreRefused(t *testing.T) {
	h, _, _ := signInServer()
	// The shared customer token opens nothing any more: otherwise it would
	// be a way around the sign-in. Nor does the lab's token, or none.
	for name, token := range map[string]string{"the customer token": testToken, "the lab token": testLabToken, "an unknown token": "nope", "no token": ""} {
		rec := get(h, "/packages", token)
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
			t.Errorf("%s: %d %s, want 401 unauthorized", name, rec.Code, rec.Body)
		}
	}
}

func TestWhenTheIdentityProviderIsDownTheAnswerIs503Not401(t *testing.T) {
	h, _, _ := signInServer()
	rec := get(h, "/packages", "provider-down")
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "identity_unavailable" {
		t.Errorf("%d %s, want 503 identity_unavailable: the token may be fine, we could not check it", rec.Code, rec.Body)
	}
}

func TestWhenUsersSignInTheLabsDoorIsUnchanged(t *testing.T) {
	h, _, _ := signInServer()
	post := func(token string) int {
		req := httptest.NewRequest(http.MethodPost, "/lab/jobs/claim", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post("ada-token"); code != http.StatusUnauthorized {
		t.Errorf("a user's token on the lab's door = %d, want 401", code)
	}
	if code := post(testLabToken); code == http.StatusUnauthorized {
		t.Errorf("the lab's token was refused on its own door")
	}
}

// testServer builds the real router around the two fakes, with a 1 KB limit.
func testServer() (http.Handler, *fakeStore, *fakeObjects) {
	st, objects := &fakeStore{}, newFakeObjects()
	router := NewRouter(Deps{
		Store: st, Objects: objects,
		CustomerToken: testToken, LabToken: testLabToken, MaxUploadBytes: 1024,
	})
	return router, st, objects
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// upload sends POST /packages and returns the recorded response.
func upload(h http.Handler, body io.Reader, fileName, sha, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/packages?file_name="+fileName, body)
	req.Header.Set("Content-Type", "application/octet-stream")
	if sha != "" {
		req.Header.Set("X-Content-SHA256", sha)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(h http.Handler, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// errorCode reads the `error.code` field of the shared error format.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the error body is not JSON: %v: %s", err, rec.Body)
	}
	if body.Error.Message == "" {
		t.Errorf("the error has no message: %s", rec.Body)
	}
	return body.Error.Code
}

func TestUploadStoresTheBytesAndCreatesThePackage(t *testing.T) {
	h, st, objects := testServer()
	data := []byte("encrypted bytes, as far as the platform can tell")

	rec := upload(h, bytes.NewReader(data), "report.pdf.enc", sha256Hex(data), testToken)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
	var pkg map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &pkg); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if pkg["status"] != "uploaded" || pkg["file_name"] != "report.pdf.enc" ||
		pkg["sha256"] != sha256Hex(data) || pkg["size_bytes"] != float64(len(data)) {
		t.Errorf("unexpected package: %s", rec.Body)
	}
	// Fields that have no value yet must be present and null, as in the contract.
	for _, field := range []string{"failure_reason", "strand_count", "purged_at", "latest_recovery"} {
		if value, present := pkg[field]; !present || value != nil {
			t.Errorf("field %q = %v (present: %v), want null", field, value, present)
		}
	}
	id, _ := pkg["id"].(string)
	if got := rec.Header().Get("Location"); got != "/packages/"+id {
		t.Errorf("Location = %q, want /packages/%s", got, id)
	}

	// Exactly one object, holding exactly the uploaded bytes.
	if len(objects.objects) != 1 || !bytes.Equal(objects.objects["uploads/"+id], data) {
		t.Errorf("the object store holds %d objects; want the upload under uploads/%s", len(objects.objects), id)
	}
	// Exactly one package, pointing at that object, owned by the caller.
	if len(st.created) != 1 {
		t.Fatalf("%d packages created, want 1", len(st.created))
	}
	created := st.created[0]
	if created.UploadKey != "uploads/"+id || created.Owner != "demo" ||
		created.SizeBytes != int64(len(data)) || created.SHA256 != sha256Hex(data) {
		t.Errorf("unexpected new package: %+v", created)
	}
}

func TestUploadWithAWrongSHA256IsRefusedAndLeavesNothing(t *testing.T) {
	h, st, objects := testServer()
	data := []byte("encrypted bytes")
	wrong := sha256Hex([]byte("some other bytes"))

	rec := upload(h, bytes.NewReader(data), "a.enc", wrong, testToken)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body)
	}
	if code := errorCode(t, rec); code != "checksum_mismatch" {
		t.Errorf("error code = %q, want checksum_mismatch", code)
	}
	if len(objects.objects) != 0 || len(objects.deleted) != 1 {
		t.Errorf("the stored object was not removed: %d left, %d deleted", len(objects.objects), len(objects.deleted))
	}
	if len(st.created) != 0 {
		t.Errorf("a package was created for a refused upload")
	}
}

func TestUploadOverTheSizeLimitIsRefused(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 1025) // one byte over the 1 KB test limit

	// A table test: the same check for several cases. Each case is a struct
	// with a name and the body to send.
	cases := []struct {
		name string
		body io.Reader
	}{
		// The client announces the size (Content-Length): refused before
		// anything is stored.
		{"announced size", bytes.NewReader(big)},
		// The size is not announced (a stream): found out while reading.
		// Wrapping the reader hides its length from the HTTP library.
		{"unannounced size", io.NopCloser(bytes.NewReader(big))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, st, objects := testServer()

			rec := upload(h, tc.body, "big.enc", sha256Hex(big), testToken)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body)
			}
			if code := errorCode(t, rec); code != "too_large" {
				t.Errorf("error code = %q, want too_large", code)
			}
			if len(objects.objects) != 0 {
				t.Errorf("an oversize object was left in the store")
			}
			if len(st.created) != 0 {
				t.Errorf("a package was created for an oversize upload")
			}
		})
	}
}

func TestUploadExactlyAtTheLimitIsAccepted(t *testing.T) {
	h, _, _ := testServer()
	data := bytes.Repeat([]byte("x"), 1024)

	rec := upload(h, bytes.NewReader(data), "edge.enc", sha256Hex(data), testToken)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
}

func TestUploadDeletesTheObjectWhenTheDatabaseFails(t *testing.T) {
	h, st, objects := testServer()
	st.createErr = errors.New("the transaction failed")
	data := []byte("encrypted bytes")

	rec := upload(h, bytes.NewReader(data), "a.enc", sha256Hex(data), testToken)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body)
	}
	if code := errorCode(t, rec); code != "internal" {
		t.Errorf("error code = %q, want internal", code)
	}
	if strings.Contains(rec.Body.String(), "transaction failed") {
		t.Errorf("the internal error leaked to the client: %s", rec.Body)
	}
	if len(objects.objects) != 0 || len(objects.deleted) != 1 {
		t.Errorf("the orphan object was not removed: %d left, %d deleted", len(objects.objects), len(objects.deleted))
	}
}

func TestUploadRejectsBadRequests(t *testing.T) {
	data := []byte("encrypted bytes")
	good := sha256Hex(data)

	cases := []struct {
		name, fileName, sha, token string
		wantStatus                 int
		wantCode                   string
	}{
		{"no token", "a.enc", good, "", http.StatusUnauthorized, "unauthorized"},
		{"wrong token", "a.enc", good, "nope", http.StatusUnauthorized, "unauthorized"},
		{"no file name", "", good, testToken, http.StatusBadRequest, "bad_request"},
		{"no checksum", "a.enc", "", testToken, http.StatusBadRequest, "bad_request"},
		{"checksum not hex", "a.enc", "not-a-sha", testToken, http.StatusBadRequest, "bad_request"},
		{"checksum in capitals", "a.enc", strings.ToUpper(good), testToken, http.StatusBadRequest, "bad_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, st, objects := testServer()

			rec := upload(h, bytes.NewReader(data), tc.fileName, tc.sha, tc.token)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if code := errorCode(t, rec); code != tc.wantCode {
				t.Errorf("error code = %q, want %q", code, tc.wantCode)
			}
			if len(objects.objects) != 0 || len(st.created) != 0 {
				t.Errorf("a refused request left something behind")
			}
		})
	}
}

func TestListAndGetReturnOnlyTheCallersPackages(t *testing.T) {
	h, st, _ := testServer()
	data := []byte("encrypted bytes")
	rec := upload(h, bytes.NewReader(data), "mine.enc", sha256Hex(data), testToken)
	var mine struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mine); err != nil {
		t.Fatal(err)
	}
	// Someone else's package, put straight into the fake database.
	st.packages = append(st.packages, store.Package{
		ID: "11111111-1111-4111-8111-111111111111", Owner: "someone-else", FileName: "theirs.enc", Status: "uploaded",
	})

	list := get(h, "/packages", testToken)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", list.Code, list.Body)
	}
	var listed struct {
		Packages []map[string]any `json:"packages"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Packages) != 1 || listed.Packages[0]["id"] != mine.ID {
		t.Errorf("list = %s, want only package %s", list.Body, mine.ID)
	}

	one := get(h, "/packages/"+mine.ID, testToken)
	if one.Code != http.StatusOK || !strings.Contains(one.Body.String(), "mine.enc") {
		t.Errorf("get = %d %s, want 200 with mine.enc", one.Code, one.Body)
	}

	theirs := get(h, "/packages/11111111-1111-4111-8111-111111111111", testToken)
	if theirs.Code != http.StatusNotFound || errorCode(t, theirs) != "not_found" {
		t.Errorf("someone else's package: status %d, want 404 not_found", theirs.Code)
	}
}

func TestAnEmptyListIsAnEmptyArrayNotNull(t *testing.T) {
	h, _, _ := testServer()

	rec := get(h, "/packages", testToken)

	if got := strings.TrimSpace(rec.Body.String()); got != `{"packages":[]}` {
		t.Errorf("body = %s, want {\"packages\":[]}", got)
	}
}

func TestGetRejectsBadRequests(t *testing.T) {
	h, _, _ := testServer()

	cases := []struct {
		name, path, token string
		wantStatus        int
		wantCode          string
	}{
		{"list without token", "/packages", "", http.StatusUnauthorized, "unauthorized"},
		{"id is not a UUID", "/packages/42", testToken, http.StatusBadRequest, "bad_request"},
		{"unknown id", "/packages/22222222-2222-4222-8222-222222222222", testToken, http.StatusNotFound, "not_found"},
		{"unknown route", "/nothing-here", testToken, http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(h, tc.path, tc.token)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if code := errorCode(t, rec); code != tc.wantCode {
				t.Errorf("error code = %q, want %q", code, tc.wantCode)
			}
		})
	}
}

func TestHealthNeedsNoToken(t *testing.T) {
	h, _, _ := testServer()

	rec := get(h, "/healthz", "")

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
}

// tenStrands is a small design: ten strands of four letters.
func tenStrands() []byte {
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&b, ">strand_%06d\nACGT\n", i)
	}
	return []byte(b.String())
}

// encodedPackage puts an encoded package and its design straight into the fakes.
func encodedPackage(st *fakeStore, objects *fakeObjects) string {
	const id = "33333333-3333-4333-8333-333333333333"
	key := "designs/" + id + ".fasta"
	strands := 10
	st.packages = append(st.packages, store.Package{
		ID: id, Owner: "demo", FileName: "a.enc", Status: "awaiting_write",
		DesignKey: &key, StrandCount: &strands,
	})
	objects.objects[key] = tenStrands()
	return id
}

func TestDesignPreviewReturnsTheFirstFiveStrands(t *testing.T) {
	h, st, objects := testServer()
	id := encodedPackage(st, objects)

	rec := get(h, "/packages/"+id+"/design-preview", testToken)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", got)
	}
	want := ">strand_000001\nACGT\n>strand_000002\nACGT\n>strand_000003\nACGT\n>strand_000004\nACGT\n>strand_000005\nACGT\n"
	if rec.Body.String() != want {
		t.Errorf("body = %q, want the first five strands", rec.Body)
	}
}

func TestDesignPreviewHonoursTheStrandsParameter(t *testing.T) {
	h, st, objects := testServer()
	id := encodedPackage(st, objects)

	two := get(h, "/packages/"+id+"/design-preview?strands=2", testToken)
	if got := strings.Count(two.Body.String(), ">strand_"); two.Code != http.StatusOK || got != 2 {
		t.Errorf("strands=2: status %d with %d strands, want 200 with 2", two.Code, got)
	}

	// Asking for more than the design has returns what there is.
	all := get(h, "/packages/"+id+"/design-preview?strands=50", testToken)
	if got := strings.Count(all.Body.String(), ">strand_"); all.Code != http.StatusOK || got != 10 {
		t.Errorf("strands=50: status %d with %d strands, want 200 with 10", all.Code, got)
	}

	for _, bad := range []string{"0", "51", "-1", "abc"} {
		rec := get(h, "/packages/"+id+"/design-preview?strands="+bad, testToken)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
			t.Errorf("strands=%s: status %d, want 400 bad_request", bad, rec.Code)
		}
	}
}

func TestDesignPreviewBeforeEncodingAndAfterThePurge(t *testing.T) {
	h, st, _ := testServer()
	purged := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	st.packages = append(st.packages,
		// Not encoded yet: there is no design.
		store.Package{ID: "44444444-4444-4444-8444-444444444444", Owner: "demo", Status: "uploaded"},
		// Vaulted: the design existed and was deleted (rule 3).
		store.Package{ID: "55555555-5555-4555-8555-555555555555", Owner: "demo", Status: "vaulted", PurgedAt: &purged},
		// Someone else's.
		store.Package{ID: "66666666-6666-4666-8666-666666666666", Owner: "someone-else", Status: "awaiting_write"},
	)

	cases := []struct {
		name, id   string
		wantStatus int
		wantCode   string
	}{
		{"not encoded yet", "44444444-4444-4444-8444-444444444444", http.StatusConflict, "invalid_status"},
		{"purged after vaulting", "55555555-5555-4555-8555-555555555555", http.StatusGone, "design_purged"},
		{"someone else's package", "66666666-6666-4666-8666-666666666666", http.StatusNotFound, "not_found"},
		{"unknown package", "77777777-7777-4777-8777-777777777777", http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(h, "/packages/"+tc.id+"/design-preview", testToken)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if code := errorCode(t, rec); code != tc.wantCode {
				t.Errorf("error code = %q, want %q", code, tc.wantCode)
			}
		})
	}
}

// uploadWithID sends POST /packages with an id chosen by the caller.
func uploadWithID(h http.Handler, body []byte, id string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/packages?file_name=a.enc&id="+id, bytes.NewReader(body))
	req.Header.Set("X-Content-SHA256", sha256Hex(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUploadAcceptsAnIDChosenByTheBrowser(t *testing.T) {
	h, st, objects := testServer()
	const id = "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d"
	body := []byte("encrypted bytes")

	rec := uploadWithID(h, body, id)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
	// The browser wrote this id in the key file BEFORE uploading; the
	// package must carry exactly that id.
	if len(st.created) != 1 || st.created[0].ID != id {
		t.Fatalf("created = %+v, want the package with the browser's id", st.created)
	}
	if string(objects.objects["uploads/"+id]) != string(body) {
		t.Errorf("the bytes are not stored under the browser's id")
	}
}

func TestUploadRefusesAnIDThatIsNotAUUID(t *testing.T) {
	h, st, objects := testServer()

	for _, id := range []string{"abc", "../../etc/passwd", "3F2B8C1E-5D4A-4F6B-9C7D-8E9F0A1B2C3D"} {
		rec := uploadWithID(h, []byte("x"), url.QueryEscape(id))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("id %q: status = %d, want 400", id, rec.Code)
		}
	}
	if len(st.created) != 0 || len(objects.objects) != 0 {
		t.Errorf("a refused upload left something behind")
	}
}

func TestUploadRefusesAnIDAlreadyInUseAndTouchesNothing(t *testing.T) {
	h, st, objects := testServer()
	const id = "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d"
	if rec := uploadWithID(h, []byte("the first file"), id); rec.Code != http.StatusCreated {
		t.Fatalf("first upload: %d", rec.Code)
	}

	rec := uploadWithID(h, []byte("another file, same id"), id)

	if rec.Code != http.StatusConflict || errorCode(t, rec) != "id_taken" {
		t.Fatalf("status = %d, want 409 id_taken: %s", rec.Code, rec.Body)
	}
	// The object key is built from the id: the first package's file must
	// not have been overwritten, nor deleted while refusing the second.
	if string(objects.objects["uploads/"+id]) != "the first file" {
		t.Errorf("the first package's file is now %q", objects.objects["uploads/"+id])
	}
	if len(st.created) != 1 {
		t.Errorf("%d packages created, want 1", len(st.created))
	}
}
