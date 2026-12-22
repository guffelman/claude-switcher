package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// writePhoto saves a 40x20 JPEG, red on the left and blue on the right, tagged with an orientation.
func writePhoto(t *testing.T, path string, orientation byte) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := range 20 {
		for x := range 40 {
			c := color.NRGBA{255, 0, 0, 255}
			if x >= 20 {
				c = color.NRGBA{0, 0, 255, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	exif := append([]byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00"), orientation, 0, 0, 0, 0, 0, 0)
	file := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	if err := os.WriteFile(path, append(file, b.Bytes()[2:]...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestThumbnailTurnsPhotosUpright(t *testing.T) {
	red, blue := color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 255}
	for orientation, want := range map[byte]struct {
		size       string
		w, h       int
		start, end color.NRGBA
	}{
		1: {"40 20\n", 20, 10, red, blue},
		2: {"40 20\n", 20, 10, blue, red},
		3: {"40 20\n", 20, 10, blue, red},
		4: {"40 20\n", 20, 10, red, blue},
		5: {"20 40\n", 10, 20, red, blue},
		6: {"20 40\n", 10, 20, red, blue},
		7: {"20 40\n", 10, 20, blue, red},
		8: {"20 40\n", 10, 20, blue, red},
	} {
		t.Run(strconv.Itoa(int(orientation)), func(t *testing.T) {
			dir := t.TempDir()
			in, made := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.png")
			writePhoto(t, in, orientation)
			var out bytes.Buffer
			if err := thumbnail([]string{in}, &out); err != nil || out.String() != want.size {
				t.Fatalf("size %q, %v", out.String(), err)
			}
			if err := thumbnail([]string{in, "20", made}, &out); err != nil {
				t.Fatal(err)
			}
			img := readPNG(t, made)
			if img.Bounds().Dx() != want.w || img.Bounds().Dy() != want.h {
				t.Fatalf("bounds %v", img.Bounds())
			}
			if d := gap(img.At(1, 1), want.start); d > 40 {
				t.Errorf("first corner is %v", img.At(1, 1))
			}
			if d := gap(img.At(want.w-2, want.h-2), want.end); d > 40 {
				t.Errorf("last corner is %v", img.At(want.w-2, want.h-2))
			}
		})
	}
}

func TestThumbnailNeverEnlargesAndKeepsClearPixels(t *testing.T) {
	dir := t.TempDir()
	in, made := filepath.Join(dir, "a.png"), filepath.Join(dir, "b.png")
	writePNG(t, in, image.NewNRGBA(image.Rect(0, 0, 8, 6)))
	if err := thumbnail([]string{in, "500", made}, nil); err != nil {
		t.Fatal(err)
	}
	img := readPNG(t, made)
	if img.Bounds() != image.Rect(0, 0, 8, 6) {
		t.Errorf("bounds %v", img.Bounds())
	}
	if _, _, _, a := img.At(3, 3).RGBA(); a != 0 {
		t.Errorf("alpha %d", a)
	}
}

func TestThumbnailRefusesBadInput(t *testing.T) {
	dir := t.TempDir()
	bad, good := filepath.Join(dir, "bad.png"), filepath.Join(dir, "good.png")
	if err := os.WriteFile(bad, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	writePNG(t, good, image.NewNRGBA(image.Rect(0, 0, 2, 2)))
	for _, args := range [][]string{nil, {bad}, {good, "0", bad}, {good, "x", bad}, {filepath.Join(dir, "gone.png")}} {
		if err := thumbnail(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	for _, b := range []string{"\xff\xd8\xff\xe1", "\xff\xd8\xff\xe1\x00\x0aExif\x00\x00", "\xff\xd8\xff\xe1\x00\x10Exif\x00\x00MM\x00\x2a\xff\xff\xff\xff"} {
		if got := jpegOrientation([]byte(b)); got != 1 {
			t.Errorf("%q: orientation %d", b, got)
		}
	}
}
