package telemetry

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/XSAM/otelsql"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const healthPath = "/health"

// Enabled reports whether the in-process OpenTelemetry SDK was explicitly enabled.
// The default and every value other than "true" are disabled.
func Enabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("USE_OTEL")), "true")
}

// Init starts the OTLP/HTTP trace and metric exporters only when explicitly enabled.
// A telemetry failure never prevents the application from starting.
func Init() {
	if !Enabled() {
		return
	}

	if err := start(context.Background()); err != nil {
		log.Printf("telemetry: init failed, running without it: %v", err)
	}
}

func start(ctx context.Context) error {
	traceExporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return err
	}

	metricExporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return err
	}

	res, err := resource.New(ctx, resource.WithFromEnv(), resource.WithTelemetrySDK())
	if err != nil {
		return err
	}

	traceProvider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(traceExporter),
	)
	metricProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter, sdkmetric.WithInterval(10*time.Second))),
	)

	otel.SetTracerProvider(traceProvider)
	otel.SetMeterProvider(metricProvider)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	if err := runtime.Start(runtime.WithMeterProvider(metricProvider)); err != nil {
		log.Printf("telemetry: runtime metrics: %v", err)
	}

	return nil
}

// Handler returns the original handler unchanged while telemetry is disabled.
func Handler(handler http.Handler) http.Handler {
	if !Enabled() {
		return handler
	}

	withRoute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.Pattern != "" {
			trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("http.route", r.Pattern))
		}
	})

	return otelhttp.NewHandler(withRoute, "http_server",
		otelhttp.WithPropagators(propagation.TraceContext{}),
		otelhttp.WithSpanNameFormatter(spanName),
		otelhttp.WithFilter(func(r *http.Request) bool { return r.URL.Path != healthPath }),
	)
}

func spanName(_ string, r *http.Request) string {
	if r.Pattern == "" {
		return r.Method
	}
	return r.Method + " " + r.Pattern
}

// SQLOpen has sql.Open's signature and uses the original driver unchanged while disabled.
func SQLOpen(driverName, dsn string) (*sql.DB, error) {
	if !Enabled() {
		return sql.Open(driverName, dsn)
	}

	options := sqlOptions()
	db, err := otelsql.Open(driverName, dsn, options...)
	if err != nil {
		return nil, err
	}

	if _, err := otelsql.RegisterDBStatsMetrics(db, options...); err != nil {
		log.Printf("telemetry: database pool metrics: %v", err)
	}

	return db, nil
}

func sqlOptions() []otelsql.Option {
	return []otelsql.Option{
		otelsql.WithAttributes(
			attribute.String("db.system.name", "mysql"),
			attribute.String("db.system", "mysql"),
		),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			OmitConnResetSession: true,
			OmitRows:             true,
			DisableErrSkip:       true,
		}),
		otelsql.WithDisableSkipErrMeasurement(true),
	}
}

// RecordPanic adds an exception event only while telemetry is enabled.
func RecordPanic(ctx context.Context, recovered any) {
	if !Enabled() {
		return
	}
	trace.SpanFromContext(ctx).RecordError(fmt.Errorf("panic: %v", recovered), trace.WithStackTrace(true))
}
