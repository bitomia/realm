//go:build !otel

package otel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"
)

var warnDisabled sync.Once

func Enabled() bool {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		warnDisabled.Do(func() {
			slog.Warn("OpenTelemetry not supported")
		})
	}
	return false
}

func InitializeHTTP(context.Context, string, string) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, errors.New("OpenTelemetry not supported")
}

func SetErrorLogger(*slog.Logger, time.Duration) {}

func NewSlogHandler(string, slog.Leveler) slog.Handler {
	return slog.DiscardHandler
}

func NewHTTPHandler(handler http.Handler, _ string) http.Handler {
	return handler
}

func SetNodeName(string) {}
