package task

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/welovemedia/ffmate/v2/internal/cfg"
	"github.com/welovemedia/ffmate/v2/internal/dto"
)

// wildcardReplacer resolves wildcards into a plain value, used for a resolved
// input, output or sidecar path. The result is consumed as-is: shown in the API
// and passed to os.MkdirAll/os.WriteFile as a real filesystem path, so file-path
// wildcards must NOT be shell-quoted here.
func (s *Service) wildcardReplacer(input string, inputFile string, outputFile string, source dto.TaskSource, metadata *dto.MetadataMap) string {
	return s.replaceWildcards(input, inputFile, outputFile, source, metadata, false)
}

// wildcardReplacerCommand resolves wildcards into a command line that is later
// re-parsed into argv (the ffmpeg command and the pre/post-processing script).
// File-path wildcards are wrapped with quoteArg so an attacker-influenced value
// (for example an input filename taken from a watchfolder) stays a single
// argument and cannot inject extra arguments (CWE-88).
//
// Quoting is applied only here, never when resolving the input/output/sidecar
// path values above, because those resolved values are themselves substituted
// back into the command. Quoting at both stages would quote the value twice and
// corrupt the path.
func (s *Service) wildcardReplacerCommand(input string, inputFile string, outputFile string, source dto.TaskSource, metadata *dto.MetadataMap) string {
	return s.replaceWildcards(input, inputFile, outputFile, source, metadata, true)
}

var wildcardPattern = regexp.MustCompile(`\$\{([^}]+)\}`)

func (s *Service) replaceWildcards(input string, inputFile string, outputFile string, source dto.TaskSource, metadata *dto.MetadataMap, quote bool) string {
	// q quotes file-path wildcards only when the result is a command line that
	// gets re-parsed into argv; for a plain resolved value it returns v unchanged.
	q := func(v string) string {
		if quote {
			return quoteArg(v)
		}
		return v
	}

	now := time.Now()
	_, week := now.ISOWeek()
	inputBase := filepath.Base(inputFile)
	outputBase := filepath.Base(outputFile)
	inputExt := filepath.Ext(inputBase)
	outputExt := filepath.Ext(outputBase)

	values := map[string]string{
		"INPUT_FILE":            q(inputFile),
		"OUTPUT_FILE":           q(outputFile),
		"INPUT_FILE_BASE":       q(inputBase),
		"OUTPUT_FILE_BASE":      q(outputBase),
		"INPUT_FILE_EXTENSION":  q(inputExt),
		"OUTPUT_FILE_EXTENSION": q(outputExt),
		"INPUT_FILE_BASENAME":   q(strings.TrimSuffix(inputBase, inputExt)),
		"OUTPUT_FILE_BASENAME":  q(strings.TrimSuffix(outputBase, outputExt)),
		"INPUT_FILE_DIR":        q(filepath.Dir(inputFile)),
		"OUTPUT_FILE_DIR":       q(filepath.Dir(outputFile)),

		"DATE_YEAR":      now.Format("2006"),
		"DATE_SHORTYEAR": now.Format("06"),
		"DATE_MONTH":     now.Format("01"),
		"DATE_DAY":       now.Format("02"),
		"DATE_WEEK":      strconv.Itoa(week),

		"TIME_HOUR":   now.Format("15"),
		"TIME_MINUTE": now.Format("04"),
		"TIME_SECOND": now.Format("05"),

		"TIMESTAMP_SECONDS":      strconv.FormatInt(now.Unix(), 10),
		"TIMESTAMP_MILLISECONDS": strconv.FormatInt(now.UnixMilli(), 10),
		"TIMESTAMP_MICROSECONDS": strconv.FormatInt(now.UnixMicro(), 10),
		"TIMESTAMP_NANOSECONDS":  strconv.FormatInt(now.UnixNano(), 10),

		"OS_NAME": runtime.GOOS,
		"OS_ARCH": runtime.GOARCH,
		"SOURCE":  string(source),
		"UUID":    uuid.NewString(),
		"FFMPEG":  q(cfg.GetString("ffmate.ffmpeg")),
	}

	var metadataJSONStr string
	hasMetadata := false
	if metadata != nil {
		if metadataJSON, err := json.Marshal(metadata); err == nil {
			metadataJSONStr = string(metadataJSON)
			hasMetadata = true
		}
	}

	return wildcardPattern.ReplaceAllStringFunc(input, func(match string) string {
		key := match[2 : len(match)-1]
		if v, ok := values[key]; ok {
			return v
		}
		if hasMetadata && strings.HasPrefix(key, "METADATA_") {
			path := strings.TrimPrefix(key, "METADATA_")
			if path != "" {
				val := gjson.Get(metadataJSONStr, path)
				if val.Exists() {
					return val.String()
				}
				return ""
			}
		}
		return match
	})
}

// quoteArg renders v as a single token for the shell-style command parsers used
// to build the ffmpeg and script command lines (github.com/mattn/go-shellwords,
// and the Windows-path-safe parser in internal/service/ffmpeg). It wraps v in
// single quotes and renders any embedded single quote as the sequence '"'"', so
// that an attacker-influenced value is always parsed as exactly one argument and
// cannot break out of the quoting to inject extra arguments (CWE-88). Single
// quoting is used because its meaning is identical in both parsers and needs no
// backslash escaping, which the Windows parser treats as a literal path
// separator rather than an escape.
func quoteArg(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'"
}
