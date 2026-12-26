package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParseProbeTurnsPhoneVideoUpright(t *testing.T) {
	got, err := parseProbe([]byte(`{"streams":[{"width":1920,"height":1080,"side_data_list":[{"rotation":-90}]}],"format":{"duration":"12.5"}}`))
	if err != nil || got != (videoInfo{1080, 1920, 12.5}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := parseProbe([]byte(`{"streams":[],"format":{}}`)); err == nil {
		t.Error("a file with no picture should fail")
	}
}

func TestFramesStayInsideTheirBudget(t *testing.T) {
	noise := image.NewNRGBA(image.Rect(0, 0, 640, 360))
	rand.New(rand.NewSource(1)).Read(noise.Pix)
	for i := 3; i < len(noise.Pix); i += 4 {
		noise.Pix[i] = 255
	}
	fit := frameFitter{budget: frameBudget, scale: 1}
	b, err := fit.encode(noise)
	must(t, err)
	if len(b) > frameBudget {
		t.Errorf("%d bytes at scale %.2f, want at most %d", len(b), fit.scale, frameBudget)
	}
	plain := frameFitter{budget: frameBudget, scale: 1}
	b, err = plain.encode(image.NewNRGBA(image.Rect(0, 0, 640, 360)))
	must(t, err)
	if img, err := png.Decode(bytes.NewReader(b)); err != nil || img.Bounds().Dx() != 640 {
		t.Errorf("an easy frame should keep its size: %v", err)
	}
}

func TestVideoToolLooksBehindMiseShims(t *testing.T) {
	dir := t.TempDir()
	shim, real := filepath.Join(dir, "shims"), filepath.Join(dir, "installs", "ffmpeg", "latest", "bin")
	name := "ffmpeg"
	if filepath.Separator == '\\' {
		name += ".exe"
	}
	for _, d := range []string{shim, real} {
		must(t, os.MkdirAll(d, 0o700))
		must(t, os.WriteFile(filepath.Join(d, name), nil, 0o700))
	}
	t.Setenv("PATH", shim)
	if got, err := videoTool("ffmpeg"); err != nil || filepath.Dir(got) != real {
		t.Errorf("videoTool = %q, %v", got, err)
	}
}

func TestVideoFramesRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "0", "10", "0", "1"}, {"a", "10", "9999", "0", "1"}, {"a", "10", "10", "-1", "1"}, {"a", "x", "10", "0", "1"}} {
		if videoFramesCmd(args, io.Discard) == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if tool, err := videoTool("ffprobe"); err != nil || exec.Command(tool, "-version").Run() != nil {
		t.Skip("no ffmpeg here")
	}
	trap := filepath.Join(t.TempDir(), "trap.mp4")
	must(t, os.WriteFile(trap, []byte("#EXTM3U\n#EXTINF:1,\nfile:///etc/hosts\n"), 0o600))
	if videoProbeCmd([]string{trap}, io.Discard) == nil {
		t.Error("a playlist posing as a video was opened")
	}
}
