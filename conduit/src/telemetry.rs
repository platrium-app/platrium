//! Reports requests to an OpenTelemetry collector, if there is one: how long they took, what
//! became of the files, and what editors did. Every metric is in `Metrics`.
//!
//! IDs and names of files, addresses, tokens and the texts of errors never go into it.

use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};

use axum::extract::{MatchedPath, Request};
use axum::http::{HeaderName, HeaderValue, Method, StatusCode, header};
use opentelemetry::metrics::{Counter, Histogram, MeterProvider};
use opentelemetry::trace::{SpanKind, Status, TraceContextExt, Tracer, TracerProvider};
use opentelemetry::{Context, KeyValue};
use opentelemetry_otlp::{MetricExporter, SpanExporter};
use opentelemetry_sdk::Resource;
use opentelemetry_sdk::error::OTelSdkResult;
use opentelemetry_sdk::metrics::data::ResourceMetrics;
use opentelemetry_sdk::metrics::exporter::PushMetricExporter;
use opentelemetry_sdk::metrics::{SdkMeterProvider, Temporality};
use opentelemetry_sdk::resource::EnvResourceDetector;
use opentelemetry_sdk::trace::{Sampler, SdkTracer, SdkTracerProvider};

use crate::settings::setting;

/// The header that has the trace that a request belongs to.
pub const TRACEPARENT: HeaderName = HeaderName::from_static("traceparent");

/// How long the last report may take when Conduit stops.
const LAST_REPORT: Duration = Duration::from_secs(3);

/// The limits between which durations are counted, as in the engine.
const LIMITS: [f64; 17] = [0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0, 300.0, 900.0, 3600.0];

struct Metrics {
    tracer: SdkTracer,
    /// By route, method and status.
    requests: Histogram<f64>,
    /// By direction, via (http or wopi) and result.
    transfers: Counter<u64>,
    /// By direction and via.
    bytes: Counter<u64>,
    /// By operation and result.
    wopi: Counter<u64>,
}

/// Nothing while Conduit reports to nobody.
static METRICS: OnceLock<Metrics> = OnceLock::new();

/// Reports what is left when Conduit stops.
pub struct Telemetry(Option<(SdkMeterProvider, SdkTracerProvider)>);

/// Starts to report if there is a collector. One that is down is no error. The variables are
/// those of OpenTelemetry, and the exporters read those that aren't here by themselves.
pub fn start() -> Result<Telemetry, String> {
    let endpoint: String = setting("OTEL_EXPORTER_OTLP_ENDPOINT", Some(String::new()))?;
    if endpoint.is_empty() || setting("OTEL_SDK_DISABLED", Some(false))? {
        return Ok(Telemetry(None));
    }
    // The address may hold a password, so it isn't repeated.
    if !endpoint.starts_with("http://") && !endpoint.starts_with("https://") {
        return Err("OTEL_EXPORTER_OTLP_ENDPOINT has to look like http://collector:4318".into());
    }
    let protocol: String = setting("OTEL_EXPORTER_OTLP_PROTOCOL", Some("http/protobuf".into()))?;
    if protocol != "http/protobuf" {
        return Err(format!("OTEL_EXPORTER_OTLP_PROTOCOL can't be {protocol:?}, only http/protobuf"));
    }
    let part: f64 = setting("OTEL_TRACES_SAMPLER_ARG", Some(0.1))?;
    if !(0.0..=1.0).contains(&part) {
        return Err("OTEL_TRACES_SAMPLER_ARG has to be from 0 to 1".into());
    }

    let resource = Resource::builder_empty()
        .with_service_name(setting("OTEL_SERVICE_NAME", Some("platrium-conduit".to_string()))?)
        .with_attribute(KeyValue::new("service.version", env!("CARGO_PKG_VERSION")))
        .with_attribute(KeyValue::new("service.instance.id", instance()))
        .with_detector(Box::new(EnvResourceDetector::new()))
        .build();
    let failed = |_| "the OpenTelemetry settings can't be used".to_string();
    let traces = SdkTracerProvider::builder()
        .with_resource(resource.clone())
        // The engine chooses the same ones if it has the same setting, since that depends on the ID.
        .with_sampler(Sampler::TraceIdRatioBased(part))
        .with_batch_exporter(SpanExporter::builder().with_http().build().map_err(failed)?)
        .build();
    let metrics = SdkMeterProvider::builder()
        .with_resource(resource)
        .with_periodic_exporter(Complaining { exporter: MetricExporter::builder().with_http().build().map_err(failed)?, last: Mutex::new(None) })
        .build();

    let meter = metrics.meter("platrium");
    let reported_with = Metrics {
        tracer: traces.tracer("platrium"),
        requests: meter
            .f64_histogram("http.server.request.duration")
            .with_unit("s")
            .with_description("How long requests took, until the end of the answer.")
            .with_boundaries(LIMITS.to_vec())
            .build(),
        transfers: meter.u64_counter("platrium.conduit.transfers").with_unit("{file}").with_description("What became of files that went through Conduit.").build(),
        bytes: meter.u64_counter("platrium.conduit.transfer.bytes").with_unit("By").with_description("What went through Conduit.").build(),
        wopi: meter.u64_counter("platrium.wopi.operations").with_unit("{operation}").with_description("What editors did.").build(),
    };
    // Start at 0, so that an idle Conduit shows, and the first failure is a change.
    for (direction, via) in [("in", "http"), ("in", "wopi"), ("out", "http"), ("out", "wopi")] {
        let what = [KeyValue::new("direction", direction), KeyValue::new("via", via)];
        reported_with.bytes.add(0, &what);
        for result in ["ok", "failed"] {
            let [direction, via] = what.clone();
            reported_with.transfers.add(0, &[direction, via, KeyValue::new("result", result)]);
        }
    }
    let _ = METRICS.set(reported_with);
    Ok(Telemetry(Some((metrics, traces))))
}

