/// <reference lib="webworker" />

import { PlatriumClient, DownloadDestination } from 'platrium-sdk';
import { createLogger } from '../lib/logging';
import { startDownloadTrace } from './perf';

const logger = createLogger("Platrium SW");

declare const self: ServiceWorkerGlobalScope;

/**
 * Types a browser runs as part of the page that shows them. This worker serves
 * files from the app's own origin, so one of these shown inline would run with
 * the app's privileges. They are only ever sent as downloads.
 */
const ACTIVE_CONTENT = /^(text\/html|application\/xhtml\+xml|image\/svg\+xml|text\/xml|application\/xml|(text|application)\/(x-)?javascript)\s*(;|$)/i;

export function buildDownloadHeaders(
    session: { fileName: string; mimeType: string; fileSize: bigint },
    isForceDownload: boolean
): Headers {
    const headers = new Headers();
    headers.set('Server', 'platrium-serviceworker');
    headers.set('Content-Type', session.mimeType);
    // The type is a claim by whoever uploaded the file: believe it, but never let the browser guess otherwise.
    headers.set('X-Content-Type-Options', 'nosniff');
    headers.set('Accept-Ranges', 'bytes');
    headers.set('Content-Length', session.fileSize.toString());

    // Sanitize fallback filename to strictly ASCII-printable characters (remove non-ASCII, quotes, slashes)
    const safeFileName = session.fileName.replace(/[^\x20-\x7E]/g, '_').replace(/["/\\]/g, '_');

    // RFC 5987 standard for UTF-8 filenames in HTTP headers
    const encodedFileName = encodeURIComponent(session.fileName);

    if (isForceDownload || ACTIVE_CONTENT.test(session.mimeType)) {
        headers.set('Content-Disposition', `attachment; filename="${safeFileName}"; filename*=UTF-8''${encodedFileName}`);
    } else {
        headers.set('Content-Disposition', `inline; filename="${safeFileName}"; filename*=UTF-8''${encodedFileName}`);
    }

    return headers;
}

function getClient(): PlatriumClient {
    // Same origin as the page that registered this worker, not a fixed host.
    return new PlatriumClient(`${self.location.origin}/api`);
}

// TODO: This needs to be written better instead of parsing
export function createErrorResponse(err: unknown): Response {
    const errorMessage = err instanceof Error ? err.message : String(err);
    const isNotFound =
        errorMessage.toLowerCase().includes("404") ||
        errorMessage.toLowerCase().includes("not found");

    if (isNotFound) {
        return new Response(
            JSON.stringify({
                error: "FILE_NOT_FOUND",
                message: "The requested file was not found or is inaccessible.",
                details: errorMessage
            }),
            {
                status: 404,
                headers: {
                    'Content-Type': 'application/json',
                    'Server': 'platrium-serviceworker'
                }
            }
        );
    }

    const isBadGateway =
        errorMessage.includes("ApiError") ||
        errorMessage.includes("reqwest") ||
        errorMessage.includes("NetworkError") ||
        errorMessage.includes("Failed to fetch");

    const status = isBadGateway ? 502 : 500;
    const errorType = isBadGateway ? "BAD_GATEWAY" : "INTERNAL_SERVER_ERROR";

    return new Response(
        JSON.stringify({
            error: errorType,
            message: isBadGateway
                ? "Failed to communicate with storage backend or download stream."
                : "Internal SDK or Service Worker error occurred.",
            details: errorMessage,
            stack: err instanceof Error ? err.stack : undefined
        }),
        {
            status,
            headers: {
                'Content-Type': 'application/json',
                'Server': 'platrium-serviceworker'
            }
        }
    );
}

export async function handleDownloadRequest(event: FetchEvent, fileId: string, url: URL): Promise<Response> {
    const request = event.request;
    const method = request.method.toUpperCase();
    logger.info(`Intercepted ${method} download request for fileId: ${fileId}`);
    const trace = startDownloadTrace(request, fileId);
    try {
        const client = getClient();

        logger.debug(`Requesting download session...`);
        const session = await trace.time('create-session', () =>
            client.files().createDownloadSession(fileId));

        logger.info(`Download session created successfully:`, {
            fileName: session.fileName,
            mimeType: session.mimeType,
            fileSize: Number(session.fileSize)
        });

        const isForceDownload = url.searchParams.get('dl') === '1';
        const headers = buildDownloadHeaders(session, isForceDownload);

        // Handle HTTP HEAD request: Return headers & metadata with empty body
        if (method === 'HEAD') {
            logger.info(`Responding to HEAD request with metadata headers`);
            trace.responded(200, { head: true });
            return new Response(null, {
                status: 200,
                headers,
            });
        }

        const fileSize = session.fileSize; // bigint
        const rangeHeader = request.headers.get('Range');
        if (rangeHeader) {
            logger.debug(`Range header present: ${rangeHeader}`);
        }

        // Setup TransformStream using Web Streams API
        logger.debug(`Creating TransformStream...`);
        const { readable, writable } = trace.stream();
        const destination = new DownloadDestination(writable);
        logger.debug(`Destination created successfully.`);

        if (rangeHeader) {
            // Handle HTTP Range request (e.g. from Video Player seeking)
            const match = rangeHeader.match(/bytes=(\d+)-(\d*)/);
            if (match) {
                const start = BigInt(match[1]);
                const endStr = match[2];
                let end = endStr ? BigInt(endStr) : fileSize - 1n;

                if (end >= fileSize) {
                    end = fileSize - 1n;
                }

                const contentLength = end - start + 1n;
                headers.set('Content-Length', contentLength.toString());
                headers.set('Content-Range', `bytes ${start}-${end}/${fileSize}`);

                // Trigger background download via SDK and keep SW alive
                logger.info(`Triggering Range Download: bytes ${start}-${end}...`);
                const downloadPromise = session.streamRangeTo(destination, start, end)
                    .then(() => {
                        logger.info(`SDK streamRangeTo finished successfully. Closing writable stream.`);
                        trace.sdkSettled('ok');
                        writable.close();
                    })
                    .catch((err) => {
                        logger.error("SDK streamRangeTo failed:", err);
                        trace.sdkSettled('error', err);
                        writable.abort(err).catch(e => logger.error(e));
                    });

                event.waitUntil(downloadPromise);

                logger.debug(`Returning 206 Partial Content Response`);
                trace.responded(206, { start: start.toString(), end: end.toString() });
                return new Response(readable, {
                    status: 206, // Partial Content
                    headers
                });
            }
        }

        // Full file download
        headers.set('Content-Length', fileSize.toString());

        // Trigger background download via SDK and keep SW alive
        logger.info(`Triggering Full Download...`);
        const downloadPromise = session.streamTo(destination)
            .then(() => {
                logger.info(`SDK streamTo finished successfully. Closing writable stream.`);
                trace.sdkSettled('ok');
                writable.close();
            })
            .catch((err) => {
                logger.error("SDK streamTo failed:", err);
                trace.sdkSettled('error', err);
                writable.abort(err).catch(e => logger.error(e));
            });

        event.waitUntil(downloadPromise);

        logger.debug(`Returning 200 OK Response`);
        trace.responded(200);
        return new Response(readable, {
            status: 200,
            headers
        });

    } catch (err) {
        logger.error("Fatal Error handling download request:", err);
        return createErrorResponse(err);
    }
}

/** Streams a zip of the files and folders named by `ids` (comma separated), folders included whole. */
export async function handleArchiveRequest(event: FetchEvent, url: URL): Promise<Response> {
    const ids = (url.searchParams.get('ids') ?? '').split(',').filter((id) => /^[a-zA-Z0-9_-]+$/.test(id));
    if (ids.length === 0) {
        return new Response('Nothing to download', { status: 400, headers: { 'Server': 'platrium-serviceworker' } });
    }
    const name = (url.searchParams.get('name') || 'Download.zip').replace(/[\u0000-\u001f\u007f"/\\]/g, '_');
    logger.info(`Archive download of ${ids.length} item(s)`);
    try {
        const client = getClient();
        const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
        const destination = DownloadDestination.zip(writable);
        const work = client.files()
            .downloadBatch({ items: ids.map((id) => ({ id })), label: name }, destination)
            .then((result) => {
                logger.info(`Archive finished: ${result.filesDownloaded} files, ${result.filesFailed} failed`);
                return writable.close();
            })
            .catch((err) => {
                logger.error('Archive download failed:', err);
                return writable.abort(err).catch((e) => logger.error(e));
            });
        event.waitUntil(work);

        const headers = new Headers({
            'Server': 'platrium-serviceworker',
            'Content-Type': 'application/zip',
            'X-Content-Type-Options': 'nosniff',
            'Content-Disposition': `attachment; filename="${name.replace(/[^\x20-\x7E]/g, '_')}"; filename*=UTF-8''${encodeURIComponent(name)}`,
        });
        return new Response(readable, { status: 200, headers });
    } catch (err) {
        logger.error('Fatal error handling archive request:', err);
        return createErrorResponse(err);
    }
}
