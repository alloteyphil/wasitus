package render

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/golden"
)

var plus1 = time.FixedZone("Africa/Lagos", 60*60)

func at(day, h, m int) time.Time { return time.Date(2026, 11, day, h, m, 0, 0, time.UTC) }

func sampleEvents(day int) []event.Event {
	return []event.Event{
		{ID: "1", Time: at(day, 2, 31), Kind: event.KindChange, Source: "github", Service: "orders-service", Title: "Merged PR #12: refactor order validation"},
		{ID: "2", Time: at(day, 2, 47), Kind: event.KindChange, Source: "github", Service: "orders-service", Title: "Deploy orders-service v1.4.0"},
		{ID: "3", Time: at(day, 3, 5), Kind: event.KindExternal, Source: "changes-file", Title: "mockpay status page:\n\tdegraded   payments"},
		{ID: "4", Time: at(day, 3, 9), Kind: event.KindSymptom, Source: "signoz", Service: "wallet-service", Title: "Alert FIRED: High 5xx rate"},
	}
}

func render(t *testing.T, tl Timeline) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Table(&buf, tl); err != nil {
		t.Fatalf("Table() error = %v", err)
	}
	return buf.Bytes()
}

func TestTableSameDay(t *testing.T) {
	tl := Timeline{
		Window:   event.Window{From: at(14, 3, 0), To: at(14, 4, 0)},
		Lookback: time.Hour,
		Location: plus1,
		Events:   sampleEvents(14),
	}
	golden.Assert(t, "testdata/table_same_day.golden", render(t, tl))
}

func TestTableAcrossMidnight(t *testing.T) {
	tl := Timeline{
		Window:   event.Window{From: at(14, 0, 30), To: at(14, 4, 0)},
		Lookback: 2 * time.Hour, // reaches back to the previous day
		Location: time.UTC,
		Events:   append([]event.Event{{ID: "0", Time: at(13, 23, 10), Kind: event.KindChange, Source: "github", Title: "Late-night config change"}}, sampleEvents(14)...),
	}
	golden.Assert(t, "testdata/table_across_midnight.golden", render(t, tl))
}

// A provider incident open since days before the window keeps its date, in
// the table and in markdown, so it does not read as later than the window's
// events (review of PR #59).
func TestOldIncidentKeepsItsDate(t *testing.T) {
	tl := Timeline{
		Window:   event.Window{From: at(26, 9, 0), To: at(26, 9, 30)},
		Lookback: time.Hour,
		Location: time.UTC,
		Events: []event.Event{
			{ID: "1", Time: at(23, 10, 15), Kind: event.KindExternal, Source: "statuspage", Title: "mockpay status: Payments down (major)"},
			{ID: "2", Time: at(26, 9, 5), Kind: event.KindSymptom, Source: "signoz", Title: "errors"},
		},
	}
	golden.Assert(t, "testdata/table_old_incident.golden", render(t, tl))

	var md bytes.Buffer
	if err := Markdown(&md, tl); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| Nov 23 10:15 |", "| Nov 26 09:05 |"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
}

func TestTableEmpty(t *testing.T) {
	out := string(render(t, Timeline{Window: event.Window{From: at(14, 3, 0), To: at(14, 4, 0)}, Lookback: time.Hour}))
	if !strings.Contains(out, "No events in this window.") || !strings.Contains(out, "UTC") {
		t.Errorf("empty table = %q", out)
	}
}

func TestShortDuration(t *testing.T) {
	cases := map[time.Duration]string{
		time.Hour:        "60m",
		90 * time.Minute: "90m",
		2 * time.Hour:    "2h",
		90 * time.Second: "1m30s",
	}
	for d, want := range cases {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

// Bidirectional overrides, built from code points so the source shows them.
var rlo, pdf = string(rune(0x202e)), string(rune(0x202c))

func TestSafeText(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"plain text, tabs\tstay", "plain text, tabs\tstay"},
		{"\x1b]0;PWNED\x07\x1b[2J\x1b[31mred", `\x1b]0;PWNED\x07\x1b[2J\x1b[31mred`},
		{"line\rover\nnext", `line\x0dover\x0anext`},
		{"del\x7f c1\u009b31m", `del\x7f c1\x9b31m`},
		{"bidi " + rlo + "evil" + pdf, `bidi \` + "u202eevil" + `\` + "u202c"},
		{"lone \x9b byte", `lone \x9b byte`},
		{"café ✓ [email]", "café ✓ [email]"},
	} {
		if got := SafeText(tt.in); got != tt.want {
			t.Errorf("SafeText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// Text from a source or a bundle cannot drive the terminal through the
// table, Markdown or Slack output.
func TestRenderEscapesControlCharacters(t *testing.T) {
	evil := "\x1b]0;PWNED\x07\x1b[2J\u009b31m" + rlo
	tl := Timeline{
		Window: event.Window{From: at(14, 3, 0), To: at(14, 4, 0)},
		Events: []event.Event{{ID: "1", Time: at(14, 3, 5), Kind: event.KindChange, Source: "src" + evil,
			Service: "svc" + evil, Title: "title" + evil, Link: "https://x.test/" + evil}},
		ErrorGroups: []ErrorGroup{{Class: "code" + evil, Service: "svc" + evil, Signature: "sig" + evil, Count: 1, Share: 1}},
		Verdict:     &Verdict{Label: "OUR_SIDE" + evil, Confidence: "high" + evil, Evidence: []string{"ev" + evil}},
		Warnings:    []string{"warn" + evil},
	}
	for _, f := range []Format{FormatTable, FormatMarkdown, FormatSlack} {
		var buf bytes.Buffer
		if err := Render(&buf, f, tl); err != nil {
			t.Fatal(err)
		}
		if out := buf.String(); strings.ContainsFunc(out, func(r rune) bool { return unsafeRune(r) && r != '\n' }) {
			t.Errorf("%s output keeps a control character:\n%q", f, out)
		}
	}
}
