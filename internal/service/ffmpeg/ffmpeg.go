package ffmpeg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mattn/go-shellwords"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service"
)

type Service struct {
}

func NewService() *Service {
	return &Service{}
}

type FFmpegProgress struct {
	Bitrate string
	Speed   string
	Frame   int
	FPS     float64
	Time    float64
}

type ExecutionRequest struct {
	Ctx        context.Context
	Task       *model.Task
	UpdateFunc func(progress float64, remaining float64)
	Command    string
}

// Execute runs the ffmpeg command, provides progress updates, and checks the result
func (s *Service) Execute(request *ExecutionRequest) error {
	// commands can be chained with && (e.g. two-pass encoding), every part is an ffmpeg call
	commands, err := splitCommandChain(request.Command, runtime.GOOS == "windows")
	if err != nil {
		return fmt.Errorf("FFMPEG - failed to parse command: %v", err)
	}
	ffmpegPath := cfg.GetString("ffmate.ffmpeg")
	for _, cmdStr := range commands {
		var args []string
		if runtime.GOOS == "windows" {
			args, err = s.shellwordsUnicodeSafe(cmdStr)
		} else {
			args, err = shellwords.NewParser().Parse(cmdStr)
		}
		if err != nil {
			return fmt.Errorf("FFMPEG - failed to parse command: %v", err)
		}
		// chained commands start with ${FFMPEG} (as documented), the binary is always the configured ffmpeg
		if len(args) > 0 && args[0] == ffmpegPath {
			args = args[1:]
		}
		args = append(args, "-progress", "pipe:2")
		if !slices.Contains(args, "-stats_period") {
			args = append(args, "-stats_period", "1")
		}
		cmd := exec.CommandContext(request.Ctx, ffmpegPath, args...)

		var stderrBuf bytes.Buffer
		var duration float64
		var mediaTime float64 // media time processed so far (out_time_us of the -progress output)

		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			return fmt.Errorf("FFMPEG - failed to get stderr pipe: %v", err)
		}

		if err := cmd.Start(); err != nil {
			metrics.FFmpegExitCodes.WithLabelValues("-1").Inc()
			return fmt.Errorf("FFMPEG - failed to start ffmpeg: %v", err)
		}
		startedAt := time.Now()

		reDuration := regexp.MustCompile(`Duration: (\d+:\d+:\d+\.\d+)`)

		reader := bufio.NewReader(stderrPipe)
		for {
			line, err := readLine(reader, maxLineLength)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					debug.FFmpeg.Error("FFMPEG - error reading progress: %v\n", err)
				}
				// keep draining, so ffmpeg never blocks on a full pipe and cmd.Wait() returns
				_, _ = io.Copy(io.Discard, stderrPipe)
				break
			}
			stderrBuf.WriteString(line + "\n")
			if match := reDuration.FindStringSubmatch(line); match != nil {
				durationStr := match[1]
				duration = s.parseDuration(durationStr)
			}
			if t, ok := parseOutTime(line); ok {
				mediaTime = t
			}
			if progress := s.parseFFmpegOutput(line, duration); progress != nil {
				p := calculateProgress(progress.Time, duration)
				debug.FFmpeg.Debug("progress: %f %+v (uuid: %s)", p, progress, request.Task.UUID)
				remainingTime, err := progress.EstimateRemainingTime(duration)
				if err != nil {
					debug.FFmpeg.Debug("failed to estimate remaining time: %v", err)
					remainingTime = -1
				}
				request.UpdateFunc(p, remainingTime)
			}
		}

		err = cmd.Wait()
		observeProcess(request.Ctx, cmd.ProcessState)
		stderr := stderrBuf.String()
		if err != nil {
			return errors.New(stderr)
		}
		observeSpeed(mediaTime, time.Since(startedAt).Seconds())
	}
	return nil
}

// observeProcess records the exit code and resource usage of a finished ffmpeg process
func observeProcess(ctx context.Context, state *os.ProcessState) {
	if state == nil {
		return
	}
	code := strconv.Itoa(state.ExitCode())
	if ctx.Err() != nil {
		code = metrics.ExitCodeCanceled
	}
	metrics.FFmpegExitCodes.WithLabelValues(code).Inc()
	metrics.FFmpegCPUSeconds.Add((state.UserTime() + state.SystemTime()).Seconds())
	if rss, ok := maxRSSBytes(state); ok {
		metrics.FFmpegMaxRSS.Observe(float64(rss))
	}
}

// maxLineLength is the longest stderr line kept; the rest of a longer line is skipped
const maxLineLength = 64 * 1024

// readLine reads the next line without its line ending. Lines longer than max are cut short
// (the rest is read and discarded), so a single long line never stops reading the output.
// The last line is returned without error even if it has no line ending; io.EOF is returned after it.
func readLine(r *bufio.Reader, max int) (string, error) {
	var line []byte
	read := false
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			if read {
				return string(line), nil
			}
			return "", err
		}
		read = true
		if room := max - len(line); room > 0 {
			if len(chunk) > room {
				chunk = chunk[:room]
			}
			line = append(line, chunk...)
		}
		if !isPrefix {
			return string(line), nil
		}
	}
}

