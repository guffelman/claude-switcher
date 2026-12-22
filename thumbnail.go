package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"strconv"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const maxPicturePixels = 100_000_000

// jpegOrientation reads the EXIF orientation of a JPEG, or 1 when it has none.
func jpegOrientation(b []byte) int {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for b = b[2:]; len(b) >= 4 && b[0] == 0xFF && b[1] != 0xDA; {
		n := int(binary.BigEndian.Uint16(b[2:])) + 2
		if n < 4 || n > len(b) {
			return 1
		}
		if b[1] == 0xE1 && bytes.HasPrefix(b[4:n], []byte("Exif\x00\x00")) {
			return tiffOrientation(b[10:n])
		}
		b = b[n:]
	}
	return 1
}

func tiffOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.LittleEndian
	if b[0] == 'M' {
		order = binary.BigEndian
	}
	at := int64(order.Uint32(b[4:]))
	if at+2 > int64(len(b)) {
		return 1
	}
	entries := b[at+2:]
	for range order.Uint16(b[at:]) {
		if len(entries) < 12 {
			return 1
		}
		if order.Uint16(entries) == 0x0112 {
			if v := int(order.Uint16(entries[8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
		entries = entries[12:]
	}
	return 1
}

// upright undoes an EXIF orientation.
func upright(src *image.NRGBA, orientation int) *image.NRGBA {
	if orientation == 1 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	size := image.Rect(0, 0, w, h)
	if orientation >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	out := image.NewNRGBA(size)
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
			out.SetNRGBA(toX, toY, src.NRGBAAt(x, y))
		}
	}
	return out
}

// thumbnail implements the internal `thumbnail` command of the inline-images mod.
// With a file it prints the upright width and height; with a side and an output
// path as well, it writes an upright PNG whose longer side is at most that many pixels.
func thumbnail(args []string, out io.Writer) error {
	if len(args) != 1 && len(args) != 3 {
		return errors.New("usage: thumbnail <file> [<side> <out>]")
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	info, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if info.Width <= 0 || info.Height <= 0 || info.Width > maxPicturePixels/info.Height {
		return fmt.Errorf("%dx%d is not a size this can draw", info.Width, info.Height)
	}
	orientation := jpegOrientation(b)
	if len(args) == 1 {
		w, h := info.Width, info.Height
		if orientation >= 5 {
			w, h = h, w
		}
		_, err := fmt.Fprintln(out, w, h)
		return err
	}

	side, err := strconv.Atoi(args[1])
	if err != nil || side < 1 {
		return fmt.Errorf("bad side %q", args[1])
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return err
	}
	scale := min(1, float64(side)/float64(max(info.Width, info.Height)))
	small := image.NewNRGBA(image.Rect(0, 0, max(1, int(float64(info.Width)*scale+0.5)), max(1, int(float64(info.Height)*scale+0.5))))
	xdraw.CatmullRom.Scale(small, small.Rect, src, src.Bounds(), draw.Src, nil)

	var made bytes.Buffer
	if err := png.Encode(&made, upright(small, orientation)); err != nil {
		return err
	}
	return os.WriteFile(args[2], made.Bytes(), 0o600)
}
