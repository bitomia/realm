//go:build !otel

package otel

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestDisabledWarnsOnceWhenEndpointSet(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		warnDisabled = sync.Once{}
	})

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector:4318")
	for range 2 {
		if Enabled() {
			t.Fatal("expected OpenTelemetry to be disabled without the otel build tag")
		}
	}
	if n := strings.Count(buf.String(), "built without OpenTelemetry"); n != 1 {
		t.Fatalf("expected one warning, got %d: %s", n, buf.String())
	}

	if _, err := InitializeHTTP(context.Background(), "agent", "id"); err == nil {
		t.Fatal("expected InitializeHTTP to fail without the otel build tag")
	}
}
