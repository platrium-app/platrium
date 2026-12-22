import * as pdfjsLib from 'pdfjs-dist/legacy/build/pdf.mjs';
import { PERF_ENABLED, createPerfLog, nowMs, round } from '@/lib/perf';

const log = createPerfLog('pdf');

/** One `/rawcontent/` request as the browser saw it (service worker included). */
interface RawContentRow {
    path: string;
    /** Wall time from request start to the last byte. */
    durationMs: number;
    /** Request start to first byte: service worker startup, session creation and presigning. */
    firstByteMs: number;
    /** First byte to last byte: the streaming itself. */
    bodyMs: number;
    /** How long the service worker took to start handling it, when the browser says. */
    workerStartMs: number | null;
    bytes: number;
}

const rows: RawContentRow[] = [];
let observing = false;

function percentile(sorted: number[], p: number): number {
    if (sorted.length === 0) return 0;
    return round(sorted[Math.min(sorted.length - 1, Math.floor(p * sorted.length))]);
}

/** Totals over every `/rawcontent/` request seen so far, plus the table itself. */
function summary() {
    const durations = rows.map((r) => r.durationMs).sort((a, b) => a - b);
    const firstBytes = rows.map((r) => r.firstByteMs).sort((a, b) => a - b);
    const totals = {
        requests: rows.length,
        bytes: rows.reduce((n, r) => n + r.bytes, 0),
        durationMs: { p50: percentile(durations, 0.5), p95: percentile(durations, 0.95), max: percentile(durations, 1) },
        firstByteMs: { p50: percentile(firstBytes, 0.5), p95: percentile(firstBytes, 0.95), max: percentile(firstBytes, 1) },
    };
    console.table(rows);
    console.log('[perf:pdf] summary', JSON.stringify(totals));
    return totals;
}

/**
 * Watches the document's `/rawcontent/` requests with the browser's own
 * timing, which includes the service worker's time. Exposes
 * `window.__platriumPerf.summary()` to print a table and totals on demand.
 */
function observeRawContent(): void {
    if (observing || typeof PerformanceObserver === 'undefined') return;
    observing = true;

    new PerformanceObserver((list) => {
        for (const entry of list.getEntries() as PerformanceResourceTiming[]) {
            if (!entry.name.includes('/rawcontent/')) continue;
            const row: RawContentRow = {
                path: new URL(entry.name).pathname,
                durationMs: round(entry.duration),
                firstByteMs: round(entry.responseStart - entry.startTime),
                bodyMs: round(entry.responseEnd - entry.responseStart),
                workerStartMs: entry.workerStart > 0 ? round(entry.workerStart - entry.startTime) : null,
                // Responses from a service worker often report no transfer size.
                bytes: entry.decodedBodySize || entry.encodedBodySize || entry.transferSize,
            };
            rows.push(row);
            log('resource', { ...row });
        }
    }).observe({ type: 'resource', buffered: true });

    (window as unknown as { __platriumPerf?: unknown }).__platriumPerf = { summary, rows };
    log('ready', { hint: 'call window.__platriumPerf.summary() for a table of every /rawcontent/ request' });
}

export interface PdfLoadTrace {
    /** Hook the loading task to report download progress. */
    attach(task: pdfjsLib.PDFDocumentLoadingTask): void;
    opened(numPages: number): void;
    firstPage(): void;
}

const NOOP_LOAD: PdfLoadTrace = { attach: () => {}, opened: () => {}, firstPage: () => {} };

/** Traces one PDF load: PDF.js progress, time to open, time to the first page. */
export function startPdfLoadTrace(fileUrl: string, options: object = {}): PdfLoadTrace {
    if (!PERF_ENABLED) return NOOP_LOAD;
    observeRawContent();

    const t0 = nowMs();
    log('open-start', { url: fileUrl, pdfjs: pdfjsLib.version, options });

    let lastLogged = 0;
    return {
        attach(task) {
            task.onProgress = ({ loaded, total }: { loaded: number; total: number }) => {
                const now = nowMs();
                // Progress fires per range request; keep it to a few lines a second.
                if (now - lastLogged < 250 && loaded !== total) return;
                lastLogged = now;
                log('progress', { afterMs: round(now - t0), loaded, total });
            };
        },
        opened: (numPages) => log('opened', { afterMs: round(nowMs() - t0), numPages }),
        firstPage: () => log('first-page', { afterMs: round(nowMs() - t0) }),
    };
}

/** Times one page: fetching its data, then rendering it. */
export function startPageTrace(pageIndex: number, scale: number) {
    if (!PERF_ENABLED) return { gotPage: () => {}, rendered: () => {} };
    const t0 = nowMs();
    let gotPageAt = t0;
    return {
        gotPage: () => {
            gotPageAt = nowMs();
        },
        rendered: () => {
            const done = nowMs();
            log('page', { page: pageIndex, scale, getPageMs: round(gotPageAt - t0), renderMs: round(done - gotPageAt) });
        },
    };
}
