package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// AccessDenied is account class, but it usually follows our own permissions
// change. These cases used to give EXTERNAL / account (high) even right after
// we changed an IAM policy.
func TestAccessDenied(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	denied := fingerprint.Sample{
		Time: t0, Service: "orders-service", HTTPStatus: 500,
		Message: "operation error S3: GetObject, api error AccessDenied: Access Denied",
	}
	suspended := fingerprint.Sample{
		Time: t0, Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 402,
		Message: "HTTP 402 AccountSuspended",
	}
	iamChange := correlate.Rank(
		correlate.Symptom{Start: t0, Service: "orders-service"},
		[]event.Event{{
			ID: "iam-policy", Time: t0.Add(-5 * time.Minute), Kind: event.KindChange,
			Source: "github", Service: "orders-service", Title: "infra: tighten orders S3 policy",
			Attrs: map[string]string{correlate.AttrChangeType: "infra"},
		}},
		correlate.DefaultWeights(),
	)

	t.Run("with a recent change: blame the change", func(t *testing.T) {
		got := Decide(Input{Errors: rs.Group(repeatSamples(30, denied)), Candidates: iamChange}, cfg)
		if got.Side != SideOurSide || got.Cause != CauseChange || got.Confidence != ConfidenceMedium {
			t.Fatalf("got %s (%s), want OUR_SIDE / change (medium)\nevidence: %v", got.Label(), got.Confidence, got.Evidence)
		}
		if got.Change == nil || got.Change.Change.ID != "iam-policy" {
			t.Errorf("blamed %+v, want iam-policy", got.Change)
		}
		if !strings.Contains(strings.Join(got.Evidence, "\n"), "AccessDenied, which usually follows a change") {
			t.Errorf("evidence does not explain why: %v", got.Evidence)
		}
	})

	t.Run("without a change: external, at most medium", func(t *testing.T) {
		got := Decide(Input{Errors: rs.Group(repeatSamples(30, denied))}, cfg)
		if got.Side != SideExternal || got.Cause != CauseAccount || got.Confidence != ConfidenceMedium {
			t.Fatalf("got %s (%s), want EXTERNAL / account (medium)", got.Label(), got.Confidence)
		}
		if !strings.Contains(strings.Join(got.Evidence, "\n"), "can also mean our own permissions") {
			t.Errorf("evidence does not flag the doubt: %v", got.Evidence)
		}
	})

	t.Run("a suspended account still wins over a recent change", func(t *testing.T) {
		ss := append(repeatSamples(25, suspended), repeatSamples(5, denied)...)
		got := Decide(Input{Errors: rs.Group(ss), Candidates: iamChange}, cfg)
		if got.Side != SideExternal || got.Cause != CauseAccount || got.Confidence != ConfidenceHigh {
			t.Fatalf("got %s (%s), want EXTERNAL / account (high)", got.Label(), got.Confidence)
		}
	})
}

func TestMostlyAccessDenied(t *testing.T) {
	g := func(class fingerprint.Class, rule string, n int) fingerprint.Group {
		return fingerprint.Group{Class: class, RuleID: rule, Count: n}
	}
	tests := []struct {
		name   string
		groups []fingerprint.Group
		want   bool
	}{
		{"no account errors", []fingerprint.Group{g(fingerprint.ClassCode, "x", 9)}, false},
		{"all denied", []fingerprint.Group{g(fingerprint.ClassAccount, fingerprint.RuleAccessDenied, 3)}, true},
		{"half denied", []fingerprint.Group{g(fingerprint.ClassAccount, fingerprint.RuleAccessDenied, 2), g(fingerprint.ClassAccount, "account-suspended", 2)}, true},
		{"mostly suspended", []fingerprint.Group{g(fingerprint.ClassAccount, fingerprint.RuleAccessDenied, 1), g(fingerprint.ClassAccount, "account-suspended", 4)}, false},
		{"code groups do not count", []fingerprint.Group{g(fingerprint.ClassAccount, fingerprint.RuleAccessDenied, 1), g(fingerprint.ClassCode, fingerprint.RuleAccessDenied, 9), g(fingerprint.ClassAccount, "account-suspended", 2)}, false},
	}
	for _, tt := range tests {
		if got := mostlyAccessDenied(tt.groups); got != tt.want {
			t.Errorf("%s: mostlyAccessDenied() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestUnconfirmedSurgeBlamesNoChange: when only the unread error mix before
// the window keeps the surge rule from deciding, neither rule that blames a
// change may do so. With the mix read, or the error rate up, they still do.
func TestUnconfirmedSurgeBlamesNoChange(t *testing.T) {
	rs := labRules(t)
	change := correlate.Rank(
		correlate.Symptom{Start: t0, Service: "orders-service"},
		[]event.Event{{
			ID: "deploy", Time: t0.Add(-2 * time.Minute), Kind: event.KindChange, Source: "github",
			Service: "orders-service", Title: "Deployed main", Attrs: map[string]string{correlate.AttrChangeType: "deploy"},
		}},
		correlate.DefaultWeights(),
	)
	for name, msg := range map[string]string{"code": "boom", "AccessDenied": "api error AccessDenied: Access Denied"} {
		errs := rs.Group(repeatSamples(30, fingerprint.Sample{Time: t0, Service: "orders-service", HTTPStatus: 500, Message: msg}))
		for _, tt := range []struct {
			name    string
			missing bool
			rise    float64
			want    Side
		}{
			{"mix not read", true, 0, SideUnknown},
			{"mix read", false, 0, SideOurSide},
			{"mix not read, error rate up", true, 0.2, SideOurSide},
		} {
			tr := makeTrafficResult(t, 10)
			tr.WindowErrorRate = tr.BaselineErrorRate + tt.rise
			got := Decide(Input{Errors: errs, Candidates: change, Traffic: tr, Missing: Missing{BaselineErrors: tt.missing}}, DefaultConfig())
			if got.Side != tt.want {
				t.Errorf("%s, %s: got %s, want %s\nevidence: %v", name, tt.name, got.Label(), tt.want, got.Evidence)
			}
			if said := strings.Contains(strings.Join(got.Evidence, "\n"), unconfirmedSurgeLine); said != (tt.want == SideUnknown) {
				t.Errorf("%s, %s: reason given = %v, evidence %v", name, tt.name, said, got.Evidence)
			}
		}
	}
}
