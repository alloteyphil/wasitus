package render

import (
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alloteyphil/wasitus/internal/event"
)

// Limits for one Slack message (ADR-0025). Slack recommends at most 4,000
// characters and may split a longer text. They count characters as sent, so
// an escaped "&lt;" is four.
const (
	slackMaxChars     = 4000
	slackMaxEvidence  = 1700 // the verdict's reasons, all lines together
	slackMaxGroups    = 900
	slackMaxWarnings  = 500
	slackMaxLine      = 280 // one line's free text, before escaping
	slackMaxLink      = 500 // a longer URL is dropped, never cut
	slackShownGroups  = 3
	slackNoteReserved = 100 // room for a section's heading and "not shown" note
)

// Slack writes a short report in Slack's message format (mrkdwn), meant as
// the text of one message: the verdict and its reasons first, then the
// timeline, the largest error groups and the warnings. What does not fit is
// left out, and the report says how much. It only writes text; wasitus never
// posts anything.
func Slack(w io.Writer, t Timeline) error {
	t = redactTimeline(t)
	loc := t.Location
	if loc == nil {
		loc = time.UTC
	}
	from, to := t.Window.From.In(loc), t.Window.To.In(loc)

	var head strings.Builder
	if t.Verdict == nil {
		head.WriteString("*Incident timeline*\n")
	} else {
		fmt.Fprintf(&head, "*%s* (confidence: %s)\n", slackText(t.Verdict.Label), slackText(t.Verdict.Confidence))
	}
	fmt.Fprintf(&head, "%s to %s %s, plus %s lookback\n",
		from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"), slackText(loc.String()), shortDuration(t.Lookback))
	if t.Verdict != nil {
		head.WriteString(slackSection("", "reasons", slackBullets(t.Verdict.Evidence), slackMaxEvidence))
	}

	var groups []string
	for _, g := range slackTopGroups(t.ErrorGroups) {
		groups = append(groups, slackGroup(g))
	}
	tail := slackSectionOf("Error groups", "error groups", groups, len(t.ErrorGroups), slackMaxGroups) +
		slackSection("Warnings", "warnings", slackBullets(t.Warnings), slackMaxWarnings)

	// The timeline gets whatever room is left.
	room := slackMaxChars - utf8.RuneCountInString(head.String()) - utf8.RuneCountInString(tail)
	_, err := io.WriteString(w, head.String()+slackTimeline(t, timeLayout(t, from, to, loc), loc, room)+tail)
	return err
}

// slackTimeline lists the events that fit in room, in time order. When some
// must go, changes and external events stay before symptoms, and later ones
// before earlier ones: a deploy just before the incident is what readers need.
func slackTimeline(t Timeline, layout string, loc *time.Location, room int) string {
	if len(t.Events) == 0 {
		return "\nNo events in this window.\n"
	}
	lines := make([]string, len(t.Events))
	order := make([]int, len(t.Events))
	for i, e := range t.Events {
		lines[i] = slackEvent(e, layout, loc)
		order[i] = i
	}
	symptom := func(i int) bool { return t.Events[i].Kind == event.KindSymptom }
	sort.SliceStable(order, func(a, b int) bool {
		if symptom(order[a]) != symptom(order[b]) {
			return symptom(order[b])
		}
		return order[a] > order[b]
	})
	room -= slackNoteReserved
	var keep []int
	for _, i := range order {
		n := utf8.RuneCountInString(lines[i])
		if n > room {
			break
		}
		room -= n
		keep = append(keep, i)
	}
	sort.Ints(keep)
	kept := make([]string, len(keep))
	for k, i := range keep {
		kept[k] = lines[i]
	}
	return slackJoin("Timeline", "events", kept, len(lines))
}

func slackEvent(e event.Event, layout string, loc *time.Location) string {
	where := e.Service
	if oneLine(where) == "" {
		where = e.Source
	}
	title := slackText(e.Title)
	if link := strings.TrimSpace(e.Link); title != "" && isWebLink(link) {
		if u := slackURL(link); len(u) <= slackMaxLink {
			title = "<" + u + "|" + title + ">"
		}
	}
	return fmt.Sprintf("`%s` %s, %s: %s\n", e.Time.In(loc).Format(layout), slackText(string(e.Kind)), slackText(where), title)
}

// slackTopGroups picks the groups to show: those of the class with the most
// errors first, in their given order. By count alone, equal groups of a minor
// class could fill the list and seem to contradict the verdict above it.
func slackTopGroups(groups []ErrorGroup) []ErrorGroup {
	perClass := map[string]int{}
	for _, g := range groups {
		perClass[g.Class] += g.Count
	}
	top := slices.Clone(groups)
	sort.SliceStable(top, func(a, b int) bool { return perClass[top[a].Class] > perClass[top[b].Class] })
	return top[:min(len(top), slackShownGroups)]
}

func slackGroup(g ErrorGroup) string {
	s := fmt.Sprintf("• %.0f%% %s (%d)", math.Round(g.Share*100), slackText(g.Class), g.Count)
	if service := slackText(g.Service); service != "" {
		s += " in " + service
	}
	if sig := slackText(g.Signature); sig != "" {
		s += ": `" + sig + "`" // code: nothing inside is read as formatting
	}
	return s + "\n"
}

func slackBullets(texts []string) []string {
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = "• " + slackText(s) + "\n"
	}
	return out
}

func slackSection(heading, what string, lines []string, room int) string {
	return slackSectionOf(heading, what, lines, len(lines), room)
}

// slackSectionOf is a heading and the leading lines that fit in room, out of
// total lines.
func slackSectionOf(heading, what string, lines []string, total, room int) string {
	room -= slackNoteReserved
	n := 0
	for n < len(lines) {
		room -= utf8.RuneCountInString(lines[n])
		if room < 0 {
			break
		}
		n++
	}
	return slackJoin(heading, what, lines[:n], total)
}

func slackJoin(heading, what string, lines []string, total int) string {
	if total == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('\n')
	if heading != "" {
		fmt.Fprintf(&b, "*%s*\n", heading)
	}
	for _, l := range lines {
		b.WriteString(l)
	}
	if left := total - len(lines); left > 0 {
		fmt.Fprintf(&b, "_%d of %d %s not shown_\n", left, total, what)
	}
	return b.String()
}

// slackEscaper covers the three characters Slack documents. It is what keeps
// a title from adding a link or alerting people with <!channel>. Slack has no
// escape for * _ ~, so those can still show as bold, italic or struck text. A
// backtick could open a code block that swallows the lines after it, so it
// becomes an apostrophe.
var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "`", "'")

// slackText makes free text safe for one line of a message, cut to
// slackMaxLine characters before escaping so no escape is cut in half.
func slackText(s string) string {
	s = oneLine(s)
	if utf8.RuneCountInString(s) > slackMaxLine {
		s = strings.TrimSpace(string([]rune(s)[:slackMaxLine-1])) + "…"
	}
	return slackEscaper.Replace(s)
}

// slackURL makes a link safe inside <url|label>.
func slackURL(s string) string {
	return strings.NewReplacer("<", "%3C", ">", "%3E", "`", "%60", "&", "&amp;").Replace(mdEscapeURL(s))
}
