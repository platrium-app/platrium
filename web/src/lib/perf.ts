import { createLogger } from './logging';

/**
 * Debug performance tracing for the download and PDF paths.
 *
 * Off unless the build is made with `VITE_PLATRIUM_PERF=1`, in dev as well as
 * in production, for example `VITE_PLATRIUM_PERF=1 nx serve web`. It sits in the
 * download path, so it must be a choice. It is a build-time constant: when it is
 * off the bundler drops every tracing branch, and nothing below runs or ships.
 *
 * Output goes to the console under `[perf:sw]`, `[perf:pdf]` and so on, one
 * line per event, so it can be filtered and pasted.
 */
export const PERF_ENABLED: boolean = import.meta.env.VITE_PLATRIUM_PERF === '1';

export type PerfLog = (event: string, data?: Record<string, unknown>) => void;

const noop: PerfLog = () => {};

/** High-resolution milliseconds on this context's own clock. */
export const nowMs = (): number => performance.now();

/** Rounds to one decimal, for readable log lines. */
export const round = (n: number): number => Math.round(n * 10) / 10;

/**
 * Wall-clock milliseconds, shared by the page and the service worker. Log
 * lines carry it (modulo a million) as `t`, so events from both can be put in
 * order.
 */
const epochMs = (): number => performance.timeOrigin + performance.now();

/** Returns a logger for one tag, or a no-op when tracing is off. */
export function createPerfLog(tag: string): PerfLog {
    if (!PERF_ENABLED) return noop;
    const logger = createLogger(`perf:${tag}`);
    return (event, data) => {
        // Tracing must never be the reason a download fails.
        try {
            logger.debug(`${event} ${JSON.stringify({ t: Math.round(epochMs()) % 1_000_000, ...data })}`);
        } catch {
            /* ignore */
        }
    };
}
