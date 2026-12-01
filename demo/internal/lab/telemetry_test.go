package lab

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// With OTEL_EXPORTER_OTLP_METRICS_ENDPOINT set, a request to a Mux handler
// produces HTTP server metrics that reach the endpoint (Prometheus's OTLP
// receiver in the lab); without it, nothing is exported.
func TestSetupExportsServerMetrics(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var bodies int
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		bodies += len(b)
		mu.Unlock()
	}))
	defer collector.Close()

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", collector.URL+"/api/v1/otlp/v1/metrics")
	tel, err := Setup(context.Background(), "lab-test", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	mux := NewMux(tel)
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hi") })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hello", nil))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil { // flushes the periodic reader
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 || paths[0] != "/api/v1/otlp/v1/metrics" || bodies == 0 {
		t.Errorf("metrics posts = %v (%d bytes), want at least one to the OTLP metrics path", paths, bodies)
	}
}

func TestInstanceIDIsUniquePerCall(t *testing.T) {
	a, b := instanceID(), instanceID()
	if len(a) != 16 || a == b {
		t.Errorf("instanceID() = %q, %q; want two different 16-character ids", a, b)
	}
}

func TestSetupWithoutMetricsEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	tel, err := Setup(context.Background(), "lab-test", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if tel.Meter == nil {
		t.Fatal("Meter is nil; want a no-op provider")
	}
	if err := tel.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
