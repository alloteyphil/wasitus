package github

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
)

// Values of the change_type attribute. The vocabulary (deploy, release, merge,
// config, infra, docs, test) is shared with internal/correlate, which weighs
// changes by type; this collector emits every type except config.
const (
	changeDeploy  = "deploy"
	changeRelease = "release"
	changeMerge   = "merge"
	changeInfra   = "infra"
	changeDocs    = "docs"
	changeTest    = "test"
)

// stateUnknown is the deployment state used when a deployment has no status yet.
const stateUnknown = "unknown"

type user struct {
	Login string `json:"login"`
}

// login returns the user's login, or "" for a missing (deleted) user.
func (u *user) login() string {
	if u == nil {
		return ""
	}
	return clean(u.Login)
}

type pullRequest struct {
	Number         int        `json:"number"`
	Title          string     `json:"title"`
	HTMLURL        string     `json:"html_url"`
	UpdatedAt      time.Time  `json:"updated_at"`
	MergedAt       *time.Time `json:"merged_at"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
	User           *user      `json:"user"`
	Base           struct {
		Ref  string `json:"ref"`
		Repo *struct {
			DefaultBranch string `json:"default_branch"`
		} `json:"repo"`
	} `json:"base"`
}

type deployment struct {
	ID          int64     `json:"id"`
	SHA         string    `json:"sha"`
	Ref         string    `json:"ref"`
	Environment string    `json:"environment"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Transient   bool      `json:"transient_environment"`
}

type deploymentStatus struct {
	State     string    `json:"state"`
	LogURL    string    `json:"log_url"`
	TargetURL string    `json:"target_url"`
	CreatedAt time.Time `json:"created_at"`

	// started is when the rollout began (see latestStatus); zero if unknown.
	started time.Time
}

type release struct {
	ID          int64      `json:"id"`
	TagName     string     `json:"tag_name"`
	HTMLURL     string     `json:"html_url"`
	Draft       bool       `json:"draft"`
	CreatedAt   time.Time  `json:"created_at"`
	PublishedAt *time.Time `json:"published_at"`
	Author      *user      `json:"author"`
}

// pullEvents converts one page of closed pull requests into events for those
// merged inside w. done reports that the page reached pull requests last
// updated before w starts: the list is sorted by update time, newest first, and
// a merge always updates its pull request, so no later page can hold a merge
// inside w.
func pullEvents(repo, service string, body []byte, w event.Window, live Live) (events []event.Event, done bool, err error) {
	var prs []pullRequest
	if err := json.Unmarshal(body, &prs); err != nil {
		return nil, false, fmt.Errorf("decode pull requests: %w", err)
	}
	for _, pr := range prs {
		if pr.UpdatedAt.Before(w.From) {
			done = true
		}
		if pr.MergedAt == nil || !w.Contains(*pr.MergedAt) {
			continue // closed without merging, or merged outside the window
		}
		events = append(events, pr.event(repo, service, live))
	}
	return events, done, nil
}

func (pr pullRequest) event(repo, service string, live Live) event.Event {
	n := strconv.Itoa(pr.Number)
	head, notLive := "Merged PR #"+n, pr.notLive(live)
	if notLive != "" {
		head += " into " + clean(pr.Base.Ref)
	}
	return event.Event{
		ID:       "github:" + repo + ":pr:" + n,
		Time:     pr.MergedAt.UTC(),
		Kind:     event.KindChange,
		Source:   Source,
		Service:  service,
		Title:    joinTitle(head, clean(pr.Title)),
		Severity: event.SeverityInfo,
		Link:     webLink(pr.HTMLURL),
		Attrs: attrs(
			"repo", repo,
			"number", n,
			"author", pr.User.login(),
			"sha", clean(pr.MergeCommitSHA),
			"change_type", changeType(pr.Title),
			correlate.AttrNotLive, notLive,
		),
	}
}

