import { useState, useEffect } from 'react';
// The legacy build brings what older browsers lack, such as Safari before 18.4.
import * as pdfjsLib from 'pdfjs-dist/legacy/build/pdf.mjs';
// Vite standard way to load the worker file cleanly
import pdfWorker from 'pdfjs-dist/legacy/build/pdf.worker.min.mjs?url';
import { startPdfLoadTrace } from './pdfPerf';

// Initialize the worker globally once
pdfjsLib.GlobalWorkerOptions.workerSrc = pdfWorker;

/**
 * How PDF.js fetches the file. Every read of /rawcontent/ is a download session
 * on the server, so the aim is few requests and no wasted bytes.
 *
 * - `rangeChunkSize` is how much PDF.js asks for per range read. It need not
 *   match the 4 MiB storage chunk: the SDK serves any byte range. It trades
 *   request count against bytes read. Measured on a 24 MB, 300-page PDF (open
 *   plus pages 1-2): with a tidy page tree, 256 KiB took 3 requests and 1.0 MB
 *   while 4 MiB took 3 requests and 7.8 MB (mostly over-reading the index at
 *   the end); with the page tree spread through the file, 64 KiB took 304
 *   requests, 1 MiB took 24 and 4 MiB took 7. Each request currently costs a
 *   session init and a presign, so 1 MiB is the middle. When the SDK caches
 *   sessions a request gets cheap, and a lower value (256 KiB) is the better one.
 * - `disableStream` stops PDF.js starting a streaming read of the whole file
 *   alongside the range reads. Without it, a PDF whose index sits at the end
 *   was downloaded in full before it could open.
 * - `disableAutoFetch` stops it pulling the rest of the file in the background.
 *   Pages not yet seen are fetched when they are scrolled to.
 *
 * PDF.js only uses range reads for files over twice `rangeChunkSize` (2 MiB);
 * smaller files are fetched whole, which is a single request anyway.
 */
export const PDF_LOAD_OPTIONS = {
  rangeChunkSize: 1024 * 1024,
  disableStream: true,
  disableAutoFetch: true,
} as const;

export function usePdfDocument(fileUrl: string) {
  const [doc, setDoc] = useState<pdfjsLib.PDFDocumentProxy | null>(null);
  // The URL `doc` was loaded from. Cleanup destroys the document, so one that
  // belongs to a previous URL must never be handed out.
  const [docUrl, setDocUrl] = useState<string | null>(null);
  const [firstPageDims, setFirstPageDims] = useState<{w: number, h: number} | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<Error | null>(null);

  useEffect(() => {
    let active = true;
    let loadingTask: pdfjsLib.PDFDocumentLoadingTask | null = null;

    const loadPdf = async () => {
      try {
        setLoading(true);
        setError(null);
        const trace = startPdfLoadTrace(fileUrl, PDF_LOAD_OPTIONS);
        loadingTask = pdfjsLib.getDocument({ url: fileUrl, ...PDF_LOAD_OPTIONS });
        trace.attach(loadingTask);
        const loadedDoc = await loadingTask.promise;
        trace.opened(loadedDoc.numPages);

        if (!active) return;
        setDoc(loadedDoc);
        setDocUrl(fileUrl);

        // Fetch just the first page to get native aspect ratio/dimensions
        if (loadedDoc.numPages > 0) {
          const page1 = await loadedDoc.getPage(1);
          const viewport = page1.getViewport({ scale: 1.0 });
          if (active) {
            setFirstPageDims({ w: viewport.width, h: viewport.height });
          }
          trace.firstPage();
          page1.cleanup();
        }
      } catch (err) {
        if (!active) return;
        setError(err instanceof Error ? err : new Error(String(err)));
      } finally {
        if (active) setLoading(false);
      }
    };

    // Start on the next tick, not now. A mount that is thrown away straight
    // away (React StrictMode's double run in dev, or the preview swapping its
    // hidden copy for the visible one) is cleaned up before this fires, so it
    // never sends a request.
    const start = setTimeout(loadPdf, 0);

    return () => {
      active = false;
      clearTimeout(start);
      // Stop downloading and free the document. Without this an abandoned load
      // keeps fetching the whole file for nobody.
      loadingTask?.destroy();
    };
  }, [fileUrl]);

  const current = docUrl === fileUrl;
  return {
    doc: current ? doc : null,
    firstPageDims: current ? firstPageDims : null,
    // Until the document for this URL is in, it is loading, even if an old one is still held.
    loading: loading || (!current && !error),
    error,
  };
}
