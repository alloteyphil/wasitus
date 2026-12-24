package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
	"github.com/alloteyphil/wasitus/internal/render"
)

// maxBundleSize bounds what replay reads: a week of traffic baseline for a
// few dozen services is a few MB.
const maxBundleSize = 256 << 20

// runReplay renders the timeline and verdict from an evidence bundle, with no
// network access and no config file (ADR-0017). Times are shown in UTC: the
// bundle does not record the run's timezone. The exit code follows the run
// that wrote the bundle: 3 when it recorded collection failures, or when the
// replayed analysis reports one.
func runReplay(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("wasitus replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	formatFlag := fs.String("format", string(render.FormatTable), "output format: table, markdown, json, or slack")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "wasitus replay: want one bundle file")
		return exitUsage
	}
	format, err := render.ParseFormat(*formatFlag)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus replay: --format: %v\n", err)
		return exitUsage
	}

	b, err := readBundle(fs.Arg(0))
	if err != nil {
		printLine(stderr, "wasitus replay: ", err.Error())
		return exitError
	}
	res, err := replayBundle(b)
	if err != nil {
		printLine(stderr, "wasitus replay: ", err.Error())
		return exitError
	}
	lookback, err := time.ParseDuration(b.Lookback) // Decode checked it
	if err != nil {
		printLine(stderr, "wasitus replay: ", err.Error())
		return exitError
	}

	// The bundle is redacted already; redacting the output again keeps
	// replay's output under the same rule as timeline's.
	redactor := redact.New()
	warnings := dedupeStrings(res.Warnings)
	err = render.Render(stdout, format, render.Timeline{
		Window:      event.Window{From: b.From, To: b.To},
		Lookback:    lookback,
		Location:    time.UTC,
		Events:      b.Events,
		ErrorGroups: res.ErrorGroups,
		Verdict:     res.Verdict,
		Warnings:    warnings,
		Redactor:    redactor,
	})
	if err != nil {
		fmt.Fprintf(stderr, "wasitus: write output: %v\n", err)
		return exitError
	}
	// Every line below can carry text from the bundle: redacted again (a
	// hand-edited bundle need not be) and made terminal-safe.
	for _, w := range warnings {
		printLine(stderr, "warning: ", redactor.String(w))
	}
	for _, f := range b.Failures {
		printLine(stderr, "warning: ", redactor.String(f))
	}
	for _, f := range res.Failures {
		printLine(stderr, "warning: ", redactor.String(f.Error()))
	}
	for _, n := range replayNotes(b, res) {
		printLine(stderr, "note: ", redactor.String(n))
	}
	if len(b.Failures) > 0 || len(res.Failures) > 0 {
		return exitPartial
	}
	return exitOK
}

// readBundle reads and decodes the bundle at path.
func readBundle(path string) (*bundle.Bundle, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBundleSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxBundleSize {
		return nil, fmt.Errorf("%s: larger than %d MB, not a bundle wasitus wrote", path, maxBundleSize>>20)
	}
	b, err := bundle.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}

// replayNotes compares the replayed verdict with the one the bundle
// records. They differ when the bundle's own write-time replay already
// differed (replay_matches: false), or when this build's rules or
// thresholds differ from those of the build that wrote it (ADR-0017
// decision 5).
func replayNotes(b *bundle.Bundle, res analysisResult) []string {
	var notes []string
	if b.ReplayMatches != nil && !*b.ReplayMatches {
		notes = append(notes, "the bundle records replay_matches: false: its redacted inputs did not give the run's verdict when it was written")
	}
	if b.Verdict == nil {
		return notes // no analysis ran: no verdict to compare
	}
	written := "wasitus " + b.Wasitus.Version
	if b.Wasitus.Commit != "" {
		written += " (" + b.Wasitus.Commit + ")"
	}
	if res.Decision == nil {
		return append(notes, fmt.Sprintf("the run gave %s (%s); replay gives no verdict", describe(*b.Verdict), written))
	}
	if got := summarize(*res.Decision); got != *b.Verdict {
		notes = append(notes, fmt.Sprintf("the run gave %s (%s); replaying with wasitus %s gives %s",
			describe(*b.Verdict), written, toolVersion(), describe(got)))
	}
	return notes
}
