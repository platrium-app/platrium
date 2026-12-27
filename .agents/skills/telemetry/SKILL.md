---
name: telemetry
description: Decides whether a change to the engine, the worker or Conduit needs a metric or a trace, and how to add one. USE WHEN adding or changing something that talks to storage, a queue, a database or another service, transfers files, runs in the background, or lets clients in. ALSO USE WHEN asked about metrics, traces, monitoring or OpenTelemetry.
---

# Telemetry

Read `docs/content/docs/(contributors)/architecture/telemetry.mdx` first. It lists every metric and shows how to add one. This skill is about whether to.

## Most changes need nothing

These are measured in one shared place already. Don't measure them again:

- HTTP routes, and GraphQL queries and mutations
- Jobs, and the messages of every queue
- SQL, the key-value store and Redis
- What storage backends are asked to do (`internal/infra/storage/measure.go`)
- Requests to Conduit, and what editors do over WOPI

A new driver, route, field or job is covered by them. A new method of a storage backend that asks storage for something is added to `measure.go`. A new driver doesn't measure itself.

## Add a metric when all of this is true

1. **Somebody would look at it when something is wrong.** Write down the question, such as "do uploads fail, and where?" Without a question there is no metric.
2. The metrics that exist can't answer it, not even with one more value of an attribute. Prefer that value to a new metric.
3. It is about a whole thing that users or operators know, such as a file, a chunk, a message or a sign-in.

Don't add one for a step inside a function, for a helper, for what a log line says well enough, or "just in case". One or two for a feature is usual, and none is common. For more than three, ask the user.

## Rules

- What failed is the same metric with another outcome, never a second metric.
- Attributes have few values, which come from the code. Never use IDs, names, addresses, tokens or the texts of errors, in metrics or in traces.
- Count what is known, and say so in the help text: "asked for" is not "transferred", since clients exchange chunks with storage directly.
- Count after it happened, and once. A transaction may run again, so count after the commit.
- A gauge returns what is in memory. It never asks a store.
- Only `internal/infra/telemetry` and `conduit/src/telemetry.rs` use OpenTelemetry. All else calls those.
- Use `telemetry.Step` for a slow part of a request that a trace should show. Its name comes from the code too.

## When you added one

- Update the table in `telemetry.mdx`.
- Add it to a dashboard in `telemetry/grafana/dashboards` if it answers its question there, or to `telemetry/prometheus/alerts.yaml` if somebody has to act on it at once.
- If it is part of uploading, downloading or signing in, add it to `engine/e2e/telemetry_test.go`. For Conduit, that is the test about reports in `conduit/tests/e2e.rs`.
- If the change handles a new kind of secret, add it to the ones that these tests look for.
- Run `go test ./internal/infra/telemetry ./e2e -run 'Telemetry|List|Attributes'` in `engine`.
- Tell the user which question the metric answers.
