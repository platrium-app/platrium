package thumbnail

import (
	"bufio"
	"encoding/binary"
	"image"
	"io"
)

// orientation returns how a JPEG has to be turned, from 1 to 8 as Exif counts it, where 1 is
// not at all. Phones store photos as the sensor saw them, and say this along with it.
func orientation(file io.Reader) int {
	r := bufio.NewReader(file)
	if _, err := r.Discard(2); err != nil {
		return 1
	}
	for {
		var head [4]byte // the marker of a segment, and its length
		if _, err := io.ReadFull(r, head[:]); err != nil || head[0] != 0xFF || head[1] == 0xDA {
			return 1
		}
		length := int(binary.BigEndian.Uint16(head[2:])) - 2
		if length < 0 {
			return 1
		}
		if head[1] != 0xE1 {
			if _, err := r.Discard(length); err != nil {
				return 1
			}
			continue
		}
		segment := make([]byte, length)
		if _, err := io.ReadFull(r, segment); err != nil {
			return 1
		}
		if len(segment) > 14 && string(segment[:6]) == "Exif\x00\x00" {
			return exifOrientation(segment[6:])
		}
	}
}

func exifOrientation(b []byte) int {
	var order binary.ByteOrder = binary.BigEndian
	if string(b[:2]) == "II" {
		order = binary.LittleEndian
	}
	at := int64(order.Uint32(b[4:]))
	if at+2 > int64(len(b)) {
		return 1
	}
	count := int64(order.Uint16(b[at:]))
	for entry := at + 2; count > 0 && entry+12 <= int64(len(b)); entry, count = entry+12, count-1 {
		if order.Uint16(b[entry:]) != 0x0112 {
			continue
		}
		if o := int(order.Uint16(b[entry+8:])); o >= 1 && o <= 8 {
			return o
		}
	}
	return 1
}

// upright turns a picture as its orientation says.
func upright(in *image.NRGBA, orientation int) *image.NRGBA {
	if orientation <= 1 {
		return in
	}
	w, h := in.Rect.Dx(), in.Rect.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	if orientation >= 5 {
		out = image.NewNRGBA(image.Rect(0, 0, h, w))
	}
	for y := range h {
		for x := range w {
			toX, toY := x, y
			switch orientation {
			case 2:
				toX = w - 1 - x
			case 3:
				toX, toY = w-1-x, h-1-y
			case 4:
				toY = h - 1 - y
			case 5:
				toX, toY = y, x
			case 6:
				toX, toY = h-1-y, x
			case 7:
				toX, toY = h-1-y, w-1-x
			case 8:
				toX, toY = y, w-1-x
			}
			copy(out.Pix[out.PixOffset(toX, toY):], in.Pix[in.PixOffset(x, y):][:4])
		}
	}
	return out
}
