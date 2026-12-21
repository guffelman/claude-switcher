package main

import (
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func writePNG(t *testing.T, path string, img image.Image) int64 {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func readPNG(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func gap(a, b color.Color) int {
	x, y := color.NRGBAModel.Convert(a).(color.NRGBA), color.NRGBAModel.Convert(b).(color.NRGBA)
	most := 0
	for _, d := range []int{int(x.R) - int(y.R), int(x.G) - int(y.G), int(x.B) - int(y.B), int(x.A) - int(y.A)} {
		most = max(most, d, -d)
	}
	return most
}

func TestPNGPaletteShrinksAndStaysClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	rng := rand.New(rand.NewPCG(1, 2))
	img := image.NewNRGBA(image.Rect(0, 0, 200, 120))
	for y := range 120 {
		for x := range 200 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x + rng.IntN(8)), uint8(y*2 + rng.IntN(8)), uint8(rng.IntN(32)), 255})
		}
	}
	before := writePNG(t, path, img)
	if err := pngPalette([]string{path}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() >= before {
		t.Errorf("size %d, was %d", st.Size(), before)
	}
	got := readPNG(t, path)
	if got.Bounds() != img.Bounds() {
		t.Fatalf("bounds %v", got.Bounds())
	}
	if p, ok := got.(*image.Paletted); !ok || len(p.Palette) > paletteColors {
		t.Fatalf("not a palette of at most %d: %T", paletteColors, got)
	}
	for y := range 120 {
		for x := range 200 {
			if d := gap(img.At(x, y), got.At(x, y)); d > 32 {
				t.Fatalf("%d,%d is off by %d", x, y, d)
			}
		}
	}
}

func TestPNGPaletteKeepsFewColorsAndClearPixels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	colors := []color.NRGBA{{255, 255, 255, 255}, {13, 17, 23, 255}, {200, 30, 40, 255}, {0, 0, 0, 0}}
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range 64 {
		img.SetNRGBA(i%8, i/8, colors[i%len(colors)])
	}
	writePNG(t, path, img)
	if err := pngPalette([]string{path}); err != nil {
		t.Fatal(err)
	}
	got := readPNG(t, path)
	for i := range 64 {
		if d := gap(colors[i%len(colors)], got.At(i%8, i/8)); d != 0 {
			t.Errorf("pixel %d is off by %d", i, d)
		}
	}
}

func TestPNGPaletteLeavesABadFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pngPalette([]string{path}); err == nil {
		t.Error("no error")
	}
	if b, _ := os.ReadFile(path); string(b) != "not a png" {
		t.Errorf("file changed to %q", b)
	}
	if err := pngPalette(nil); err == nil {
		t.Error("no usage error")
	}
}

func TestPNGPaletteNeverGrowsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	img := image.NewNRGBA(image.Rect(0, 0, 256, 128))
	for y := range 128 {
		for x := range 256 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y * 2), uint8(x + y), 255})
		}
	}
	before := writePNG(t, path, img)
	if err := pngPalette([]string{path}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() > before {
		t.Errorf("size %v, was %d (%v)", st.Size(), before, err)
	}
	readPNG(t, path)
}
