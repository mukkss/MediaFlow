package converter

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/mukkss/MediaFlow/internal/detector"
	"github.com/mukkss/MediaFlow/internal/sysproc"
)

var (
	encoderCacheMu sync.Mutex
	encoderCache   = make(map[string]string)
)

// VideoConverter handles video re-encoding using FFmpeg.
type VideoConverter struct{}

// NewVideoConverter creates a new video converter.
func NewVideoConverter() *VideoConverter {
	return &VideoConverter{}
}

func (v *VideoConverter) CanConvert(info *detector.MediaInfo) bool {
	return info.Category == detector.CategoryVideo
}

// FindFFmpegBinary locates ffmpeg in custom path, bundled app folder, or system PATH.
func FindFFmpegBinary(configuredPath string) string {
	if configuredPath != "" {
		if _, err := os.Stat(configuredPath); err == nil {
			return configuredPath
		}
	}

	if execPath, err := os.Executable(); err == nil {
		appDir := filepath.Dir(execPath)
		candidates := []string{
			filepath.Join(appDir, "ffmpeg", "ffmpeg.exe"),
			filepath.Join(appDir, "ffmpeg.exe"),
			filepath.Join(appDir, "ffmpeg", "ffmpeg"),
			filepath.Join(appDir, "ffmpeg"),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}

	if path, err := exec.LookPath("ffmpeg"); err == nil {
		return path
	}

	return "ffmpeg"
}

// detectH264Encoder selects the best available H.264 encoder for the given FFmpeg binary.
// Prefers libx264 (GPL builds), then h264_mf and libopenh264 (Windows LGPL builds).
func detectH264Encoder(ctx context.Context, ffmpegBin string) string {
	encoderCacheMu.Lock()
	if enc, ok := encoderCache[ffmpegBin]; ok {
		encoderCacheMu.Unlock()
		return enc
	}
	encoderCacheMu.Unlock()

	cmd := exec.CommandContext(ctx, ffmpegBin, "-hide_banner", "-encoders")
	sysproc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "libx264"
	}

	encodersOut := string(out)
	selected := "libx264"
	switch {
	case strings.Contains(encodersOut, " libx264 "):
		selected = "libx264"
	case strings.Contains(encodersOut, " h264_mf "):
		selected = "h264_mf"
	case strings.Contains(encodersOut, " libopenh264 "):
		selected = "libopenh264"
	}

	encoderCacheMu.Lock()
	encoderCache[ffmpegBin] = selected
	encoderCacheMu.Unlock()
	return selected
}

func appendH264VideoArgs(args []string, encoder string, crf int, preset string) []string {
	switch encoder {
	case "h264_mf":
		// Windows Media Foundation expects quality 1-100 (higher = better).
		quality := 100 - crf*2
		if quality < 20 {
			quality = 20
		} else if quality > 95 {
			quality = 95
		}
		return append(args,
			"-c:v", "h264_mf",
			"-rate_control", "quality",
			"-quality", strconv.Itoa(quality),
			"-pix_fmt", "yuv420p",
		)
	case "libopenh264":
		// Cisco OpenH264 (LGPL/BSD compatible) uses target bitrate instead of CRF.
		bitrate := "5M"
		switch {
		case crf <= 18:
			bitrate = "8M"
		case crf <= 21:
			bitrate = "5M"
		case crf <= 24:
			bitrate = "3M"
		default:
			bitrate = "2M"
		}
		return append(args,
			"-c:v", "libopenh264",
			"-b:v", bitrate,
			"-pix_fmt", "yuv420p",
		)
	default:
		return append(args,
			"-c:v", "libx264",
			"-crf", strconv.Itoa(crf),
			"-preset", preset,
			"-pix_fmt", "yuv420p",
		)
	}
}

// Convert executes FFmpeg to convert the input video to a phone-compatible MP4.
func (v *VideoConverter) Convert(ctx context.Context, sourcePath, destPath string, info *detector.MediaInfo, opts *Options) error {
	ffmpegBin := FindFFmpegBinary(opts.FFmpegPath)

	crf := opts.VideoCRF
	if crf <= 0 {
		crf = 20
	}

	preset := opts.VideoPreset
	if preset == "" {
		preset = "fast"
	}

	audioBitrate := opts.AudioBitrate
	if audioBitrate == "" {
		audioBitrate = "192k"
	}

	encoder := detectH264Encoder(ctx, ffmpegBin)

	args := []string{
		"-y",             // Overwrite destination if exists
		"-i", sourcePath, // Input file
		"-map", "0:v:0",  // First video stream
		"-map", "0:a:0?", // First audio stream if present (safe when absent)
	}
	args = appendH264VideoArgs(args, encoder, crf, preset)
	args = append(args,
		"-movflags", "+faststart",
		"-c:a", "aac", "-b:a", audioBitrate,
		"-f", "mp4", destPath,
	)

	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	sysproc.HideWindow(cmd)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errStr := stderr.String()
		if len(errStr) > 500 {
			errStr = errStr[len(errStr)-500:]
		}
		return fmt.Errorf("ffmpeg error converting %s (encoder=%s): %w (details: %s)", filepath.Base(sourcePath), encoder, err, strings.TrimSpace(errStr))
	}

	return nil
}
