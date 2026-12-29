// Package thumbnail makes small pictures of files.
package thumbnail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// Side is how many pixels a thumbnail has at most on its longer side.
	Side = 512
	// MaxBytes is how big a thumbnail may be.
	MaxBytes = 1 << 20
	// maxMemory is how much a picture may take up once it is decoded.
	maxMemory = 200 << 20

	quality = 75
)

// ErrImpossible says that a file can't have a thumbnail, however often somebody tries.
var ErrImpossible = errors.New("no thumbnail can be made of this file")

// turn lets one file through at a time, because each may need a few hundred MB.
var turn = make(chan struct{}, 1)

// Make returns the thumbnail of a file, as JPEG. An error of the reader comes back as it is.
func Make(ctx context.Context, mimeType string, file io.ReadSeeker, size int64) (out []byte, err error) {
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	r := &remembering{ReadSeeker: file}
	defer func() {
		if p := recover(); p != nil {
			out, err = nil, fmt.Errorf("%w: %v", ErrImpossible, p)
		}
		if r.err != nil {
			out, err = nil, r.err
		}
	}()
	render := ofImage
	if mimeType == "application/pdf" {
		render = func(r io.ReadSeeker) (image.Image, error) { return ofPDF(ctx, r, size) }
	}
	picture, err := render(r)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, onWhite(picture), &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImpossible, err)
	}
	if b.Len() > MaxBytes {
		return nil, fmt.Errorf("%w: it would have %d bytes", ErrImpossible, b.Len())
	}
	return b.Bytes(), nil
}

// remembering keeps the error of a reader, because decoders replace it by their own.
type remembering struct {
	io.ReadSeeker
	err error
}

func (r *remembering) Read(p []byte) (int, error) {
	n, err := r.ReadSeeker.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

func ofImage(r io.ReadSeeker) (image.Image, error) {
	config, format, err := image.DecodeConfig(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImpossible, err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxMemory/bytesPerPixel(config.ColorModel) {
		return nil, fmt.Errorf("%w: it has %d × %d pixels", ErrImpossible, config.Width, config.Height)
	}
	turned := 1
	if format == "jpeg" {
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		turned = orientation(r)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	full, _, err := image.Decode(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImpossible, err)
	}
	from := full.Bounds()
	small := image.NewNRGBA(fit(from.Dx(), from.Dy()))
	draw.BiLinear.Scale(small, small.Bounds(), full, from, draw.Src, nil)
	return upright(small, turned), nil
}

func bytesPerPixel(m color.Model) int64 {
	switch m {
	case color.RGBA64Model, color.NRGBA64Model:
		return 8
	case color.GrayModel:
		return 1
	}
	return 4 // more than some have, which leaves room for what the decoder needs
}

// fit returns the size of the thumbnail of something. It is never bigger than that.
func fit(width, height int) image.Rectangle {
	if longer := max(width, height); longer > Side {
		width, height = max(1, width*Side/longer), max(1, height*Side/longer)
	}
	return image.Rect(0, 0, width, height)
}

// onWhite puts a picture on a white background, because a JPEG can't be transparent.
func onWhite(in image.Image) image.Image {
	out := image.NewRGBA(in.Bounds())
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), in, in.Bounds().Min, draw.Over)
	return out
}
