/// <reference lib="webworker" />

import initWasm from 'platrium-sdk';
import { handleArchiveRequest, handleDownloadRequest } from './downloads';
import { installFetchTrace } from './perf';
import { createLogger } from '../lib/logging';

const logger = createLogger("Platrium SW");

// Debug builds only: time the SDK's network calls. Must run before the SDK does.
installFetchTrace();

declare const self: ServiceWorkerGlobalScope & {
    __WB_MANIFEST: Array<unknown>;
};

// Workbox injectManifest placeholder
// @ts-ignore
const manifest = self.__WB_MANIFEST;

// Keep track of whether WASM is initialized globally for the Service Worker
let wasmInitPromise: Promise<unknown> | null = null;
async function ensureWasmInit() {
    if (!wasmInitPromise) {
        wasmInitPromise = initWasm().catch((err) => {
            wasmInitPromise = null; // let the next download try again
            throw err;
        });
    }
    await wasmInitPromise;
}

self.addEventListener('install', () => {
    logger.info("Service Worker installing...");
    // Skip waiting to immediately activate the worker
    self.skipWaiting();
});

self.addEventListener('activate', (event) => {
    logger.info("Service Worker activating...");
    // Take control of all clients immediately
    event.waitUntil(self.clients.claim());
});

// Only downloads are answered here, and only they wait for the SDK. Everything
// else is left to the browser, which is faster than passing it through.
self.addEventListener('fetch', (event) => {
    const url = new URL(event.request.url);
    if (url.origin !== self.location.origin) return;

    const downloadMatch = url.pathname.match(/^\/rawcontent\/([a-zA-Z0-9_-]+)$/);
    if (downloadMatch) {
        event.respondWith(ensureWasmInit().then(() => handleDownloadRequest(event, downloadMatch[1], url)));
        return;
    }

    // Several files and folders as one zip
    if (url.pathname === '/rawarchive') {
        event.respondWith(ensureWasmInit().then(() => handleArchiveRequest(event, url)));
    }
});
