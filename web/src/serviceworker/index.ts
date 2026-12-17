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
        wasmInitPromise = initWasm();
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

self.addEventListener('fetch', (event) => {
    event.respondWith((async () => {
        const url = new URL(event.request.url);

        // Ensure SDK is initialized before handling any requests
        await ensureWasmInit();

        // Route download interception requests
        const downloadMatch = url.pathname.match(/^\/rawcontent\/([a-zA-Z0-9_-]+)$/);
        if (downloadMatch) {
            const fileId = downloadMatch[1];
            return handleDownloadRequest(event, fileId, url);
        }

        // Several files and folders as one zip
        if (url.pathname === '/rawarchive') {
            return handleArchiveRequest(event, url);
        }

        // Future offline page routing can go here

        // Fallback to network
        return fetch(event.request);
    })());
});
