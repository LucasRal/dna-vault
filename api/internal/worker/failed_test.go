package worker

import (
	"context"
	"reflect"
	"testing"
	"time"

	"dna-vault/api/internal/store"
)

// A package that failed verification and still has its three objects.
func failedPackage() store.FailedPackage {
	return store.FailedPackage{PackageID: "pkg-9", Keys: []string{"uploads/pkg-9", "designs/pkg-9.fasta", "reads/job-9.fasta"}}
}

func newSweepWorker(t *testing.T) (*Worker, *fakeJobs, *fakeObjects, *[]string) {
	t.Helper()
	w, jobs, objects, _, events := newDecodeWorker(t)
	jobs.queue = nil
	w.FailedRetention = 24 * time.Hour
	jobs.failedDue = []store.FailedPackage{failedPackage()}
	objects.objects = map[string][]byte{
		"uploads/pkg-9": []byte("u"), "designs/pkg-9.fasta": []byte("d"), "reads/job-9.fasta": []byte("r"),
		"uploads/pkg-live": []byte("someone else's upload"),
	}
	return w, jobs, objects, events
}

func TestFailedPackagesAreCleanedUpAfterTheirRetention(t *testing.T) {
	w, jobs, objects, events := newSweepWorker(t)

	w.tick(context.Background())

	// The worker asks with ITS retention: the database decides what is due.
	if jobs.askedRetention != 24*time.Hour {
		t.Errorf("asked with a retention of %v, want 24h", jobs.askedRetention)
	}
	if got := objects.objectsSnapshot(); !reflect.DeepEqual(got, []string{"uploads/pkg-live"}) {
		t.Errorf("objects left = %v, want only the live package's upload", got)
	}
	// Every delete confirmed first, the record after.
	want := []string{"deleted uploads/pkg-9", "deleted designs/pkg-9.fasta", "deleted reads/job-9.fasta", "purged pkg-9"}
	if !reflect.DeepEqual(*events, want) {
		t.Errorf("order of events:\n got %v\nwant %v", *events, want)
	}
}

func TestAnObjectAlreadyGoneDoesNotStopTheCleanUp(t *testing.T) {
	w, _, objects, events := newSweepWorker(t)
	delete(objects.objects, "designs/pkg-9.fasta")

	w.tick(context.Background())

	if len(*events) == 0 || (*events)[len(*events)-1] != "purged pkg-9" {
		t.Errorf("events = %v, want the purge recorded", *events)
	}
}

func TestACleanUpThatCouldNotDeleteEverythingIsNotRecorded(t *testing.T) {
	w, _, objects, events := newSweepWorker(t)
	objects.failDelete = 2 // the second delete fails

	w.tick(context.Background())

	for _, event := range *events {
		if event == "purged pkg-9" {
			t.Errorf("the purge was recorded although a delete failed: %v", *events)
		}
	}
	// The next tick starts again from the list, and deleting twice is harmless.
	objects.failDelete = 0
	w.tick(context.Background())
	if (*events)[len(*events)-1] != "purged pkg-9" {
		t.Errorf("the retry did not finish: %v", *events)
	}
}
