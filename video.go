package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
)

const (
	videoFPS     = 10
	videoMaxSide = 1152
	frameBudget  = 30_000
	stillBudget  = 75_000
	minShrink    = 0.3
	videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,gif"
)

func videoTool(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err == nil {
		mise, shim := strings.CutSuffix(filepath.ToSlash(filepath.Dir(path)), "/shims")
		if !shim {
			return path, nil
		}
		if real, err := exec.LookPath(filepath.Join(mise, "installs", "ffmpeg", "latest", "bin", name)); err == nil {
			return real, nil
		}
		return path, nil
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"} {
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s not found; install ffmpeg to play videos and GIFs", name)
}

func videoInput(file string) []string {
	return []string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist", videoFormats, "-i", "file:" + file}
}

type videoInfo struct {
	width, height int
	seconds       float64
}

func probeVideo(ctx context.Context, file string) (videoInfo, error) {
	tool, err := videoTool("ffprobe")
	if err != nil {
		return videoInfo{}, err
	}
	args := append(videoInput(file), "-select_streams", "v:0", "-show_entries", "stream=width,height:stream_side_data=rotation:format=duration", "-of", "json")
	out, err := exec.CommandContext(ctx, tool, args...).Output()
	if err != nil {
		return videoInfo{}, fmt.Errorf("ffprobe cannot read %s: %w", file, err)
	}
	return parseProbe(out)
}

func parseProbe(out []byte) (videoInfo, error) {
	var found struct {
		Streams []struct {
			Width, Height int
			SideData      []struct{ Rotation float64 } `json:"side_data_list"`
		}
		Format struct{ Duration string }
	}
	if err := json.Unmarshal(out, &found); err != nil {
		return videoInfo{}, err
	}
	if len(found.Streams) == 0 || found.Streams[0].Width <= 0 || found.Streams[0].Height <= 0 {
		return videoInfo{}, errors.New("no picture in this video")
	}
	s := found.Streams[0]
	info := videoInfo{width: s.Width, height: s.Height}
	info.seconds, _ = strconv.ParseFloat(found.Format.Duration, 64)
	for _, d := range s.SideData {
		if int(d.Rotation)%180 != 0 {
			info.width, info.height = info.height, info.width
		}
	}
	return info, nil
}

func videoProbeCmd(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: video-probe <file>")
	}
	info, err := probeVideo(context.Background(), args[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%d %d %.2f\n", info.width, info.height, info.seconds)
	return err
}

func videoFramesCmd(args []string, out io.Writer) error {
	bad := errors.New("usage: video-frames <file> <width> <height> <start seconds> <plays, or 0 for one still>")
	if len(args) != 5 {
		return bad
	}
	width, werr := strconv.Atoi(args[1])
	height, herr := strconv.Atoi(args[2])
	start, serr := strconv.ParseFloat(args[3], 64)
	plays, perr := strconv.Atoi(args[4])
	if errors.Join(werr, herr, serr, perr) != nil || min(width, height) < 1 || max(width, height) > videoMaxSide || start < 0 || plays < 0 {
		return bad
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := time.Now()
	shown := 0
	fit := frameFitter{budget: frameBudget, scale: 1}
	if plays == 0 {
		fit.budget = stillBudget
	}
	for play := range max(1, plays) {
		if play > 0 {
			start = 0
		}
		n, err := streamFrames(ctx, args[0], width, height, start, plays == 0, func(i int, frame *image.NRGBA) error {
			due := first.Add(time.Duration(shown+i) * time.Second / videoFPS)
			late := time.Since(due)
			if late > time.Second/videoFPS && i > 0 {
				return nil
			}
			b, err := fit.encode(frame)
			if err != nil {
				return err
			}
			time.Sleep(time.Until(due))
			_, err = fmt.Fprintf(out, "%.2f %s\n", start+float64(i)/videoFPS, base64.StdEncoding.EncodeToString(b))
			return err
		})
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
		shown += n
	}
	return nil
}

type frameFitter struct {
	budget int
	scale  float64
}

func (f *frameFitter) encode(frame *image.NRGBA) ([]byte, error) {
	for {
		small := frame
		if f.scale < 1 {
			size := frame.Rect.Size()
			small = image.NewNRGBA(image.Rect(0, 0, max(1, int(float64(size.X)*f.scale)), max(1, int(float64(size.Y)*f.scale))))
			xdraw.ApproxBiLinear.Scale(small, small.Rect, frame, frame.Rect, xdraw.Src, nil)
		}
		var b bytes.Buffer
		if err := png.Encode(&b, toPalette(small)); err != nil {
			return nil, err
		}
		if b.Len() <= f.budget || f.scale <= minShrink {
			return b.Bytes(), nil
		}
		f.scale = max(minShrink, f.scale*min(0.95, math.Sqrt(float64(f.budget)/float64(b.Len()))*0.95))
	}
}

func streamFrames(ctx context.Context, file string, width, height int, start float64, still bool, show func(int, *image.NRGBA) error) (int, error) {
	tool, err := videoTool("ffmpeg")
	if err != nil {
		return 0, err
	}
	args := []string{"-nostdin", "-threads", "2", "-ss", strconv.FormatFloat(start, 'f', 2, 64)}
	args = append(args, videoInput(file)...)
	args = append(args, "-an", "-sn", "-vf", fmt.Sprintf("fps=%d,scale=%d:%d:flags=bilinear", videoFPS, width, height))
	if still {
		args = append(args, "-frames:v", "1")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, append(args, "-f", "rawvideo", "-pix_fmt", "rgba", "pipe:1")...)
	var said bytes.Buffer
	cmd.Stderr = &said
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	frames := bufio.NewReaderSize(pipe, width*height*4)
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i := 0; ; i++ {
		if _, err := io.ReadFull(frames, img.Pix); err != nil {
			if werr := cmd.Wait(); werr != nil && i == 0 {
				return 0, fmt.Errorf("ffmpeg cannot play %s: %s", file, strings.TrimSpace(said.String()))
			}
			return i, nil
		}
		if err := show(i, img); err != nil {
			cancel()
			cmd.Wait()
			return i, err
		}
	}
}
