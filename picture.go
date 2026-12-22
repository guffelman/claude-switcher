package main

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"slices"
)

const paletteColors = 128

// shade is a group of pixels whose colors are nearly the same.
type shade struct {
	pixels int
	sum    [4]int
	index  uint8
}

func (s *shade) mean(channel int) int { return s.sum[channel] / s.pixels }

func shadeKey(p []uint8) int {
	return int(p[0]>>3)<<13 | int(p[1]>>3)<<8 | int(p[2]>>3)<<3 | int(p[3]>>5)
}

// box is a set of shades that will share one palette color.
type box struct {
	shades  []*shade
	pixels  int
	channel int // the channel its shades differ most in
	spread  int // by how much
}

func newBox(shades []*shade) box {
	b := box{shades: shades}
	low, high := [4]int{255, 255, 255, 255}, [4]int{}
	for _, s := range shades {
		b.pixels += s.pixels
		for c := range 4 {
			low[c], high[c] = min(low[c], s.mean(c)), max(high[c], s.mean(c))
		}
	}
	for c := range 4 {
		if high[c]-low[c] > b.spread {
			b.channel, b.spread = c, high[c]-low[c]
		}
	}
	return b
}

// halve splits a box at the middle pixel along its widest channel.
func (b box) halve() (box, box) {
	slices.SortFunc(b.shades, func(x, y *shade) int { return cmp.Compare(x.mean(b.channel), y.mean(b.channel)) })
	seen, at := b.shades[0].pixels, 1
	for at < len(b.shades)-1 && seen+b.shades[at].pixels <= b.pixels/2 {
		seen += b.shades[at].pixels
		at++
	}
	return newBox(b.shades[:at]), newBox(b.shades[at:])
}

// toPalette redraws a picture with at most paletteColors colors, by median cut.
func toPalette(src image.Image) *image.Paletted {
	b := src.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(img, img.Rect, src, b.Min, draw.Src)

	shades := make([]*shade, 1<<18)
	var used []*shade
	for i := 0; i < len(img.Pix); i += 4 {
		p := img.Pix[i : i+4]
		key := shadeKey(p)
		if shades[key] == nil {
			shades[key] = &shade{}
			used = append(used, shades[key])
		}
		shades[key].pixels++
		for c := range 4 {
			shades[key].sum[c] += int(p[c])
		}
	}

	boxes := []box{newBox(used)}
	for len(boxes) < paletteColors {
		pick, most := -1, 0
		for i, b := range boxes {
			if b.spread*b.pixels > most {
				pick, most = i, b.spread*b.pixels
			}
		}
		if pick < 0 {
			break
		}
		left, right := boxes[pick].halve()
		boxes[pick] = left
		boxes = append(boxes, right)
	}

	palette := make(color.Palette, len(boxes))
	for i, b := range boxes {
		var sum [4]int
		for _, s := range b.shades {
			s.index = uint8(i)
			for c := range 4 {
				sum[c] += s.sum[c]
			}
		}
		n := max(1, b.pixels)
		palette[i] = color.NRGBA{uint8(sum[0] / n), uint8(sum[1] / n), uint8(sum[2] / n), uint8(sum[3] / n)}
	}

	out := image.NewPaletted(img.Rect, palette)
	for i := range out.Pix {
		out.Pix[i] = shades[shadeKey(img.Pix[i*4:i*4+4])].index
	}
	return out
}

// pngPalette implements the internal `png-palette` command of the inline-images
// mod: it rewrites a PNG in place with a small palette, unless that would take more bytes.
func pngPalette(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: png-palette <file>")
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return err
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&out, toPalette(img)); err != nil {
		return err
	}
	if out.Len() >= len(b) {
		return nil
	}
	return os.WriteFile(args[0], out.Bytes(), 0o600)
}