// parseOutTime returns the processed media time in seconds of an "out_time_us=" line of the -progress output
func parseOutTime(line string) (float64, bool) {
	us, ok := strings.CutPrefix(line, "out_time_us=")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(us, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return float64(v) / 1e6, true
}

// observeSpeed records the encode speed of a successfully finished ffmpeg command
func observeSpeed(mediaSeconds, wallSeconds float64) {
	if mediaSeconds <= 0 || wallSeconds <= 0 {
		return
	}
	metrics.FFmpegMediaSeconds.Add(mediaSeconds)
	metrics.FFmpegWallSeconds.Add(wallSeconds)
	metrics.FFmpegSpeed.Observe(mediaSeconds / wallSeconds)
}

// splitCommandChain splits a command at && operators that are not quoted, so a quoted value
// containing && (e.g. a file name) stays intact. Backslash escapes are honored outside of single
// quotes, except on windows where a backslash is a path separator (matching the respective parsers).
func splitCommandChain(command string, windows bool) ([]string, error) {
	var parts []string
	var current strings.Builder
	var quote rune
	escaped := false
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case escaped:
			escaped = false
		case r == '\\' && !windows && quote != '\'':
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '&' && i+1 < len(runes) && runes[i+1] == '&':
			parts = append(parts, strings.TrimSpace(current.String()))
			current.Reset()
			i++ // skip the second &
			continue
		}
		current.WriteRune(r)
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	parts = append(parts, strings.TrimSpace(current.String()))
	for _, part := range parts {
		if part == "" {
			return nil, errors.New("empty command in && chain")
		}
	}
	return parts, nil
}

func calculateProgress(currentTime, duration float64) float64 {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) ||
		currentTime <= 0 || math.IsNaN(currentTime) || math.IsInf(currentTime, 0) {
		return 0
	}
	return math.Min(100, math.Round((currentTime/duration*100)*100)/100)
}

// EstimateRemainingTime calculates the estimated remaining time based on the current progress and speed.
func (p *FFmpegProgress) EstimateRemainingTime(duration float64) (float64, error) {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, fmt.Errorf("invalid duration: %v", duration)
	}
	speed, err := p.parseSpeed(p.Speed)
	if err != nil {
		return 0, err
	}
	if speed <= 0 || math.IsNaN(speed) || math.IsInf(speed, 0) {
		return 0, fmt.Errorf("invalid speed: %v", speed)
	}
	remainingTime := (duration - p.Time) / speed
	if remainingTime < 0 {
		remainingTime = 0
	}
	return math.Round(remainingTime), nil
}

// parseSpeed parses the speed string and returns the speed as a float64.
func (p *FFmpegProgress) parseSpeed(speedStr string) (float64, error) {
	var speed float64
	_, err := fmt.Sscanf(speedStr, "%fx", &speed)
	if err != nil {
		return 0, err
	}
	return speed, nil
}

func (s *Service) parseDuration(duration string) float64 {
	parts := strings.Split(duration, ":")
	if len(parts) != 3 {
		return 0
	}

	hours, _ := strconv.ParseFloat(parts[0], 64)
	minutes, _ := strconv.ParseFloat(parts[1], 64)
	seconds, _ := strconv.ParseFloat(parts[2], 64)

	return hours*3600 + minutes*60 + seconds
}

func (s *Service) parseFFmpegOutput(line string, duration float64) *FFmpegProgress {
	if !strings.Contains(line, "frame=") {
		return nil
	}

	progress := &FFmpegProgress{}
	fields := strings.Fields(line)
	reKeyValue := regexp.MustCompile(`(\w+)=([\w:./]+)`)
	for i := 0; i < len(fields); i++ {
		pair := fields[i]
		if strings.HasSuffix(pair, "=") && i+1 < len(fields) && !strings.Contains(fields[i+1], "=") {
			pair += fields[i+1]
			i++
		}
		matches := reKeyValue.FindStringSubmatch(pair)
		if len(matches) != 3 {
			continue
		}
		key := matches[1]
		value := matches[2]

		switch key {
		case "frame":
			_, _ = fmt.Sscanf(value, "%d", &progress.Frame)
		case "fps":
			_, _ = fmt.Sscanf(value, "%f", &progress.FPS)
		case "bitrate":
			progress.Bitrate = value
		case "time":
			progress.Time = s.parseDuration(value)
		case "speed":
			progress.Speed = value
		}
	}
	if progress.Frame == 0 {
		return nil
	}
	if progress.Time == 0 {
		return &FFmpegProgress{Frame: progress.Frame, FPS: 0, Bitrate: "0kbit/s", Time: duration, Speed: "0x"}
	}
	return progress
}

func (s *Service) shellwordsUnicodeSafe(input string) ([]string, error) {
	var args []string
	var current strings.Builder
	inQuotes := false
	hasToken := false
	var quoteChar rune

	for _, r := range input {
		switch {
		case unicode.IsSpace(r) && !inQuotes:
			if hasToken {
				args = append(args, current.String())
				current.Reset()
				hasToken = false
			}
		case r == '"' || r == '\'':
			if inQuotes && r == quoteChar {
				inQuotes = false
			} else if !inQuotes {
				inQuotes = true
				hasToken = true
				quoteChar = r
			} else {
				current.WriteRune(r)
				hasToken = true
			}
		default:
			current.WriteRune(r)
			hasToken = true
		}
	}
	if hasToken {
		args = append(args, current.String())
	}
	if inQuotes {
		return nil, fmt.Errorf("unclosed quote")
	}
	return args, nil
}

func (s *Service) Name() string {
	return service.FFMpeg
}
