package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type reporter struct {
	instruments
	tracer trace.Tracer
}

func newReporter(meter metric.Meter, tracer trace.Tracer) (*reporter, error) {
	r := &reporter{instruments{make([]metric.Int64Counter, len(all)), make([]metric.Float64Histogram, len(all))}, tracer}
	for _, m := range all {
		if err := m.make(meter, &r.instruments); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// sampler traces a part of all requests. What a client says about its own trace doesn't
// count, since anybody can say that. But processes with the same setting choose the same
// traces, as that depends on the ID.
func sampler(part float64) sdk.Sampler {
	chosen := sdk.TraceIDRatioBased(part)
	return sdk.ParentBased(chosen, sdk.WithRemoteParentSampled(chosen), sdk.WithRemoteParentNotSampled(chosen))
}

// Trace begins a trace, or goes on with the one that ctx belongs to. name and the pairs of
// keys and values must come from the code, not from a request. Call end with how it went.
func Trace(ctx context.Context, name string, pairs ...string) (_ context.Context, end func(outcome string)) {
	r := reporting.Load()
	if r == nil {
		return ctx, func(string) {}
	}
	kvs := make([]attribute.KeyValue, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		kvs = append(kvs, attribute.String(pairs[i], pairs[i+1]))
	}
	ctx, span := r.tracer.Start(ctx, name, trace.WithAttributes(kvs...))
	return ctx, func(outcome string) {
		if outcome != "ok" {
			span.SetAttributes(attribute.String("error.type", outcome))
			// Somebody who asks for what isn't there is no fault of ours.
			if outcome == "error" || outcome == "timeout" {
				span.SetStatus(codes.Error, "")
			}
		}
		span.End()
	}
}

// Step is Trace for a part of something. Without a trace that it belongs to, it does
// nothing.
func Step(ctx context.Context, name string, pairs ...string) (_ context.Context, end func(outcome string)) {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx, func(string) {}
	}
	return Trace(ctx, name, pairs...)
}

// Store reports a request to a database or another store, whose do says how it went.
func Store(ctx context.Context, system, operation string, do func(context.Context) (outcome string, err error)) error {
	if !On() {
		_, err := do(ctx)
		return err
	}
	start := time.Now()
	ctx, end := Step(ctx, system+" "+operation, "db.system.name", system, "db.operation.name", operation)
	outcome, err := do(ctx)
	end(outcome)
	Stores.Since(ctx, start, system, operation, outcome)
	return err
}

var carrier propagation.TraceContext

// Link returns what lets another process go on with the trace of ctx, or nothing.
func Link(ctx context.Context) string {
	c := propagation.MapCarrier{}
	carrier.Inject(ctx, c)
	return c["traceparent"]
}

// Follow goes on with the trace that Link gave to somebody.
func Follow(ctx context.Context, link string) context.Context {
	if link == "" || !On() {
		return ctx
	}
	return carrier.Extract(ctx, propagation.MapCarrier{"traceparent": link})
}
