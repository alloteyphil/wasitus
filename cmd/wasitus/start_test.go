package main

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// Tests for the incident start (ADR-0016). The window is 10:00–10:30 with a
// 60-minute lookback from 09:00, as in the OpenTelemetry Demo bench.

var (
	stWin  = event.Window{From: blameT0.Add(time.Hour), To: blameT0.Add(90 * time.Minute)}
	stFrom = blameT0 // lookback start, 09:00
)

func at(hhmm string) time.Time {
	t, err := time.Parse("15:04:05", hhmm)
	if err != nil {
		panic(err)
	}
	return time.Date(2026, 11, 26, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// every returns one sample of svc/msg every step in [from, to).
func every(svc, msg string, from, to time.Time, step time.Duration) []fingerprint.Sample {
	var out []fingerprint.Sample
	for t := from; t.Before(to); t = t.Add(step) {
		out = append(out, fingerprint.Sample{Time: t, Service: svc, HTTPStatus: 500, Message: msg})
	}
	return out
}

func alert(svc, state string, t time.Time) event.Event {
	return event.Event{
		ID: fmt.Sprintf("alert-%s-%s-%s", svc, state, t.Format("1504")), Time: t, Kind: event.KindSymptom,
		Source: "signoz", Service: svc, Title: "Alert " + strings.ToUpper(state),
		Attrs: map[string]string{"state": state, "rule_name": "error rate", "fingerprint": svc},
	}
}

// summary is the SigNoz error-span summary event: a symptom with no state.
func summary(svc string, t time.Time) event.Event {
	return event.Event{ID: "sum-" + svc, Time: t, Kind: event.KindSymptom, Source: "signoz", Service: svc,
		Title: "1 error span", Attrs: map[string]string{"signal": "traces"}}
}

// split puts samples in the window or the lookback.
func split(all []fingerprint.Sample) (window, lookback []fingerprint.Sample) {
	for _, s := range all {
		if s.Time.Before(stWin.From) {
			lookback = append(lookback, s)
		} else if !s.Time.After(stWin.To) {
			window = append(window, s)
		}
	}
	return window, lookback
}

func startRules(t *testing.T) *fingerprint.RuleSet {
	t.Helper()
	rs, err := fingerprint.LoadRules(nil, fingerprint.Options{InternalHosts: []string{"orders-service"}})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// model runs newStartModel the way analyzeIncident does, with the lookback's
// samples fetched.
func model(t *testing.T, all []fingerprint.Sample, events []event.Event) (startModel, fingerprint.Report) {
	t.Helper()
	window, lookback := split(all)
	rep := startRules(t).Group(window)
	return newStartModel(events, rep, window, &baselineSamples{From: stFrom, Samples: lookback}, stWin), rep
}

func concat(parts ...[]fingerprint.Sample) []fingerprint.Sample {
	var out []fingerprint.Sample
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// The bench's payment-unreachable run: a load generator fails calls to a
// service that is not running, all through the lookback and the window.
// The flag flip at 10:10 is followed by checkout errors. Before ADR-0016 the
// noise set the start at 10:00 and dropped the flip; now the noise is
// ongoing, the start is checkout's first error, and the flip is a candidate,
// capped at medium (rule 7).
func TestStartNoiseHidesTheFlagsService(t *testing.T) {
	noise := every("load-generator", "HTTPConnectionPool(host='agent', port=8010): Max retries exceeded", stFrom, stWin.To, 30*time.Second)
	checkout := every("checkout", "payment unreachable: connection refused", at("10:10:30"), at("10:20:00"), time.Minute)
	flip := blameChange("flag-on", "checkout", "deploy", at("10:10:00"))
	events := []event.Event{flip}

	sm, rep := model(t, concat(noise, checkout), events)
	if want := at("10:00:00"); !sm.Before.Equal(want) {
		t.Fatalf("Before = %v, want %v", sm.Before, want)
	}
	if want := at("10:10:30"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v", sm.Start, want)
	}
	if len(sm.Ongoing) != 1 || sm.Ongoing[0].Service != "load-generator" {
		t.Fatalf("Ongoing = %+v, want the load generator's group", sm.Ongoing)
	}
	cands := rankChanges(events, sm, time.Hour)
	if len(cands) == 0 || cands[0].Change.ID != "flag-on" {
		t.Fatalf("candidates = %+v, want flag-on", cands)
	}
	info := startEvidence(events, sm)
	if !info.Moved || len(info.MovedChanges) != 1 {
		t.Fatalf("startEvidence = %+v, want moved with flag-on", info)
	}
	v := verdict.Decide(verdict.Input{Errors: rep, Candidates: cands, FirstSymptom: sm.Start, Start: info}, verdict.DefaultConfig())
	if v.Side == verdict.SideOurSide && v.Confidence == verdict.ConfidenceHigh {
		t.Fatalf("verdict %s high: rule 7 caps a moved-start change at medium", v.Label())
	}
	joined := strings.Join(v.Evidence, "\n")
	if !strings.Contains(joined, "1 error group(s) were already happening through the lookback") {
		t.Errorf("evidence lacks the ongoing line:\n%s", joined)
	}
}

// The reviewer's late window: a bad deploy at 09:40 starts errors, the window
// opens at 10:00, and a rollback at 10:05 brings a new error. The deploy's
// errors are missing from the 09:00–09:40 slices, so they are not ongoing,
// the start stays at 10:00, and the rollback stays dropped.
func TestStartLateWindowKeepsTheRollbackDropped(t *testing.T) {
	deployErrs := every("orders-service", "panic: nil map", at("09:40:30"), stWin.To, 20*time.Second)
	rollbackErrs := every("orders-service", "rollback: migration mismatch", at("10:05:30"), at("10:15:00"), time.Minute)
	events := []event.Event{
		blameChange("deploy", "orders-service", "deploy", at("09:40:00")),
		blameChange("rollback", "orders-service", "rollback", at("10:05:00")),
	}
	sm, _ := model(t, concat(deployErrs, rollbackErrs), events)
	if len(sm.Ongoing) != 0 {
		t.Fatalf("Ongoing = %+v, want none (the deploy's errors began in the lookback)", sm.Ongoing)
	}
	// The deploy's first error inside the window, as before ADR-0016.
	if want := at("10:00:10"); !sm.Start.Equal(want) || !sm.Start.Equal(sm.Before) {
		t.Fatalf("Start = %v (before %v), want %v unchanged", sm.Start, sm.Before, want)
	}
	for _, c := range rankChanges(events, sm, time.Hour) {
		if c.Change.ID == "rollback" {
			t.Fatal("the rollback is a candidate")
		}
	}
}

// Rule 0: a resolved alert before the flip is the end of something, not the
// start, so the flip stays a candidate.
func TestStartResolvedAlertIsNotAStart(t *testing.T) {
	errs := every("payment", "charge failed: card declined by processor", at("10:12:00"), at("10:25:00"), 30*time.Second)
	events := []event.Event{
		alert("payment", "resolved", at("10:03:00")),
		blameChange("flag-on", "payment", "deploy", at("10:10:00")),
	}
	sm, _ := model(t, errs, events)
	if want := at("10:12:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (the resolved alert must not set it)", sm.Start, want)
	}
	if sm.Ignored != 1 {
		t.Errorf("Ignored = %d, want 1", sm.Ignored)
	}
	if c := rankChanges(events, sm, time.Hour); len(c) == 0 {
		t.Fatal("the flip is not a candidate")
	}
}

// The bench's catalog-lock-contention run: one product-catalog error inside
// the window, far under the share, also produced an error summary. Neither
// may set the start (rule 0, rule 3).
func TestStartOneErrorSummaryUnderTheShare(t *testing.T) {
	checkout := every("checkout", "context deadline exceeded", at("10:08:00"), at("10:28:00"), 10*time.Second)
	stray := []fingerprint.Sample{{Time: at("10:04:00"), Service: "product-catalog", HTTPStatus: 404, Message: "Product Not Found: LS4PSXUNUM"}}
	events := []event.Event{summary("product-catalog", at("10:04:00"))}
	sm, _ := model(t, concat(checkout, stray), events)
	if want := at("10:08:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (not the stray error at 10:04)", sm.Start, want)
	}
}

// Only symptom events that are not fired alerts, and no error over the
// share: rule 0 leaves nothing, and the start is the one before ADR-0016,
// not the window's start.
func TestStartOnlyIgnoredSymptomsKeepsTheOldStart(t *testing.T) {
	events := []event.Event{
		alert("payment", "resolved", at("10:06:00")),
		summary("checkout", at("10:09:00")),
	}
	sm := newStartModel(events, fingerprint.Report{}, nil, nil, stWin)
	if want := at("10:06:00"); !sm.Start.Equal(want) || !sm.Before.Equal(want) {
		t.Fatalf("Start, Before = %v, %v, want both %v", sm.Start, sm.Before, want)
	}
}

// An unattributed fired alert before a service's summary: before ADR-0016
// the empty-service target was dropped beside the service's, so the start
// was the summary's. Rule 0 leaves only the alert; the start must not move
// earlier to it.
func TestStartUnattributedAlertDoesNotMoveTheStartEarlier(t *testing.T) {
	events := []event.Event{
		alert("", "firing", at("10:02:00")),
		summary("checkout", at("10:07:00")),
	}
	sm := newStartModel(events, fingerprint.Report{}, nil, nil, stWin)
	if want := at("10:07:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (the start before ADR-0016)", sm.Start, want)
	}
}

// The PR #73 review's case: an unattributed fired alert at 10:01, an error
// summary for orders at 10:06 and a deploy to orders at 10:03. The start
// stays 10:06 as before, and the deploy must stay a candidate, ranked
// against orders: no target may be earlier than the start, or the deploy
// would be neither late nor ranked.
func TestStartTargetsNeverBeforeTheStart(t *testing.T) {
	deploy := blameChange("deploy", "orders-service", "deploy", at("10:03:00"))
	events := []event.Event{alert("", "firing", at("10:01:00")), summary("orders-service", at("10:06:00")), deploy}
	sm := newStartModel(events, fingerprint.Report{}, nil, nil, stWin)
	if want := at("10:06:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v", sm.Start, want)
	}
	if len(sm.Targets) != 1 || sm.Targets[0].Service != "orders-service" || !sm.Targets[0].Start.Equal(sm.Start) {
		t.Fatalf("Targets = %+v, want orders-service at the start", sm.Targets)
	}
	cands := rankChanges(events, sm, time.Hour)
	if len(cands) != 1 || cands[0].SameService != 1 {
		t.Fatalf("candidates = %+v, want the deploy, same service", cands)
	}
}

