package collector

import (
	"context"
	"testing"

	"github.com/alloteyphil/wasitus/internal/event"
)

type errorFake struct{}

func (errorFake) Name() string { return "fake" }
func (errorFake) ErrorSamples(context.Context, event.Window) ([]ErrorSample, []string, error) {
	return nil, nil, nil
}

// logsFake is an errorFake that marks its samples as logs only.
type logsFake struct{ errorFake }

func (logsFake) ErrorsAreLogsOnly() {}

func TestLogsOnly(t *testing.T) {
	for _, tt := range []struct {
		name string
		src  ErrorSource
		want bool
	}{
		{"no source", nil, false},
		{"spans and logs", errorFake{}, false},
		{"logs only", logsFake{}, true},
	} {
		if got := LogsOnly(tt.src); got != tt.want {
			t.Errorf("%s: LogsOnly = %v, want %v", tt.name, got, tt.want)
		}
	}
}