// notLive says why the merge did not reach the main line, or "" when it did
// or when the response does not say which branch that is.
func (pr pullRequest) notLive(live Live) string {
	ref := clean(pr.Base.Ref)
	if ref == "" || pr.Base.Repo == nil || pr.Base.Repo.DefaultBranch == "" ||
		pr.Base.Ref == pr.Base.Repo.DefaultBranch || slices.Contains(live.Branches, pr.Base.Ref) {
		return ""
	}
	return "merged into " + ref + ", not " + clean(pr.Base.Repo.DefaultBranch)
}

// maxDeploymentWait is how long before the window a deployment may have been
// created and still be looked at: it can wait that long for an approval and
// start inside the window.
const maxDeploymentWait = 24 * time.Hour

// deploymentsIn returns the deployments on one page that may have started
// inside w: those created in it, and older ones updated since w began (a new
// status updates its deployment). done reports that the page reached
// deployments created more than maxDeploymentWait before w; the list is newest
// first, so later pages hold only older deployments.
func deploymentsIn(body []byte, w event.Window) (in []deployment, done bool, err error) {
	var all []deployment
	if err := json.Unmarshal(body, &all); err != nil {
		return nil, false, fmt.Errorf("decode deployments: %w", err)
	}
	for _, d := range all {
		if d.CreatedAt.Before(w.From.Add(-maxDeploymentWait)) {
			done = true
		}
		if w.Contains(d.CreatedAt) || d.CreatedAt.Before(w.From) && !d.UpdatedAt.Before(w.From) {
			in = append(in, d)
		}
	}
	return in, done, nil
}

// latestStatus decodes a deployment's statuses, newest first, and returns the
// first one, with started set to the time of the oldest in_progress status.
// That is when the new code may begin to run: approvals and queues come before
// it, and errors during a rollout come before the success status. A deployment
// with no statuses yet gets the zero status.
func latestStatus(body []byte) (deploymentStatus, error) {
	var statuses []deploymentStatus
	if err := json.Unmarshal(body, &statuses); err != nil {
		return deploymentStatus{}, fmt.Errorf("decode deployment statuses: %w", err)
	}
	if len(statuses) == 0 {
		return deploymentStatus{}, nil
	}
	latest := statuses[0]
	for _, s := range statuses {
		if strings.EqualFold(s.State, "in_progress") {
			latest.started = s.CreatedAt
		}
	}
	return latest, nil
}

// nonProduction are the words in an environment's name that mark it as not
// production when the config does not list the environments that count.
var nonProduction = map[string]bool{
	"staging": true, "stage": true, "stg": true, "dev": true, "development": true,
	"test": true, "testing": true, "qa": true, "uat": true, "sandbox": true,
	"preview": true, "review": true, "preprod": true, "preproduction": true,
	"nonprod": true, "nonproduction": true,
}

// nonProductionName reports whether an environment's name has a nonProduction
// word, also one written as two ("pre-prod", "non production").
func nonProductionName(env string) bool {
	words := strings.FieldsFunc(strings.ToLower(env), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		if nonProduction[w] || i > 0 && nonProduction[words[i-1]+w] {
			return true
		}
	}
	return false
}

// notLive says why a deployment did not reach production, or "" when it did
// or may have. A deployment in progress, with an unknown state, or that
// failed (see failed) may have.
func (d deployment) notLive(state string, live Live) string {
	env := clean(d.Environment)
	is := func(name string) bool { return strings.EqualFold(strings.TrimSpace(name), env) }
	switch {
	case len(live.Environments) > 0 && !slices.ContainsFunc(live.Environments, is),
		len(live.Environments) == 0 && (d.Transient || nonProductionName(env)):
		return "environment " + orUnknown(env)
	}
	switch strings.ToLower(state) {
	case "pending", "queued", "waiting":
		return "deployment state " + state
	}
	return ""
}

// failed returns the state of a deployment that failed, or "". GitHub does not
// say how far it got: the code may be live although a later step failed.
func failed(state string) string {
	switch s := strings.ToLower(state); s {
	case "failure", "error":
		return s
	}
	return ""
}

