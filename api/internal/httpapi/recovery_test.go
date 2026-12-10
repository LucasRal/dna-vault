package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dna-vault/api/internal/store"
)

const vaultedID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"

func vaultedPackage(st *fakeStore) {
	st.packages = append(st.packages, store.Package{ID: vaultedID, Owner: "demo", FileName: "a.enc", Status: "vaulted"})
}

func TestRecoveryOfANonVaultedPackageIsRefused(t *testing.T) {
	// Every status in which there is nothing in the vault to read yet, or in
	// which a recovery is already under way.
	for _, status := range []string{"uploaded", "encoded", "awaiting_write", "written", "failed", "recovery_requested"} {
		t.Run(status, func(t *testing.T) {
			h, st, _ := testServer()
			st.packages = append(st.packages, store.Package{ID: vaultedID, Owner: "demo", Status: status})

			rec := call(h, http.MethodPost, "/packages/"+vaultedID+"/recovery", testToken, "")

			if rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
				t.Fatalf("status = %d, want 409 invalid_status: %s", rec.Code, rec.Body)
			}
			// The message tells the customer where the package is.
			if !strings.Contains(rec.Body.String(), status) {
				t.Errorf("the message does not name the current status: %s", rec.Body)
			}
			if st.packages[0].Status != status {
				t.Errorf("the package moved to %s", st.packages[0].Status)
			}
		})
	}
}

func TestRecoveryOfAVaultedPackageIsAccepted(t *testing.T) {
	h, st, _ := testServer()
	vaultedPackage(st)

	rec := call(h, http.MethodPost, "/packages/"+vaultedID+"/recovery", testToken, "")

	// 202 Accepted: "recorded, not done". An operator still has to approve.
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if body["status"] != "requested" || body["package_id"] != vaultedID || body["id"] == "" {
		t.Errorf("unexpected body: %v", body)
	}
	// Present and null until the lab reads: the contract lists them as required.
	for _, field := range []string{"error_rate", "read_seed", "failure_reason", "finished_at"} {
		if value, present := body[field]; !present || value != nil {
			t.Errorf("%s = %v (present: %v), want null", field, value, present)
		}
	}

	// A second request while the first is open: refused.
	rec = call(h, http.MethodPost, "/packages/"+vaultedID+"/recovery", testToken, "")
	if rec.Code != http.StatusConflict {
		t.Errorf("second request: status %d, want 409", rec.Code)
	}
}

func TestRecoveryIsTheCustomersToAsk(t *testing.T) {
	h, st, _ := testServer()
	vaultedPackage(st)
	st.packages = append(st.packages, store.Package{ID: "ffffffff-ffff-4fff-8fff-ffffffffffff", Owner: "someone-else", Status: "vaulted"})

	for name, tc := range map[string]struct {
		path, token string
		want        int
	}{
		"no token":           {"/packages/" + vaultedID + "/recovery", "", http.StatusUnauthorized},
		"the lab token":      {"/packages/" + vaultedID + "/recovery", testLabToken, http.StatusUnauthorized},
		"another's package":  {"/packages/ffffffff-ffff-4fff-8fff-ffffffffffff/recovery", testToken, http.StatusNotFound},
		"an unknown package": {"/packages/11111111-2222-4333-8444-555555555555/recovery", testToken, http.StatusNotFound},
		"not a uuid":         {"/packages/nope/recovery", testToken, http.StatusBadRequest},
	} {
		if rec := call(h, http.MethodPost, tc.path, tc.token, ""); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, tc.want)
		}
	}
	if st.packages[0].Status != "vaulted" {
		t.Errorf("a refused caller started a recovery")
	}
}

// claimReadJob puts a read job in the lab's hands.
func claimReadJob(h http.Handler, st *fakeStore) {
	st.labQueue = append(st.labQueue, store.LabJob{ID: labJobID, Kind: "read", PackageID: labPackageID, StrandCount: 10})
	call(h, http.MethodPost, "/lab/jobs/claim", testLabToken, "")
}

func putReadsWith(h http.Handler, query, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/lab/jobs/"+labJobID+"/reads"+query, strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer "+testLabToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTheReadOfARecoveryCarriesItsRateAndSeed(t *testing.T) {
	h, st, objects := testServer()
	claimReadJob(h, st)

	rec := putReadsWith(h, "?error_rate=0.01&seed=42", ">strand_000001\nACGA\n")

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body)
	}
	if st.readInfo == nil || st.readInfo.ErrorRate != 0.01 || st.readInfo.Seed != 42 {
		t.Errorf("recorded read info = %+v, want rate 0.01 and seed 42", st.readInfo)
	}
	if string(objects.objects["reads/"+labJobID+".fasta"]) != ">strand_000001\nACGA\n" {
		t.Errorf("the read was not stored")
	}
}

func TestARecoveryReadWithoutItsRateAndSeedIsRefused(t *testing.T) {
	h, st, objects := testServer()
	claimReadJob(h, st)

	for name, query := range map[string]string{
		"nothing":         "",
		"no seed":         "?error_rate=0.01",
		"no rate":         "?seed=42",
		"rate above 1":    "?error_rate=1.5&seed=42",
		"negative rate":   "?error_rate=-0.1&seed=42",
		"rate not number": "?error_rate=one&seed=42",
		"negative seed":   "?error_rate=0.01&seed=-1",
		"seed too large":  "?error_rate=0.01&seed=4294967296",
	} {
		rec := putReadsWith(h, query, ">strand_000001\nACGA\n")
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
			t.Errorf("%s: status %d, want 400 bad_request", name, rec.Code)
		}
	}
	if st.readInfo != nil || len(objects.objects) != 0 {
		t.Errorf("a refused read was stored or recorded")
	}
}

func TestTheDesignIsNotHandedOutForAReadJob(t *testing.T) {
	h, st, _ := testServer()
	claimReadJob(h, st)
	st.designRefusal = store.ErrNotAWriteJob

	rec := call(h, http.MethodGet, "/lab/jobs/"+labJobID+"/design", testLabToken, "")

	if rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
		t.Errorf("status = %d, want 409 invalid_status: %s", rec.Code, rec.Body)
	}
}
