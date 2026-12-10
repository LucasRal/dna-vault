package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dna-vault/api/internal/store"
)

var restoredBytes = []byte("the encrypted bytes, exactly as they were uploaded")

// restoredPackage adds a package whose recovery succeeded, with its restored
// file waiting in the object store.
func restoredPackage(st *fakeStore, objects *fakeObjects) {
	st.packages = append(st.packages, store.Package{
		ID: vaultedID, Owner: "demo", FileName: "report.pdf.enc", Status: "restored",
		SHA256: sha256Hex(restoredBytes), SizeBytes: int64(len(restoredBytes)),
	})
	objects.objects["restored/rec-1.bin"] = restoredBytes
}

func TestDownloadDeliversTheExactBytes(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)

	rec := get(h, "/packages/"+vaultedID+"/download", testToken)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec.Body.String() != string(restoredBytes) {
		t.Errorf("body = %q, want the uploaded bytes", rec.Body)
	}
	// The browser can check what it received before decrypting it.
	if got := rec.Header().Get("X-Content-SHA256"); got != sha256Hex(restoredBytes) {
		t.Errorf("X-Content-SHA256 = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") || !strings.Contains(got, "report.pdf.enc") {
		t.Errorf("Content-Disposition = %q, want an attachment with the file name", got)
	}
	// Never kept by a cache between the server and the browser.
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestTheDownloadDeletesTheCopy(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)

	first := get(h, "/packages/"+vaultedID+"/download", testToken)

	if first.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", first.Code, first.Body)
	}
	if len(objects.objects) != 0 {
		t.Errorf("the object store still holds %d object(s) after the download", len(objects.objects))
	}
	if len(st.downloaded) != 1 || st.downloaded[0] != "rec-1" {
		t.Errorf("recorded deliveries = %v, want rec-1", st.downloaded)
	}
	// The package is back in the vault only; there is nothing to download twice.
	second := get(h, "/packages/"+vaultedID+"/download", testToken)
	if second.Code != http.StatusConflict || errorCode(t, second) != "invalid_status" {
		t.Errorf("second download: status = %d, want 409 invalid_status: %s", second.Code, second.Body)
	}
}

func TestDownloadIsRefusedUnlessThePackageIsRestored(t *testing.T) {
	for _, status := range []string{"uploaded", "awaiting_write", "written", "vaulted", "recovery_requested", "failed"} {
		t.Run(status, func(t *testing.T) {
			h, st, objects := testServer()
			st.packages = append(st.packages, store.Package{ID: vaultedID, Owner: "demo", Status: status})
			// Even if bytes were somehow lying around under the expected name.
			objects.objects["restored/rec-1.bin"] = restoredBytes

			rec := get(h, "/packages/"+vaultedID+"/download", testToken)

			if rec.Code != http.StatusConflict || errorCode(t, rec) != "invalid_status" {
				t.Fatalf("status = %d, want 409 invalid_status: %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), string(restoredBytes)) {
				t.Errorf("file content in a refusal")
			}
		})
	}
}

func TestACopyThatDoesNotMatchItsChecksumIsNotDelivered(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)
	// The stored copy changed after the worker checked it (a disk fault, a
	// bug): the last check before the bytes leave must catch it.
	objects.objects["restored/rec-1.bin"] = []byte("the encrypted bytes, with one byte that flipped since")

	rec := get(h, "/packages/"+vaultedID+"/download", testToken)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "flipped") {
		t.Errorf("corrupted bytes were sent: %s", rec.Body)
	}
	if len(st.downloaded) != 0 {
		t.Errorf("a delivery was recorded although nothing was delivered")
	}
}

func TestACopyPastItsTimeIsNotDelivered(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)
	st.restoreExpired = true

	rec := get(h, "/packages/"+vaultedID+"/download", testToken)

	if rec.Code != http.StatusGone || errorCode(t, rec) != "restore_gone" {
		t.Fatalf("status = %d, want 410 restore_gone: %s", rec.Code, rec.Body)
	}
}

func TestACopyAlreadyDeletedAnswersGone(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)
	delete(objects.objects, "restored/rec-1.bin")

	rec := get(h, "/packages/"+vaultedID+"/download", testToken)

	if rec.Code != http.StatusGone || errorCode(t, rec) != "restore_gone" {
		t.Fatalf("status = %d, want 410 restore_gone: %s", rec.Code, rec.Body)
	}
}

func TestDownloadIsTheCustomersOnly(t *testing.T) {
	h, st, objects := testServer()
	restoredPackage(st, objects)
	st.packages = append(st.packages, store.Package{ID: "ffffffff-ffff-4fff-8fff-ffffffffffff", Owner: "someone-else", Status: "restored"})

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"no token", "/packages/" + vaultedID + "/download", "", http.StatusUnauthorized},
		{"the lab's token", "/packages/" + vaultedID + "/download", testLabToken, http.StatusUnauthorized},
		{"someone else's package", "/packages/ffffffff-ffff-4fff-8fff-ffffffffffff/download", testToken, http.StatusNotFound},
		{"unknown package", "/packages/00000000-0000-4000-8000-000000000000/download", testToken, http.StatusNotFound},
		{"not a UUID", "/packages/abc/download", testToken, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := get(h, c.path, c.token)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d: %s", rec.Code, c.want, rec.Body)
			}
		})
	}
	if len(objects.objects) != 1 {
		t.Errorf("a refused download deleted the copy")
	}
}

func TestTheRecoveryRequestShowsTheReport(t *testing.T) {
	h, st, _ := testServer()
	rate, seed := 0.01, int64(42)
	finished := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	expires := finished.Add(time.Hour)
	st.packages = append(st.packages, store.Package{
		ID: vaultedID, Owner: "demo", Status: "restored",
		LatestRecovery: &store.Recovery{
			ID: "11111111-1111-4111-8111-111111111111", PackageID: vaultedID, Status: "restored",
			ErrorRate: &rate, ReadSeed: &seed, FinishedAt: &finished, ExpiresAt: &expires,
			Report: &store.DecodeReport{Blocks: 524, CorrectedBytes: 5120, FailedBlocks: 0},
		},
	})

	rec := get(h, "/packages/"+vaultedID, testToken)

	var body struct {
		LatestRecovery map[string]any `json:"latest_recovery"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	report, ok := body.LatestRecovery["report"].(map[string]any)
	if !ok {
		t.Fatalf("no report in %v", body.LatestRecovery)
	}
	if report["blocks"] != 524.0 || report["corrected_bytes"] != 5120.0 || report["failed_blocks"] != 0.0 {
		t.Errorf("report = %v", report)
	}
	if body.LatestRecovery["expires_at"] != "2026-12-14T11:00:00Z" {
		t.Errorf("expires_at = %v", body.LatestRecovery["expires_at"])
	}
	// Present and null: the file has not been downloaded.
	if value, present := body.LatestRecovery["downloaded_at"]; !present || value != nil {
		t.Errorf("downloaded_at = %v (present: %v), want null", value, present)
	}
}