// An ongoing group that gets worse sets a start at the first 5-minute
// bucket where it more than doubles (rule 3).
func TestStartOngoingGroupThatRises(t *testing.T) {
	steady := every("cart", "redis timeout", stFrom, at("10:15:00"), time.Minute)
	worse := every("cart", "redis timeout", at("10:15:00"), stWin.To, 10*time.Second)
	sm, _ := model(t, concat(steady, worse), nil)
	if want := at("10:15:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (the bucket where it doubled)", sm.Start, want)
	}
	if len(sm.Ongoing) != 0 {
		t.Errorf("Ongoing = %+v, want none: a group that rises sets a start", sm.Ongoing)
	}
}

// Rule 2: an alert for the service still firing at the window's start means
// the incident is under way, so its errors are not background.
func TestStartFiringAlertMeansNotOngoing(t *testing.T) {
	errs := every("payment", "charge failed: timeout", stFrom, stWin.To, 30*time.Second)
	events := []event.Event{alert("payment", "firing", at("09:20:00"))}
	sm, _ := model(t, errs, events)
	if len(sm.Ongoing) != 0 || !sm.Start.Equal(stWin.From) {
		t.Fatalf("Ongoing = %d, Start = %v; want none ongoing and the window's start", len(sm.Ongoing), sm.Start)
	}
	// Resolved before the window: the errors are background again.
	events = append(events, alert("payment", "resolved", at("09:40:00")))
	if sm, _ := model(t, errs, events); len(sm.Ongoing) != 1 {
		t.Fatalf("after a resolve, Ongoing = %d, want 1", len(sm.Ongoing))
	}
}

