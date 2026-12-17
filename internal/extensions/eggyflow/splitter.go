package eggyflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FFmpegSplitter is the production Splitter: it probes ffmpeg at construction
// and decodes the saved recording into ~2 minute 16 kHz mono WAV parts for the
// speech provider. Paths are Eggy-generated; no request text becomes an
// argument.
type FFmpegSplitter struct {
	ffmpeg  string
	ffprobe string
}

// NewFFmpegSplitter checks whether ffmpeg is available. A missing binary is
// not a startup failure: recordings still save and play, and transcription
// reports the actionable error when attempted.
func NewFFmpegSplitter() *FFmpegSplitter {
	ffmpeg, _ := exec.LookPath("ffmpeg")
	ffprobe, _ := exec.LookPath("ffprobe")
	return &FFmpegSplitter{ffmpeg: ffmpeg, ffprobe: ffprobe}
}

func (f *FFmpegSplitter) Available() bool { return f != nil && f.ffmpeg != "" }

func (f *FFmpegSplitter) Split(ctx context.Context, inputPath, outDir string, seconds int) ([]AudioPart, error) {
	if !f.Available() {
		return nil, errors.New("ffmpeg is not installed on this server")
	}
	if seconds <= 0 {
		seconds = defaultPartSeconds
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, err
	}
	matches, _ := filepath.Glob(filepath.Join(outDir, "part-*.wav"))
	for _, match := range matches {
		_ = os.Remove(match)
	}
	output := filepath.Join(outDir, "part-%04d.wav")
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", inputPath,
		"-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
		"-f", "segment", "-segment_time", strconv.Itoa(seconds), "-reset_timestamps", "1",
		output,
	}
	cmd := exec.CommandContext(ctx, f.ffmpeg, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 400 {
			message = message[:400]
		}
		return nil, fmt.Errorf("ffmpeg split failed: %w: %s", err, message)
	}
	matches, _ = filepath.Glob(filepath.Join(outDir, "part-*.wav"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return nil, errors.New("ffmpeg produced no audio parts")
	}
	parts := make([]AudioPart, 0, len(matches))
	var startMS int64
	for i, path := range matches {
		duration := float64(seconds)
		if f.ffprobe != "" {
			if d, err := f.probeDuration(ctx, path); err == nil && d > 0 {
				duration = d
			}
		}
		endMS := startMS + int64(duration*1000)
		parts = append(parts, AudioPart{Index: i, StartMS: startMS, EndMS: endMS})
		startMS = endMS
	}
	return parts, nil
}

func (f *FFmpegSplitter) probeDuration(ctx context.Context, path string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, f.ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
}
