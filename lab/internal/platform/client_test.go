package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// server starts a stand-in for the platform's API and returns a client for it.
// httptest.NewServer listens on a real local port, so the client code is
// tested with real HTTP.
func server(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(srv.URL, "lab-secret")
}

func TestClaimSendsTheTokenAndReadsTheJob(t *testing.T) {
	client := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/lab/jobs/claim" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer lab-secret" {
			t.Errorf("Authorization = %q, want the bearer token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"j1","kind":"write","package_id":"p1","strand_count":42,
			"created_at":"2026-12-14T09:00:00Z","claimed_at":"2026-12-14T09:00:05Z"}`)
	})

	job, found, err := client.Claim(context.Background())

	if err != nil || !found {
		t.Fatalf("Claim = found %v, err %v; want a job", found, err)
	}
	if job.ID != "j1" || job.Kind != "write" || job.PackageID != "p1" || job.StrandCount != 42 || job.ClaimedAt.IsZero() {
		t.Errorf("unexpected job: %+v", job)
	}
}

func TestClaimWithNothingWaiting(t *testing.T) {
	client := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	_, found, err := client.Claim(context.Background())

	if found || err != nil {
		t.Errorf("Claim = found %v, err %v; want no job and no error", found, err)
	}
}

func TestARefusalBecomesAnErrorWithThePlatformsWords(t *testing.T) {
	client := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"unauthorized","message":"A valid bearer token is required."}}`)
	})

	_, _, err := client.Claim(context.Background())

	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want a *platform.Error", err)
	}
	if apiErr.Status != 401 || apiErr.Code != "unauthorized" || apiErr.Message == "" {
		t.Errorf("unexpected error: %+v", apiErr)
	}
}

func TestDesignStreamsTheBody(t *testing.T) {
	client := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/lab/jobs/j1/design" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, ">strand_000001\nACGT\n")
	})

	body, err := client.Design(context.Background(), "j1")
	if err != nil {
		t.Fatalf("Design failed: %v", err)
	}
	defer body.Close()

	if got, _ := io.ReadAll(body); string(got) != ">strand_000001\nACGT\n" {
		t.Errorf("design = %q", got)
	}
}

func TestCompleteAndFailCallTheirEndpoints(t *testing.T) {
	var seen []string
	client := server(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(body))
		w.WriteHeader(http.StatusNoContent)
	})

	if err := client.Complete(context.Background(), "j1"); err != nil {
		t.Errorf("Complete failed: %v", err)
	}
	// The reason is sent as JSON; the quote in it must be escaped properly.
	if err := client.Fail(context.Background(), "j2", `Not "today".`); err != nil {
		t.Errorf("Fail failed: %v", err)
	}

	want := []string{
		"POST /lab/jobs/j1/complete ",
		`POST /lab/jobs/j2/fail {"reason":"Not \"today\"."}`,
	}
	if len(seen) != 2 || seen[0] != want[0] || seen[1] != want[1] {
		t.Errorf("requests = %q\nwant %q", seen, want)
	}
}

func TestAPlatformThatIsDownIsAnOrdinaryError(t *testing.T) {
	client := New("http://127.0.0.1:1", "lab-secret") // nothing listens on port 1

	_, _, err := client.Claim(context.Background())

	var apiErr *Error
	if err == nil || errors.As(err, &apiErr) {
		t.Errorf("err = %v, want a connection error, not a *platform.Error", err)
	}
}

func TestSendReadsPutsTheTextWithItsLength(t *testing.T) {
	const read = ">strand_000001\nACGT\n"
	client := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/lab/jobs/j1/reads" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("a write job's read-back carries a query: %q", r.URL.RawQuery)
		}
		if got := r.Header.Get("Content-Type"); got != "text/plain" {
			t.Errorf("Content-Type = %q, want text/plain", got)
		}
		// The length is announced up front, so the platform can refuse an
		// oversize read before receiving it.
		if r.ContentLength != int64(len(read)) {
			t.Errorf("Content-Length = %d, want %d", r.ContentLength, len(read))
		}
		if body, _ := io.ReadAll(r.Body); string(body) != read {
			t.Errorf("body = %q", body)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// io.NopCloser hides the reader's type: the client cannot guess the
	// length and must use the one it is given.
	err := client.SendReads(context.Background(), "j1", io.NopCloser(strings.NewReader(read)), int64(len(read)), nil)
	if err != nil {
		t.Errorf("SendReads failed: %v", err)
	}
}

func TestARecoveryReadCarriesItsRateAndSeed(t *testing.T) {
	client := server(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("error_rate") != "0.04" || query.Get("seed") != "42" {
			t.Errorf("query = %q, want error_rate=0.04 and seed=42", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	err := client.SendReads(context.Background(), "j1", strings.NewReader("ACGA"), 4, &ReadInfo{ErrorRate: 0.04, Seed: 42})
	if err != nil {
		t.Errorf("SendReads failed: %v", err)
	}
}
