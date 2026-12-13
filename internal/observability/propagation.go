package observability

import (
	"context"

	"go.opentelemetry.io/otel/propagation"
)

func Carrier(ctx context.Context) propagation.MapCarrier {
	carrier := propagation.MapCarrier{}
	(propagation.TraceContext{}).Inject(ctx, carrier)
	return carrier
}

func JobContext(ctx context.Context, traceparent, tracestate string) context.Context {
	return (propagation.TraceContext{}).Extract(ctx, propagation.MapCarrier{
		"traceparent": traceparent, "tracestate": tracestate,
	})
}