// Rule 5: with the lookback's errors missing, or a lookback under 30
// minutes, nothing is ongoing and the start is rule 0's.
func TestStartOngoingTestOff(t *testing.T) {
	noise := every("load-generator", "agent unreachable", stFrom, stWin.To, 30*time.Second)
	window, lookback := split(noise)
	rep := startRules(t).Group(window)
	for name, base := range map[string]*baselineSamples{
		"not fetched": nil,
		"missing":     {From: stFrom, Samples: lookback, Missing: true},
		"short":       {From: stWin.From.Add(-20 * time.Minute), Samples: lookback},
	} {
		t.Run(name, func(t *testing.T) {
			sm := newStartModel(nil, rep, window, base, stWin)
			if len(sm.Ongoing) != 0 || !sm.Start.Equal(stWin.From) {
				t.Fatalf("Ongoing = %d, Start = %v; want none and the window's start", len(sm.Ongoing), sm.Start)
			}
		})
	}
}

// TestStartInvariants checks ADR-0016's invariants on generated incidents:
// the start is never earlier than the start before the ADR nor than rule 0's
// alone, and equals rule 0's when no group is ongoing. And ADR-0018's: the
// start and each service's target are never earlier than with each group
// starting at its first error.
func TestStartInvariants(t *testing.T) {
	rs := startRules(t)
	svcs := []string{"checkout", "payment", "load-generator", ""}
	msgs := []string{"timeout", "connection refused", "card declined"}
	states := []string{"firing", "resolved", "nodata", ""}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 0x57a7))
		var all []fingerprint.Sample
		for range 1 + r.IntN(4) {
			svc := svcs[r.IntN(3)]
			from := stFrom.Add(time.Duration(r.IntN(120)) * time.Minute / 2)
			to := from.Add(time.Duration(5+r.IntN(80)) * time.Minute)
			// Steps up to 10 minutes, so some groups never burst (ADR-0018).
			all = append(all, every(svc, msgs[r.IntN(len(msgs))], from, to, time.Duration(5+r.IntN(600))*time.Second)...)
		}
		var events []event.Event
		for i := range r.IntN(4) {
			e := alert(svcs[r.IntN(len(svcs))], states[r.IntN(len(states))], stFrom.Add(time.Duration(r.IntN(90))*time.Minute))
			e.ID = fmt.Sprintf("%s-%d", e.ID, i)
			if e.Attrs["state"] == "" {
				delete(e.Attrs, "state")
			}
			events = append(events, e)
		}
		window, lookback := split(all)
		rep := rs.Group(window)
		sm := newStartModel(events, rep, window, &baselineSamples{From: stFrom, Samples: lookback}, stWin)
		rule0 := newStartModel(events, rep, window, nil, stWin)
		ctx := fmt.Sprintf("seed %d: start %v, before %v, rule 0 %v, ongoing %d",
			seed, sm.Start.Format("15:04:05"), sm.Before.Format("15:04:05"), rule0.Start.Format("15:04:05"), len(sm.Ongoing))
		if sm.Start.Before(sm.Before) || sm.Start.Before(rule0.Start) {
			t.Fatalf("%s: start moved earlier", ctx)
		}
		if rule0.Start.Before(rule0.Before) {
			t.Fatalf("%s: rule 0 moved the start earlier", ctx)
		}
		if !sm.AnyOngoing && !sm.Start.Equal(rule0.Start) {
			t.Fatalf("%s: nothing ongoing, but the start is not rule 0's", ctx)
		}
		// ADR-0018 decision 4: never earlier than each group starting at its
		// first error, for the start and for each service's target.
		for name, pair := range map[string][2]startModel{
			"with lookback": {sm, buildStartModel(false, events, rep, window, &baselineSamples{From: stFrom, Samples: lookback}, stWin)},
			"rule 0":        {rule0, buildStartModel(false, events, rep, window, nil, stWin)},
		} {
			got, first := pair[0], pair[1]
			if got.Start.Before(first.Start) {
				t.Fatalf("%s, %s: start %v is earlier than the first-error start %v", ctx, name, got.Start, first.Start)
			}
			firstBy := make(map[string]time.Time)
			for _, tg := range first.Targets {
				firstBy[tg.Service] = tg.Start
			}
			for _, tg := range got.Targets {
				if f, ok := firstBy[tg.Service]; ok && tg.Start.Before(f) {
					t.Fatalf("%s, %s: target %+v is earlier than the first-error target %v", ctx, name, tg, f)
				}
			}
			if got.Start.Equal(first.Start) && (got.Burst || got.NoBurst != 0) {
				t.Fatalf("%s, %s: equal starts but the burst model was used", ctx, name)
			}
			if got.Burst != got.Start.After(first.Start) {
				t.Fatalf("%s, %s: Burst = %v, but start %v vs first-error %v", ctx, name, got.Burst, got.Start, first.Start)
			}
		}
		for _, m := range []startModel{sm, rule0} {
			if len(m.Targets) == 0 {
				t.Fatalf("%s: no targets", ctx)
			}
			for _, tg := range m.Targets {
				if tg.Start.Before(m.Start) {
					t.Fatalf("%s: target %+v is before the start %v", ctx, tg, m.Start)
				}
			}
		}
	}
}
