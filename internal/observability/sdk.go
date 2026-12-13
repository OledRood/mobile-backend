package observability

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const scope = "mobile-backend/messenger"
const exportTimeout = 1500 * time.Millisecond

var W3C = propagation.TraceContext{}

// Start initializes all three signals. Export failures are asynchronous and
// telemetry configuration is independent of business readiness.
func Start(ctx context.Context, fallbackName string) func() {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}
	}
	// Exporter errors can contain endpoints. Suppress the raw error and limit
	// stderr noise to one message per second for a broken telemetry sink.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {
		reportExportError()
	}))
	shutdown, err := start(ctx, fallbackName)
	if err != nil {
		slog.Warn("OpenTelemetry initialization failed")
		return func() {}
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			slog.Warn("OpenTelemetry shutdown could not flush every signal")
		}
	}
}

func start(ctx context.Context, fallbackName string) (func(context.Context) error, error) {
	serviceName := os.Getenv("OTEL_SERVICE_NAME")
	if serviceName == "" {
		serviceName = fallbackName
	}
	version := os.Getenv("OTEL_SERVICE_VERSION")
	if version == "" {
		version = "local"
	}
	instance, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", serviceName),
		attribute.String("service.version", version),
		attribute.String("service.instance.id", instance),
		attribute.String("deployment.environment.name", "lab"),
	)
	traceOptions := []otlptracehttp.Option{otlptracehttp.WithTimeout(exportTimeout),
		otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false})}
	metricOptions := []otlpmetrichttp.Option{otlpmetrichttp.WithTimeout(exportTimeout),
		otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false})}
	logOptions := []otlploghttp.Option{otlploghttp.WithTimeout(exportTimeout),
		otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false})}
	if bundle := os.Getenv("OTEL_EXPORTER_OTLP_CLIENT_BUNDLE"); bundle != "" {
		client, origin, err := otlpClient(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"),
			os.Getenv("OTEL_EXPORTER_OTLP_CERTIFICATE"), bundle)
		if err != nil {
			return nil, err
		}
		traceOptions = append(traceOptions, otlptracehttp.WithHTTPClient(client),
			otlptracehttp.WithEndpointURL(origin.JoinPath("v1/traces").String()))
		metricOptions = append(metricOptions, otlpmetrichttp.WithHTTPClient(client),
			otlpmetrichttp.WithEndpointURL(origin.JoinPath("v1/metrics").String()))
		logOptions = append(logOptions, otlploghttp.WithHTTPClient(client),
			otlploghttp.WithEndpointURL(origin.JoinPath("v1/logs").String()))
	}
	traces, err := otlptracehttp.New(ctx, traceOptions...)
	if err != nil {
		return nil, err
	}
	metrics, err := otlpmetrichttp.New(ctx, metricOptions...)
	if err != nil {
		_ = traces.Shutdown(ctx)
		return nil, err
	}
	logs, err := otlploghttp.New(ctx, logOptions...)
	if err != nil {
		_ = metrics.Shutdown(ctx)
		_ = traces.Shutdown(ctx)
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
		sdktrace.WithBatcher(traces, sdktrace.WithMaxQueueSize(512), sdktrace.WithMaxExportBatchSize(128),
			sdktrace.WithBatchTimeout(500*time.Millisecond), sdktrace.WithExportTimeout(exportTimeout)))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics,
			sdkmetric.WithInterval(2*time.Second), sdkmetric.WithTimeout(exportTimeout))))
	lp := sdklog.NewLoggerProvider(sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(logs, sdklog.WithMaxQueueSize(512),
			sdklog.WithExportMaxBatchSize(128), sdklog.WithExportInterval(500*time.Millisecond),
			sdklog.WithExportTimeout(exportTimeout))))
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	global.SetLoggerProvider(lp)
	otel.SetTextMapPropagator(W3C)
	observeProcess(mp.Meter(scope))
	return func(ctx context.Context) error {
		return errors.Join(tp.Shutdown(ctx), mp.Shutdown(ctx), lp.Shutdown(ctx))
	}, nil
}
