package render

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alloteyphil/wasitus/internal/event"
)

func slack(t *testing.T, tl Timeline) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Slack(&buf, tl); err != nil {
		t.Fatalf("Slack() error = %v", err)
	}
	return buf.String()
}

func wantText(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

// Text from a source must not alert a channel, add a link, or open a code
// block that swallows the lines after it.
func TestSlackTreatsTextAsText(t *testing.T) {
	evil := "<!channel> <https://evil.test|click> ```" + "\n> quote & more"
	tl := Timeline{
		Window:   event.Window{From: at(14, 3, 0), To: at(14, 4, 0)},
		Location: time.UTC,
		Events: []event.Event{
			{ID: "1", Time: at(14, 3, 1), Kind: event.Kind("change" + evil), Source: "github", Service: "svc" + evil,
				Title: evil, Link: "https://example.test/a|b>c<!here>?x=1&y=`2`"},
			{ID: "2", Time: at(14, 3, 2), Kind: event.KindExternal, Source: "changes-file" + evil,
				Title: "not a web link", Link: "javascript:alert(1)"},
		},
		ErrorGroups: []ErrorGroup{{Class: "code" + evil, Service: "svc" + evil, Signature: "sig" + evil, Count: 1, Share: 1}},
		Verdict:     &Verdict{Label: "UNKNOWN", Confidence: "low", Evidence: []string{evil}},
		Warnings:    []string{evil},
	}
	out := slack(t, tl)
	for _, bad := range []string{"<!", "<https://evil.test", "```", "\n>", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains live Slack syntax %q:\n%s", bad, out)
		}
	}
	wantText(t, out,
		"&lt;!channel&gt; &lt;https://evil.test|click&gt; ''' &gt; quote &amp; more",
		"<https://example.test/a%7Cb%3Ec%3C!here%3E?x=1&amp;y=%602%60|",
		"changes-file&lt;!channel&gt;",
		": not a web link\n",
	)
	// The one real link is ours.
	if n := strings.Count(out, "<"); n != 1 {
		t.Errorf("output has %d unescaped '<', want 1:\n%s", n, out)
	}
}

func TestSlackWithoutVerdictOrEvents(t *testing.T) {
	out := slack(t, Timeline{Window: event.Window{From: at(14, 3, 0), To: at(14, 4, 0)}, Lookback: time.Hour})
	want := "*Incident timeline*\n2026-11-14 03:00 to 2026-11-14 04:00 UTC, plus 60m lookback\n\nNo events in this window.\n"
	if out != want {
		t.Errorf("Slack(empty) = %q, want %q", out, want)
	}
}

// The groups shown agree with the class that decided the verdict, even when
// another class sorts first with equal counts (scenario S2).
func TestSlackShowsTheLeadingClassFirst(t *testing.T) {
	groups := []ErrorGroup{
		{Class: "code", Signature: "c1", Count: 10}, {Class: "code", Signature: "c2", Count: 10},
		{Class: "dependency", Signature: "d1", Count: 10}, {Class: "dependency", Signature: "d2", Count: 10},
		{Class: "dependency", Signature: "d3", Count: 10},
	}
	out := slack(t, Timeline{ErrorGroups: groups})
	wantText(t, out, "`d1`", "`d2`", "`d3`", "_2 of 5 error groups not shown_")
	if strings.Contains(out, "`c1`") {
		t.Errorf("a minor class is shown before the leading one:\n%s", out)
	}
	if groups[0].Signature != "c1" {
		t.Error("Slack reordered the caller's groups")
	}
}

// When a timeline is too long, the changes nearest the incident stay, and the
// message says how many events are missing.
func TestSlackKeepsRecentChangesWhenShortened(t *testing.T) {
	tl := Timeline{
		Window:   event.Window{From: at(14, 3, 0), To: at(14, 4, 0)},
		Location: time.UTC,
		Verdict:  &Verdict{Label: "OUR_SIDE / change", Confidence: "high"},
		Events:   []event.Event{{Time: at(14, 2, 55), Kind: event.KindChange, Source: "github", Title: "the deploy"}},
	}
	for i := range 200 {
		tl.Events = append(tl.Events, event.Event{Time: at(14, 3, 0).Add(time.Duration(i) * time.Second),
			Kind: event.KindSymptom, Source: "signoz", Title: fmt.Sprintf("symptom %03d", i)})
	}
	out := slack(t, tl)
	wantText(t, out, "the deploy", "symptom 199", "of 201 events not shown_")
	if strings.Contains(out, "symptom 000") {
		t.Error("the oldest symptom is kept while others are dropped")
	}
	if strings.Index(out, "the deploy") > strings.Index(out, "symptom 199") {
		t.Error("events are not in time order")
	}
}

// Whatever the input, the message stays within Slack's recommended length,
// never cuts an escape or a character in half, and keeps the verdict.
func TestSlackStaysWithinTheLimit(t *testing.T) {
	texts := map[string]string{
		"short":     "x",
		"long":      strings.Repeat("word ", 400),
		"escapes":   strings.Repeat("<&>", 400),
		"multibyte": strings.Repeat("é✓", 400),
		"control":   strings.Repeat("\x1b", 400),
	}
	for name, text := range texts {
		for _, n := range []int{0, 1, 5, 300} {
			t.Run(fmt.Sprintf("%s/%d", name, n), func(t *testing.T) {
				tl := Timeline{
					Window:   event.Window{From: at(14, 3, 0), To: at(14, 4, 0)},
					Location: time.UTC,
					Verdict:  &Verdict{Label: "EXTERNAL / dependency", Confidence: "medium"},
				}
				for range n {
					tl.Verdict.Evidence = append(tl.Verdict.Evidence, text)
					tl.Warnings = append(tl.Warnings, text)
					tl.ErrorGroups = append(tl.ErrorGroups, ErrorGroup{Class: "code", Service: text, Signature: text, Count: 1})
					tl.Events = append(tl.Events, event.Event{Time: at(14, 3, 5), Kind: event.KindChange, Service: text,
						Title: text, Link: "https://example.test/" + strings.ReplaceAll(text, " ", "")})
				}
				out := slack(t, tl)
				if got := utf8.RuneCountInString(out); got > slackMaxChars {
					t.Errorf("message has %d characters, want at most %d", got, slackMaxChars)
				}
				if !utf8.ValidString(out) {
					t.Error("message is not valid UTF-8")
				}
				if !strings.HasPrefix(out, "*EXTERNAL / dependency* (confidence: medium)\n") {
					t.Errorf("message does not start with the verdict:\n%.200s", out)
				}
				for i, r := range out {
					if rest := out[i:]; r == '&' && !strings.HasPrefix(rest, "&lt;") && !strings.HasPrefix(rest, "&gt;") && !strings.HasPrefix(rest, "&amp;") {
						t.Fatalf("a cut or bare escape at byte %d: %.10q", i, rest)
					}
				}
			})
		}
	}
}

func TestSlackReturnsWriteErrors(t *testing.T) {
	want := errors.New("disk full")
	if err := Slack(failingWriter{want}, Timeline{}); !errors.Is(err, want) {
		t.Errorf("Slack() error = %v, want %v", err, want)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
