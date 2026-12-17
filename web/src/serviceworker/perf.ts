/// <reference lib="webworker" />

import { PERF_ENABLED, createPerfLog, nowMs, round } from '../lib/perf';

const log = createPerfLog('sw');

declare const self: ServiceWorkerGlobalScope;

export interface DownloadStream {
    readable: ReadableStream<Uint8Array>;
    writable: WritableStream<Uint8Array>;
}

/**
 * Timings for one request the service worker serves. Every method is a no-op
 * unless tracing is on, so callers do not branch.
 */
export interface DownloadTrace {
    /** Runs `fn`, logging how long the named stage took. */
    time<T>(stage: string, fn: () => Promise<T>): Promise<T>;
    /** The pipe between the SDK (writes) and the page (reads). */
    stream(): DownloadStream;
    /** The response is being handed to the browser. */
    responded(status: number, extra?: Record<string, unknown>): void;
    /** The SDK finished writing, or failed. */
    sdkSettled(outcome: 'ok' | 'error', error?: unknown): void;
}

const NOOP_TRACE: DownloadTrace = {
    time: (_stage, fn) => fn(),
    stream: () => new TransformStream<Uint8Array, Uint8Array>(),
    responded: () => {},
    sdkSettled: () => {},
};

let requestSeq = 0;

class ActiveTrace implements DownloadTrace {
    private readonly id = ++requestSeq;
    private readonly t0 = nowMs();
    private readonly range: string | null;
    private sessionMs = 0;
    private status = 0;

    // What the SDK wrote into the pipe, and what the page read out of it.
    private produced = 0;
    private producedChunks = 0;
    private consumed = 0;
    private finished = false;
    private cancelled = false;
    // Time the page spent waiting for the SDK, and time it spent not asking.
    private waitedMs = 0;
    private idleMs = 0;
    private lastReadEnd: number | null = null;

    constructor(request: Request, fileId: string) {
        this.range = request.headers.get('Range');
        log('request', { id: this.id, method: request.method, range: this.range, fileId });
    }

    private since(): number {
        return round(nowMs() - this.t0);
    }

    async time<T>(stage: string, fn: () => Promise<T>): Promise<T> {
        const start = nowMs();
        try {
            return await fn();
        } finally {
            const ms = round(nowMs() - start);
            if (stage === 'create-session') this.sessionMs = ms;
            log(stage, { id: this.id, ms });
        }
    }

    stream(): DownloadStream {
        const tap = new TransformStream<Uint8Array, Uint8Array>({
            transform: (chunk, controller) => {
                if (this.produced === 0) log('first-write', { id: this.id, afterMs: this.since() });
                this.produced += chunk.byteLength;
                this.producedChunks++;
                controller.enqueue(chunk);
            },
        });
        return { writable: tap.writable, readable: this.observe(tap.readable) };
    }

    /** Wraps the page-facing end to see how the page consumes the body. */
    private observe(source: ReadableStream<Uint8Array>): ReadableStream<Uint8Array> {
        const reader = source.getReader();
        return new ReadableStream<Uint8Array>(
            {
                pull: async (controller) => {
                    const asked = nowMs();
                    if (this.lastReadEnd !== null) this.idleMs += asked - this.lastReadEnd;
                    const { done, value } = await reader.read();
                    this.lastReadEnd = nowMs();
                    this.waitedMs += this.lastReadEnd - asked;
                    if (done) {
                        controller.close();
                        this.finish('complete');
                        return;
                    }
                    this.consumed += value.byteLength;
                    controller.enqueue(value);
                },
                cancel: (reason) => {
                    // The page gave up on this response before it finished.
                    this.cancelled = true;
                    this.finish('cancelled', { reason: String(reason) });
                    return reader.cancel(reason);
                },
            },
            { highWaterMark: 0 },
        );
    }

