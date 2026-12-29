package thumbnail

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
)

var red, blue = color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}

// halves is red on the left and blue on the right.
func halves(w, h int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := red
			if x >= w/2 {
				c = blue
			}
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}

func made(t *testing.T, mimeType string, file []byte) image.Image {
	t.Helper()
	out, err := Make(t.Context(), mimeType, bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	picture, format, err := image.Decode(bytes.NewReader(out))
	if err != nil || format != "jpeg" {
		t.Fatalf("it is %q: %v", format, err)
	}
	return picture
}

func isAt(t *testing.T, picture image.Image, x, y int, want color.NRGBA) {
	t.Helper()
	r, _, b, _ := picture.At(x, y).RGBA()
	if (r > b) != (want == red) {
		t.Errorf("%v at %d, %d", picture.At(x, y), x, y)
	}
}

func encoded(t *testing.T, encode func(io.Writer) error) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := encode(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImages(t *testing.T) {
	in := halves(1024, 256)
	for mimeType, encode := range map[string]func(io.Writer) error{
		"image/png":  func(w io.Writer) error { return png.Encode(w, in) },
		"image/jpeg": func(w io.Writer) error { return jpeg.Encode(w, in, nil) },
		"image/gif":  func(w io.Writer) error { return gif.Encode(w, in, nil) },
	} {
		picture := made(t, mimeType, encoded(t, encode))
		if picture.Bounds().Size() != image.Pt(512, 128) {
			t.Errorf("%s: it has %v", mimeType, picture.Bounds())
		}
		isAt(t, picture, 100, 64, red)
		isAt(t, picture, 400, 64, blue)
	}

	small := encoded(t, func(w io.Writer) error { return png.Encode(w, halves(20, 10)) })
	if got := made(t, "image/png", small).Bounds().Size(); got != image.Pt(20, 10) {
		t.Errorf("a small picture became %v", got)
	}
	thin := encoded(t, func(w io.Writer) error { return png.Encode(w, halves(2000, 1)) })
	if got := made(t, "image/png", thin).Bounds().Size(); got != image.Pt(512, 1) {
		t.Errorf("a thin picture became %v", got)
	}
}

// withOrientation adds what a camera says about how it was held.
func withOrientation(file []byte, orientation uint16, order binary.AppendByteOrder, mark string) []byte {
	exif := append([]byte("Exif\x00\x00"), mark...)
	exif = order.AppendUint16(exif, 42)
	exif = order.AppendUint32(exif, 8)
	exif = order.AppendUint16(exif, 1)
	exif = order.AppendUint16(exif, 0x0112)
	exif = order.AppendUint16(exif, 3)
	exif = order.AppendUint32(exif, 1)
	exif = order.AppendUint16(exif, orientation)
	exif = append(exif, 0, 0, 0, 0, 0, 0)
	out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1}, binary.BigEndian.AppendUint16(nil, uint16(len(exif)+2))...)
	return append(append(out, exif...), file[2:]...)
}

func TestPhotosAreUpright(t *testing.T) {
	file := encoded(t, func(w io.Writer) error { return jpeg.Encode(w, halves(100, 50), nil) })
	for orientation, want := range map[uint16]struct {
		size image.Point
		red  image.Point // a place that is red
		blue image.Point
	}{
		1: {image.Pt(100, 50), image.Pt(10, 25), image.Pt(90, 25)},
		3: {image.Pt(100, 50), image.Pt(90, 25), image.Pt(10, 25)},
		6: {image.Pt(50, 100), image.Pt(25, 10), image.Pt(25, 90)},
		8: {image.Pt(50, 100), image.Pt(25, 90), image.Pt(25, 10)},
		9: {image.Pt(100, 50), image.Pt(10, 25), image.Pt(90, 25)}, // there is no such thing
	} {
		for _, camera := range [][]byte{
			withOrientation(file, orientation, binary.BigEndian, "MM"), withOrientation(file, orientation, binary.LittleEndian, "II"),
		} {
			picture := made(t, "image/jpeg", camera)
			if picture.Bounds().Size() != want.size {
				t.Errorf("orientation %d: it has %v", orientation, picture.Bounds())
				continue
			}
			isAt(t, picture, want.red.X, want.red.Y, red)
			isAt(t, picture, want.blue.X, want.blue.Y, blue)
		}
	}
}

// All eight orientations, on a picture whose corners differ.
func TestUpright(t *testing.T) {
	in := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		in.Pix[i*4] = uint8(i)
	}
	for orientation, want := range map[int][]uint8{
		1: {0, 1, 2, 3, 4, 5}, 2: {2, 1, 0, 5, 4, 3}, 3: {5, 4, 3, 2, 1, 0}, 4: {3, 4, 5, 0, 1, 2},
		5: {0, 3, 1, 4, 2, 5}, 6: {3, 0, 4, 1, 5, 2}, 7: {5, 2, 4, 1, 3, 0}, 8: {2, 5, 1, 4, 0, 3},
	} {
		out := upright(in, orientation)
		for i, w := range want {
			if out.Pix[i*4] != w {
				t.Errorf("orientation %d: pixel %d is %d, want %d", orientation, i, out.Pix[i*4], w)
			}
		}
	}
}

