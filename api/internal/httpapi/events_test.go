package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"dna-vault/api/internal/store"
)

func TestEventsListsWhatHappenedToAPackageInOrder(t *testing.T) {
	h, st, _ := testServer()
	const id = "44444444-4444-4444-8444-444444444444"
	st.packages = append(st.packages, store.Package{ID: id, Owner: "demo", Status: "encoded"})
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	st.events = map[string][]store.Event{id: {
		{ID: 1, Actor: "customer:demo", Action: "package.uploaded", Detail: json.RawMessage(`{"size_bytes":5000}`), CreatedAt: at},
		{ID: 2, Actor: "worker", Action: "package.encoded", Detail: json.RawMessage(`{"strand_count":120}`), CreatedAt: at.Add(time.Second)},
	}}

	rec := get(h, "/packages/"+id+"/events", testToken)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body struct {
		Events []struct {
			ID        int64          `json:"id"`
			Actor     string         `json:"actor"`
			Action    string         `json:"action"`
			Detail    map[string]any `json:"detail"`
			CreatedAt time.Time      `json:"created_at"`
		} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not JSON: %v: %s", err, rec.Body)
	}
	if len(body.Events) != 2 {
		t.Fatalf("%d events, want 2: %s", len(body.Events), rec.Body)
	}
	first, second := body.Events[0], body.Events[1]
	if first.Action != "package.uploaded" || first.Actor != "customer:demo" || !first.CreatedAt.Equal(at) {
		t.Errorf("first event = %+v", first)
	}
	if second.Action != "package.encoded" || second.Detail["strand_count"] != float64(120) {
		t.Errorf("second event = %+v", second)
	}
}

func TestEventsOfAPackageWithoutAnyIsAnEmptyListNotNull(t *testing.T) {
	h, st, _ := testServer()
	const id = "44444444-4444-4444-8444-444444444444"
	st.packages = append(st.packages, store.Package{ID: id, Owner: "demo", Status: "uploaded"})

	rec := get(h, "/packages/"+id+"/events", testToken)

	if rec.Code != http.StatusOK || rec.Body.String() != `{"events":[]}` {
		t.Errorf("status %d, body %s; want 200 and an empty list", rec.Code, rec.Body)
	}
}

func TestEventsNeedTheTokenAndAKnownPackage(t *testing.T) {
	h, st, _ := testServer()
	const id = "44444444-4444-4444-8444-444444444444"
	st.packages = append(st.packages, store.Package{ID: id, Owner: "someone-else", Status: "uploaded"})

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"no token", "/packages/" + id + "/events", "", http.StatusUnauthorized},
		{"not a UUID", "/packages/nope/events", testToken, http.StatusBadRequest},
		{"unknown package", "/packages/55555555-5555-4555-8555-555555555555/events", testToken, http.StatusNotFound},
		// Another owner's package answers exactly like one that does not exist.
		{"another owner's package", "/packages/" + id + "/events", testToken, http.StatusNotFound},
	}
	for _, c := range cases {
		if rec := get(h, c.path, c.token); rec.Code != c.want {
			t.Errorf("%s: status = %d, want %d", c.name, rec.Code, c.want)
		}
	}
}
