import type { PDFDocumentProxy } from 'pdfjs-dist/legacy/build/pdf.mjs';

/** The table of contents of a PDF. */
export type PdfOutline = Awaited<ReturnType<PDFDocumentProxy['getOutline']>>;

/** Where a link in a PDF goes: a name, or the place itself. */
export type PdfDestination = PdfOutline[number]['dest'];
