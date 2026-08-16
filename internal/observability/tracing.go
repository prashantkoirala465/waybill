// Package observability configures OpenTelemetry tracing. Off by default —
// creating spans against the SDK's global no-op TracerProvider (what's
// installed until ConfigureTracing runs) costs essentially nothing, so
// there's no harm in the handful of hand-placed spans elsewhere in this
// codebase always being there; whether they go anywhere is purely a
// deployment-time choice.
package observability

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// Tracer is shared across the codebase's hand-placed spans (event ingestion,
// delivery dispatch) — one Tracer per service is the idiomatic OTel pattern,
// not one per call site.
var Tracer = otel.Tracer("waybill")

// ConfigureTracing wires a global TracerProvider based on exporterKind:
//   - "" or "none": tracing stays off (the global no-op provider), the
//     default for local `go run` and CI.
//   - "stdout": pretty-printed spans to stdout — useful for verifying spans
//     are actually being created/nested/timed correctly without standing up
//     a collector.
//   - "otlp": real OTLP/HTTP export to otlpEndpoint, the production path.
//
// Returns a shutdown func the caller should defer-run so buffered spans
// flush on graceful exit; nil error and a no-op shutdown when tracing is off.
func ConfigureTracing(ctx context.Context, serviceName, exporterKind, otlpEndpoint string) (func(context.Context) error, error) {
	var exp sdktrace.SpanExporter
	var err error

	switch exporterKind {
	case "", "none":
		return func(context.Context) error { return nil }, nil
	case "stdout":
		exp, err = stdouttrace.New(stdouttrace.WithPrettyPrint())
	case "otlp":
		if otlpEndpoint == "" {
			return nil, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT is required when OTEL_EXPORTER=otlp")
		}
		exp, err = otlptracehttp.New(ctx, otlptracehttp.WithEndpoint(otlpEndpoint), otlptracehttp.WithInsecure())
	default:
		return nil, fmt.Errorf("unknown OTEL_EXPORTER %q (want \"\", \"stdout\", or \"otlp\")", exporterKind)
	}
	if err != nil {
		return nil, fmt.Errorf("build trace exporter: %w", err)
	}

	res, err := resource.New(ctx, resource.WithAttributes(semconv.ServiceName(serviceName)))
	if err != nil {
		return nil, fmt.Errorf("build resource: %w", err)
	}

	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)

	return tp.Shutdown, nil
}