    private finish(how: 'complete' | 'cancelled', extra?: Record<string, unknown>): void {
        if (this.finished) return;
        this.finished = true;
        const totalMs = nowMs() - this.t0;
        log('body-' + how, {
            id: this.id,
            status: this.status,
            range: this.range,
            totalMs: round(totalMs),
            sessionMs: this.sessionMs,
            producedBytes: this.produced,
            consumedBytes: this.consumed,
            chunks: this.producedChunks,
            // Time the page waited on the SDK for data. Large: the pipeline is slow.
            pageWaitedMs: round(this.waitedMs),
            // Time the page took between reads. Large: the page is the bottleneck.
            pageIdleMs: round(this.idleMs),
            mbps: totalMs > 0 ? round(this.consumed / 1e6 / (totalMs / 1000)) : 0,
            ...extra,
        });
    }

    responded(status: number, extra?: Record<string, unknown>): void {
        this.status = status;
        log('respond', { id: this.id, status, afterMs: this.since(), ...extra });
    }

    sdkSettled(outcome: 'ok' | 'error', error?: unknown): void {
        log('sdk-' + outcome, {
            id: this.id,
            afterMs: this.since(),
            producedBytes: this.produced,
            consumedBytes: this.consumed,
            // The page gave up on the response. Chunk fetches the SDK still had in
            // flight (see the `net` lines after the cancel) were for nobody.
            pageCancelled: this.cancelled,
            ...(error === undefined ? {} : { error: String(error) }),
        });
    }
}

export function startDownloadTrace(request: Request, fileId: string): DownloadTrace {
    if (!PERF_ENABLED) return NOOP_TRACE;
    try {
        return new ActiveTrace(request, fileId);
    } catch {
        return NOOP_TRACE;
    }
}

type NetKind = 'session-init' | 'presign' | 'chunk';

function classify(url: string): NetKind | null {
    if (url.includes('/files/downloadsession/init')) return 'session-init';
    if (url.includes('/files/downloadsession/chunks')) return 'presign';
    if (url.includes('/attachedfs/') || url.includes('X-Amz-Signature')) return 'chunk';
    return null;
}

function urlOf(input: RequestInfo | URL): string {
    if (typeof input === 'string') return input;
    if (input instanceof URL) return input.href;
    return input.url;
}

let netSeq = 0;

/**
 * Times every network call the SDK makes for a download: session init, chunk
 * presigning and the chunk transfers themselves, each with its Range, time to
 * first byte, total time and size. This is how the pipeline is broken into
 * stages without changing the SDK. The SDK gets the browser's own response
 * back, unmodified. Call once at startup, before the SDK runs.
 */
export function installFetchTrace(): void {
    if (!PERF_ENABLED) return;
    const scope = self as unknown as { fetch: typeof fetch; __platriumFetchTrace?: boolean };
    if (scope.__platriumFetchTrace) return;
    scope.__platriumFetchTrace = true;

    const original = scope.fetch.bind(scope);
    scope.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const kind = classify(urlOf(input));
        if (!kind) return original(input, init);

        const id = ++netSeq;
        const start = nowMs();
        let range: string | null = null;
        try {
            range = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined)).get('Range');
        } catch {
            /* the range is only a label */
        }

        let res: Response;
        try {
            res = await original(input, init);
        } catch (err) {
            log('net-error', { net: id, kind, range, afterMs: round(nowMs() - start), error: String(err) });
            throw err;
        }

        // Time the body on a clone, in the background, and hand the SDK its own
        // response untouched. The clone buffers the body, which is fine for a debug aid.
        const ttfbMs = round(nowMs() - start);
        try {
            const probe = res.clone();
            probe
                .arrayBuffer()
                .then((buf) => log('net', { net: id, kind, status: res.status, range, ttfbMs, totalMs: round(nowMs() - start), bytes: buf.byteLength }))
                .catch((err) => log('net-error', { net: id, kind, range, afterMs: round(nowMs() - start), error: String(err) }));
        } catch {
            log('net', { net: id, kind, status: res.status, range, ttfbMs });
        }
        return res;
    };
}
