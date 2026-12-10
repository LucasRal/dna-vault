package objectstore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeS3 starts a stand-in for the object store that answers every request
// the same way, and returns a Store pointed at it. The real client code runs
// against it over real HTTP.
func fakeS3(t *testing.T, status int, body string) (*Store, *[]string) {
	t.Helper()
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if body != "" {
			w.Header().Set("Content-Type", "application/xml")
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	store := New(Settings{Endpoint: srv.URL, Region: "us-east-1", Bucket: "packages", AccessKey: "k", SecretKey: "s"})
	return store, &requests
}

const noSuchKey = `<?xml version="1.0" encoding="UTF-8"?>
<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`

func TestDeleteRemovesAnObject(t *testing.T) {
	store, requests := fakeS3(t, http.StatusNoContent, "")

	if err := store.Delete(context.Background(), "uploads/abc"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if len(*requests) != 1 || (*requests)[0] != "DELETE /packages/uploads/abc" {
		t.Errorf("requests = %v, want one DELETE of the object", *requests)
	}
}

func TestDeletingAMissingObjectSucceeds(t *testing.T) {
	// Stores differ: most answer 204 whether or not the object existed (the
	// test above), some answer 404 NoSuchKey. Either way, "make sure it is
	// gone" has been achieved, so neither is an error.
	store, _ := fakeS3(t, http.StatusNotFound, noSuchKey)

	if err := store.Delete(context.Background(), "uploads/already-gone"); err != nil {
		t.Errorf("Delete of a missing object failed: %v", err)
	}
}

func TestGettingAMissingObjectSaysNotFound(t *testing.T) {
	store, _ := fakeS3(t, http.StatusNotFound, noSuchKey)

	_, err := store.Get(context.Background(), "restored/already-gone.bin")

	// errors.Is looks through the wrapping for the sentinel.
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get of a missing object gave %v, want ErrNotFound", err)
	}
}

func TestGetReportsARealFailure(t *testing.T) {
	store, _ := fakeS3(t, http.StatusForbidden, `<Error><Code>AccessDenied</Code><Message>no</Message></Error>`)

	_, err := store.Get(context.Background(), "restored/x.bin")

	if err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get gave %v, want a failure that is not ErrNotFound", err)
	}
}

func TestDeleteReportsARealFailure(t *testing.T) {
	// "It is not there" and "I could not find out" are different answers.
	// Only the first one may be treated as success.
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusForbidden, `<Error><Code>AccessDenied</Code><Message>no</Message></Error>`},
		{http.StatusNotFound, `<Error><Code>NoSuchBucket</Code><Message>no bucket</Message></Error>`},
	} {
		store, _ := fakeS3(t, tc.status, tc.body)
		if err := store.Delete(context.Background(), "uploads/abc"); err == nil {
			t.Errorf("Delete succeeded on a %d answer", tc.status)
		}
	}
}
