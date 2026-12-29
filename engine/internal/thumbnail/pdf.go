package thumbnail

import (
	"context"
	"fmt"
	"image"
	"io"
	"runtime/debug"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const (
	// pdfMemory is how much PDFium may use for one file, in pages of 64 KiB.
	pdfMemory = 256 << 20 >> 16
	// pdfTimeout is how long one page may take, together with reading the file.
	pdfTimeout = 2 * time.Minute
)

// startPDFium starts PDFium with the first PDF, and keeps it. That takes seconds and about 300 MB,
// most of which is free again afterwards.
//
// It runs in WebAssembly, and can reach neither the files of the server nor the network.
var startPDFium = sync.OnceValues(func() (pdfium.Pool, error) {
	defer debug.FreeOSMemory()
	return webassembly.Init(webassembly.Config{
		MaxIdle: 1, MaxTotal: 1, FSConfig: wazero.NewFSConfig(), Stdout: io.Discard, Stderr: io.Discard,
		RuntimeConfig: wazero.NewRuntimeConfig().WithMemoryLimitPages(pdfMemory).WithCloseOnContextDone(true).
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling),
	})
})

// ofPDF returns the first page.
func ofPDF(ctx context.Context, r io.ReadSeeker, size int64) (image.Image, error) {
	pool, err := startPDFium()
	if err != nil {
		return nil, fmt.Errorf("failed to start PDFium: %w", err)
	}
	limited, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	in, err := pool.GetInstanceWithContext(limited)
	if err != nil {
		return nil, fmt.Errorf("failed to start PDFium: %w", err)
	}
	ended := context.AfterFunc(limited, func() { _ = in.Kill() })
	defer func() {
		if ended() {
			_ = in.Close()
		}
	}()

	picture, err := firstPage(in, r, size)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrImpossible, err)
	}
	return picture, nil
}

func firstPage(in pdfium.Pdfium, r io.ReadSeeker, size int64) (image.Image, error) {
	doc, err := in.OpenDocument(&requests.OpenDocument{FileReader: r, FileReaderSize: size})
	if err != nil {
		return nil, err
	}
	page, err := in.RenderPageInPixels(&requests.RenderPageInPixels{
		Width: Side, Height: Side, Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document}},
	})
	if err != nil {
		return nil, err
	}
	defer page.Cleanup()
	// Its pixels are in the memory of PDFium, which is gone after this.
	out := image.NewNRGBA(page.Result.Image.Bounds())
	copy(out.Pix, page.Result.Image.Pix)
	return out, nil
}