// pdf has one page that is red on the left and blue on the right.
func pdf(w, h int) []byte {
	draw := fmt.Sprintf("1 0 0 rg 0 0 %d %d re f 0 0 1 rg %d 0 %d %d re f", w/2, h, w/2, w/2, h)
	objects := []string{
		"<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R]/Count 1>>",
		fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 %d %d]/Contents 4 0 R>>", w, h),
		fmt.Sprintf("<</Length %d>>stream\n%s\nendstream", len(draw), draw),
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	xref := "0000000000 65535 f \n"
	for i, o := range objects {
		xref += fmt.Sprintf("%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n%strailer<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF", len(objects)+1, xref, len(objects)+1, at)
	return []byte(b.String())
}

func TestPDFs(t *testing.T) {
	for range 2 { // the second one uses the same PDFium
		picture := made(t, "application/pdf", pdf(600, 800))
		if size := picture.Bounds().Size(); size != image.Pt(384, 512) {
			t.Errorf("it has %v", size)
		}
		isAt(t, picture, 50, 250, red)
		isAt(t, picture, 330, 250, blue)
	}
}

func TestFilesWithoutThumbnail(t *testing.T) {
	huge := encoded(t, func(w io.Writer) error { return png.Encode(w, halves(1, 1)) })
	binary.BigEndian.PutUint32(huge[16:], 100_000) // its width, which makes the checksum wrong too
	picture := encoded(t, func(w io.Writer) error { return jpeg.Encode(w, halves(500, 500), nil) })
	for name, file := range map[string]struct {
		mimeType string
		data     []byte
	}{
		"text":          {"image/png", []byte("not a picture")},
		"half a photo":  {"image/jpeg", picture[:len(picture)/2]},
		"a huge one":    {"image/png", huge},
		"no PDF":        {"application/pdf", []byte("not a PDF")},
		"an empty PDF":  {"application/pdf", []byte("%PDF-1.4\n%%EOF")},
		"another type":  {"text/plain", []byte("hello")},
		"bad Exif data": {"image/jpeg", []byte("\xFF\xD8\xFF\xE1\x00\x10Exif\x00\x00II*\x00\xFF\xFF\xFF\xFF")},
	} {
		if _, err := Make(t.Context(), file.mimeType, bytes.NewReader(file.data), int64(len(file.data))); !errors.Is(err, ErrImpossible) {
			t.Errorf("%s: %v", name, err)
		}
	}
	made(t, "application/pdf", pdf(100, 100)) // none of them broke PDFium
}

func TestLimitOfPixels(t *testing.T) {
	for _, c := range []struct {
		model color.Model
		bytes int64
	}{{color.YCbCrModel, 4}, {color.NRGBA64Model, 8}, {color.GrayModel, 1}, {color.Palette{}, 4}} {
		if got := bytesPerPixel(c.model); got != c.bytes {
			t.Errorf("%d bytes, want %d", got, c.bytes)
		}
	}
}

var errStorage = errors.New("storage is down")

type failing struct{ *bytes.Reader }

func (f failing) Read(p []byte) (int, error) {
	if at, _ := f.Seek(0, io.SeekCurrent); at > 0 {
		return 0, errStorage
	}
	return f.Reader.Read(p[:min(len(p), 100)])
}

// Trying again may help if the file couldn't be read, so that isn't its own fault.
func TestStorageFails(t *testing.T) {
	photo := encoded(t, func(w io.Writer) error { return jpeg.Encode(w, halves(500, 500), nil) })
	for mimeType, file := range map[string][]byte{"image/jpeg": photo, "application/pdf": pdf(600, 800)} {
		_, err := Make(t.Context(), mimeType, failing{bytes.NewReader(file)}, int64(len(file)))
		if !errors.Is(err, errStorage) || errors.Is(err, ErrImpossible) {
			t.Errorf("%s: %v", mimeType, err)
		}
	}
	made(t, "application/pdf", pdf(100, 100))
}

func TestTransparentPicturesAreOnWhite(t *testing.T) {
	file := encoded(t, func(w io.Writer) error { return png.Encode(w, image.NewNRGBA(image.Rect(0, 0, 20, 20))) })
	if r, g, b, _ := made(t, "image/png", file).At(10, 10).RGBA(); min(r, g, b) < 0xF000 {
		t.Errorf("it is on %d, %d, %d", r, g, b)
	}
}

// A WebP picture of one pixel, which Go can only read.
func TestWebP(t *testing.T) {
	file, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	if got := made(t, "image/webp", file).Bounds().Size(); got != image.Pt(1, 1) {
		t.Errorf("it has %v", got)
	}
}