func (d deployment) event(repo, service string, s deploymentStatus, live Live) event.Event {
	id := strconv.FormatInt(d.ID, 10)
	ref, sha, env := clean(d.Ref), clean(d.SHA), clean(d.Environment)
	state := clean(s.State)
	if state == "" {
		state = stateUnknown
	}
	shown := ref
	if shown == "" {
		shown = shortSHA(sha)
	}
	link := webLink(s.LogURL)
	if link == "" {
		link = webLink(s.TargetURL)
	}
	notLive, failedState := d.notLive(state, live), ""
	if notLive == "" {
		failedState = failed(state)
	}
	at := d.CreatedAt
	if s.started.After(at) {
		at = s.started
	}
	return event.Event{
		ID:       "github:" + repo + ":deployment:" + id,
		Time:     at.UTC(),
		Kind:     event.KindChange,
		Source:   Source,
		Service:  service,
		Title:    fmt.Sprintf("Deployed %s to %s (%s)", orUnknown(shown), orUnknown(env), state),
		Severity: event.SeverityInfo,
		Link:     link,
		Attrs: attrs(
			"repo", repo,
			"change_type", changeDeploy,
			"environment", env,
			"ref", ref,
			"sha", sha,
			"state", state,
			correlate.AttrNotLive, notLive,
			correlate.AttrFailedDeploy, failedState,
		),
	}
}

// releaseEvents converts one page of releases into events for those published
// inside w; drafts are skipped. done reports that the page reached releases
// created before w starts. The list is sorted by creation time, newest first,
// so later pages hold only older releases. A release drafted before an earlier
// page and published inside w is the one case this can miss.
func releaseEvents(repo, service string, body []byte, w event.Window) (events []event.Event, done bool, err error) {
	var rels []release
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, false, fmt.Errorf("decode releases: %w", err)
	}
	for _, r := range rels {
		if r.CreatedAt.Before(w.From) {
			done = true
		}
		if r.Draft || r.PublishedAt == nil || !w.Contains(*r.PublishedAt) {
			continue
		}
		events = append(events, r.event(repo, service))
	}
	return events, done, nil
}

func (r release) event(repo, service string) event.Event {
	tag := clean(r.TagName)
	return event.Event{
		ID:       "github:" + repo + ":release:" + strconv.FormatInt(r.ID, 10),
		Time:     r.PublishedAt.UTC(),
		Kind:     event.KindChange,
		Source:   Source,
		Service:  service,
		Title:    "Released " + orUnknown(tag),
		Severity: event.SeverityInfo,
		Link:     webLink(r.HTMLURL),
		Attrs: attrs(
			"repo", repo,
			"change_type", changeRelease,
			"tag", tag,
			"author", r.Author.login(),
		),
	}
}

// changeType classifies a pull request by the conventional-commit type at the
// start of its title ("docs(readme)!: ..." has type docs). Titles without a
// recognised type are plain merges.
func changeType(title string) string {
	prefix, _, ok := strings.Cut(title, ":")
	if !ok {
		return changeMerge
	}
	prefix = strings.TrimSuffix(strings.TrimSpace(prefix), "!")
	if i := strings.IndexByte(prefix, '('); i >= 0 && strings.HasSuffix(prefix, ")") {
		prefix = prefix[:i]
	}
	switch strings.ToLower(prefix) {
	case "docs":
		return changeDocs
	case "test":
		return changeTest
	case "ci", "build":
		return changeInfra
	}
	return changeMerge
}

// clean makes outside text safe to show on one line: control characters
// (newlines, terminal escapes) become spaces and runs of space collapse.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// webLink returns s if it is an http or https URL, and "" otherwise, so a
// strange value from the API never becomes a link in a report.
func webLink(s string) string {
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return clean(s)
	}
	return ""
}

func joinTitle(head, rest string) string {
	if rest == "" {
		return head
	}
	return head + ": " + rest
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func shortSHA(sha string) string {
	if r := []rune(sha); len(r) > 7 {
		return string(r[:7])
	}
	return sha
}

// attrs builds an attribute map from key, value pairs, leaving out empty values.
func attrs(kv ...string) map[string]string {
	m := make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			m[kv[i]] = kv[i+1]
		}
	}
	return m
}