/// Logs when the collector doesn't take a report, but not every minute.
struct Complaining {
    exporter: MetricExporter,
    last: Mutex<Option<Instant>>,
}

impl PushMetricExporter for Complaining {
    async fn export(&self, metrics: &ResourceMetrics) -> OTelSdkResult {
        let result = self.exporter.export(metrics).await;
        if result.is_err() {
            let mut last = self.last.lock().unwrap_or_else(|e| e.into_inner());
            if last.is_none_or(|l| l.elapsed() > Duration::from_secs(3600)) {
                *last = Some(Instant::now());
                // Not the error, which has the address.
                eprintln!("error: the OpenTelemetry collector doesn't take the metrics (said once an hour at most)");
            }
        }
        result
    }

    fn force_flush(&self) -> OTelSdkResult {
        self.exporter.force_flush()
    }

    fn shutdown_with_timeout(&self, timeout: Duration) -> OTelSdkResult {
        self.exporter.shutdown_with_timeout(timeout)
    }

    fn temporality(&self) -> Temporality {
        self.exporter.temporality()
    }
}

/// Something that no other process has.
fn instance() -> String {
    use std::hash::{BuildHasher, RandomState};
    format!("{:016x}", RandomState::new().hash_one(std::process::id()))
}

impl Telemetry {
    pub async fn stop(self) {
        let Some((metrics, traces)) = self.0 else { return };
        // At once, so that one can't use up the time of the other.
        let metrics = tokio::task::spawn_blocking(move || metrics.shutdown_with_timeout(LAST_REPORT));
        let traces = tokio::task::spawn_blocking(move || traces.shutdown_with_timeout(LAST_REPORT));
        let _ = tokio::time::timeout(LAST_REPORT, async { tokio::join!(metrics, traces) }).await;
    }
}

/// What is reported about one request.
pub struct Reported(Option<Running>);

