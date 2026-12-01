package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func incidents(t *testing.T, base string) []spIncident {
	t.Helper()
	resp, err := http.Get(base + "/status/api/v2/incidents.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Incidents []spIncident `json:"incidents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body.Incidents
}

func switchMode(t *testing.T, base, mode string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, base+"/admin/mode", strings.NewReader(`{"mode":"`+mode+`"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("set mode %s: %v %v", mode, resp, err)
	}
	resp.Body.Close()
}

// The status page follows the mode like a real provider's: outage, slow and
// badcert are declared; a suspended account or a rate limit never is.
func TestStatusPage(t *testing.T) {
	srv, clock := start(t, testConfig(), ModeHealthy)
	if got := incidents(t, srv.URL); len(got) != 0 {
		t.Fatalf("healthy start has incidents: %+v", got)
	}

	t0 := clock.Now()
	switchMode(t, srv.URL, "outage")
	clock.Advance(5 * time.Minute)
	switchMode(t, srv.URL, "outage") // same mode again: nothing new
	switchMode(t, srv.URL, "suspended")
	clock.Advance(time.Minute)
	switchMode(t, srv.URL, "ratelimit")
	switchMode(t, srv.URL, "slow")
	clock.Advance(2 * time.Minute)
	switchMode(t, srv.URL, "healthy")

	got := incidents(t, srv.URL)
	if len(got) != 2 {
		t.Fatalf("incidents = %+v, want 2 (outage and slow only)", got)
	}
	slow, outage := got[0], got[1] // newest first
	if outage.Name != "Payments API unavailable" || outage.Impact != "major" || outage.Status != "resolved" ||
		!outage.StartedAt.Equal(t0) || outage.ResolvedAt == nil || !outage.ResolvedAt.Equal(t0.Add(5*time.Minute)) {
		t.Errorf("outage incident = %+v", outage)
	}
	if slow.Impact != "minor" || slow.Status != "resolved" || !slow.StartedAt.Equal(t0.Add(6*time.Minute)) ||
		slow.ResolvedAt == nil || !slow.ResolvedAt.Equal(t0.Add(8*time.Minute)) || slow.ID == outage.ID {
		t.Errorf("slow incident = %+v", slow)
	}
	if len(outage.Components) != 1 || outage.Components[0].Name != "Payments API" {
		t.Errorf("components = %+v", outage.Components)
	}
}

func TestStatusPageOpenIncidentAndCap(t *testing.T) {
	srv, _ := start(t, testConfig(), ModeHealthy)
	for range maxIncidents + 5 {
		switchMode(t, srv.URL, "badcert")
		switchMode(t, srv.URL, "healthy")
	}
	switchMode(t, srv.URL, "badcert")
	got := incidents(t, srv.URL)
	if len(got) != maxIncidents {
		t.Errorf("incidents = %d, want the newest %d", len(got), maxIncidents)
	}
	if got[0].Status != "investigating" || got[0].ResolvedAt != nil || got[0].Impact != "major" {
		t.Errorf("open incident = %+v", got[0])
	}
}
