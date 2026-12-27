package telemetry

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// HTTP reports requests. It takes only the pattern of the route from the address, because
// the rest can have tokens and names in it. It belongs on the outermost router.
func HTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report := reporting.Load()
		// A subscription lasts as long as somebody looks at the page.
		if report == nil || r.Header.Get("Upgrade") != "" {
			next.ServeHTTP(w, r)
			return
		}
		method := r.Method
		if !slices.Contains(methods, method) {
			method = other
		}
		start := time.Now()
		ctx, span := report.tracer.Start(Follow(r.Context(), r.Header.Get("traceparent")), method, trace.WithSpanKind(trace.SpanKindServer))
		answer := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		r = r.WithContext(ctx)
		defer func() { // also after a panic
			status := answer.Status()
			if status == 0 {
				status = http.StatusOK
			}
			route := other // nothing matched
			if c := chi.RouteContext(ctx); c != nil && c.RoutePattern() != "" {
				route = c.RoutePattern()
			}
			span.SetName(method + " " + route)
			span.SetAttributes(attribute.String("http.route", route), attribute.String("http.request.method", method), attribute.Int("http.response.status_code", status))
			if status >= 500 {
				span.SetStatus(codes.Error, "")
			}
			span.End()
			Requests.Since(ctx, start, route, method, strconv.Itoa(status))
		}()
		next.ServeHTTP(answer, r)
	})
}