struct Running {
    span: Context,
    method: &'static str,
    route: String,
    via: &'static str,
    /// Whether a file comes in or goes out, and how large one is that comes in.
    direction: Option<(&'static str, u64)>,
    wopi: Option<&'static str>,
}

impl Reported {
    pub fn start(request: &Request) -> Self {
        let Some(metrics) = METRICS.get() else { return Self(None) };
        let method = match *request.method() {
            Method::GET => "GET",
            Method::HEAD => "HEAD",
            Method::PUT => "PUT",
            Method::POST => "POST",
            _ => "other",
        };
        // Only the pattern: the rest of the address has the file, and maybe a token.
        let route = request.extensions().get::<MatchedPath>().map_or("other", |p| p.as_str()).to_string();
        let header = |name| request.headers().get(name).and_then(|v| v.to_str().ok());
        let content = route.starts_with("/file/") || route.ends_with("/contents");
        let size = header(header::CONTENT_LENGTH).and_then(|v| v.parse().ok()).unwrap_or(0);
        let direction = match method {
            "GET" if content => Some(("out", 0)),
            "PUT" | "POST" if content => Some(("in", size)),
            _ => None,
        };
        let via = if route.starts_with("/wopi/") { "wopi" } else { "http" };
        let wopi = (via == "wopi").then(|| match (method, content, header(HeaderName::from_static("x-wopi-override"))) {
            ("GET", false, _) => "info",
            ("GET", true, _) => "open",
            ("POST", true, _) => "save",
            (_, _, Some("LOCK")) => "lock",
            (_, _, Some("REFRESH_LOCK")) => "refresh",
            (_, _, Some("UNLOCK")) => "unlock",
            (_, _, Some("GET_LOCK")) => "get_lock",
            _ => "other",
        });
        let span = metrics.tracer.span_builder(format!("{method} {route}")).with_kind(SpanKind::Server).start_with_context(&metrics.tracer, &Context::new());
        Self(Some(Running { span: Context::new().with_span(span), method, route, via, direction, wopi }))
    }

    /// What lets the engine go on with the trace.
    pub fn traceparent(&self) -> Option<HeaderValue> {
        let running = self.0.as_ref()?;
        let span = running.span.span();
        let c = span.span_context();
        format!("00-{}-{}-{:02x}", c.trace_id(), c.span_id(), c.trace_flags().to_u8()).parse().ok()
    }

    /// Without a `status`, the client left. `failed` says that the content broke off, and
    /// `refused` that Conduit had too much to do.
    pub fn end(&mut self, status: Option<StatusCode>, took: Duration, sent: u64, failed: bool, refused: bool) {
        let (Some(metrics), Some(r)) = (METRICS.get(), self.0.take()) else { return };
        let result = result(status, failed, refused);
        let code = status.map_or("left".to_string(), |s| s.as_u16().to_string());
        let request = [
            KeyValue::new("http.route", r.route),
            KeyValue::new("http.request.method", r.method),
            KeyValue::new("http.response.status_code", code),
        ];
        let span = r.span.span();
        span.set_attributes(request.iter().cloned());
        span.set_attribute(KeyValue::new("result", result));
        if result == "failed" {
            span.set_status(Status::error(""));
        }
        span.end();
        metrics.requests.record(took.as_secs_f64(), &request);
        if let Some((direction, size)) = r.direction {
            let what = [KeyValue::new("direction", direction), KeyValue::new("via", r.via)];
            let bytes = match direction {
                "out" if status.is_none_or(|s| s.is_success()) => sent, // else it is a message
                "in" if result == "ok" => size,
                _ => 0,
            };
            metrics.bytes.add(bytes, &what);
            let [direction, via] = what;
            metrics.transfers.add(1, &[direction, via, KeyValue::new("result", result)]);
        }
        if let Some(operation) = r.wopi {
            metrics.wopi.add(1, &[KeyValue::new("operation", operation), KeyValue::new("result", result)]);
        }
    }
}

/// How a request went, in the words that the metrics have for it.
fn result(status: Option<StatusCode>, failed: bool, refused: bool) -> &'static str {
    let Some(status) = status else { return "client_left" };
    match status {
        _ if failed => "failed",
        _ if refused => "too_many",
        s if s.is_success() || s.is_redirection() => "ok",
        StatusCode::UNAUTHORIZED => "token_ended",
        StatusCode::NOT_FOUND => "not_found",
        StatusCode::REQUEST_TIMEOUT => "client_left",
        StatusCode::CONFLICT => "conflict",
        StatusCode::PAYLOAD_TOO_LARGE | StatusCode::INSUFFICIENT_STORAGE => "no_space",
        StatusCode::SERVICE_UNAVAILABLE => "processing",
        // It answers an editor that asked for something else than WOPI has.
        StatusCode::NOT_IMPLEMENTED => "refused",
        s if s.is_server_error() => "failed",
        _ => "refused",
    }
}
