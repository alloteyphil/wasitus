package main

import (
	"slices"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/event"
)

func TestCollectInternalHosts(t *testing.T) {
	cfg := &config.Config{
		Services:      map[string]string{"a/b": "orders-service"},
		InternalHosts: []string{" billing-db ", ".corp.example", ""},
	}
	events := []event.Event{
		{Kind: event.KindChange, Service: "wallet-service"},
		{Kind: event.KindExternal, Service: "mockpay"},  // external notes never make a host ours
		{Kind: event.KindChange, Service: ".evil.test"}, // event data may not add a domain
	}
	samples := []collector.ErrorSample{{Service: "storefront"}}

	got := collectInternalHosts(newAnalysisConfig(cfg).InternalHosts, events, samples, nil, nil)
	for _, want := range []string{"billing-db", ".corp.example", "orders-service", "wallet-service", "storefront", "localhost"} {
		if !slices.Contains(got, want) {
			t.Errorf("hosts %v missing %q", got, want)
		}
	}
	for _, bad := range []string{"mockpay", ".evil.test", ""} {
		if slices.Contains(got, bad) {
			t.Errorf("hosts %v contain %q", got, bad)
		}
	}

	// A replay passes the run's final list as the configured hosts
	// (ADR-0017); with the same data it must give the same set.
	if again := collectInternalHosts(got, events, samples, nil, nil); !slices.Equal(again, got) {
		t.Errorf("replayed hosts %v, want %v", again, got)
	}
}

func TestNewAnalysisConfig(t *testing.T) {
	cfg := &config.Config{
		Lookback:      30 * time.Minute,
		Services:      map[string]string{"a/b": " orders-service ", "a/c": ".bad", "a/d": " "},
		InternalHosts: []string{" billing-db ", ".corp.example", ""},
	}
	ac := newAnalysisConfig(cfg)
	if ac.Lookback != 30*time.Minute {
		t.Errorf("lookback %v, want 30m", ac.Lookback)
	}
	slices.Sort(ac.InternalHosts)
	if want := []string{".corp.example", "billing-db", "orders-service"}; !slices.Equal(ac.InternalHosts, want) {
		t.Errorf("internal hosts %q, want %q", ac.InternalHosts, want)
	}
}
