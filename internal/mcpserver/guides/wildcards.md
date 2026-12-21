# FFmate wildcards

Wildcards are written as `${NAME}`. They are resolved when a task starts, in `command`, `inputFile`,
`outputFile`, and the `scriptPath` and `sidecarPath` of `preProcessing` and `postProcessing`.
Unknown wildcards are left unchanged.

In `command` and `scriptPath`, the file wildcards (`INPUT_FILE*`, `OUTPUT_FILE*`, `FFMPEG`) are quoted
automatically, so a path with spaces or quotes stays a single argument. Do not add quotes around them.

## Files

Example for `/media/in/clip.final.mov`:

| Wildcard | Value |
| --- | --- |
| `${INPUT_FILE}` | the resolved input file: `/media/in/clip.final.mov` |
| `${INPUT_FILE_BASE}` | file name with extension: `clip.final.mov` |
| `${INPUT_FILE_BASENAME}` | file name without the last extension: `clip.final` |
| `${INPUT_FILE_EXTENSION}` | the last extension, including the dot: `.mov` |
| `${INPUT_FILE_DIR}` | the directory: `/media/in` |

`${OUTPUT_FILE}`, `${OUTPUT_FILE_BASE}`, `${OUTPUT_FILE_BASENAME}`, `${OUTPUT_FILE_EXTENSION}` and
`${OUTPUT_FILE_DIR}` are the same for the resolved output file. The output file may itself use input
wildcards, e.g. `/media/out/${INPUT_FILE_BASENAME}.mp4`.

## Date and time (local time of the FFmate host, when the task starts)

| Wildcard | Value |
| --- | --- |
| `${DATE_YEAR}` | `2026` |
| `${DATE_SHORTYEAR}` | `26` |
| `${DATE_MONTH}` | `01`-`12` |
| `${DATE_DAY}` | `01`-`31` |
| `${DATE_WEEK}` | ISO week number, `1`-`53` (not zero-padded) |
| `${TIME_HOUR}` | `00`-`23` |
| `${TIME_MINUTE}` | `00`-`59` |
| `${TIME_SECOND}` | `00`-`59` |
| `${TIMESTAMP_SECONDS}` | Unix time in seconds |
| `${TIMESTAMP_MILLISECONDS}` | Unix time in milliseconds |
| `${TIMESTAMP_MICROSECONDS}` | Unix time in microseconds |
| `${TIMESTAMP_NANOSECONDS}` | Unix time in nanoseconds |

## System and task

| Wildcard | Value |
| --- | --- |
| `${FFMPEG}` | the FFmpeg binary configured on the host |
| `${OS_NAME}` | operating system of the host, e.g. `linux`, `darwin`, `windows` |
| `${OS_ARCH}` | architecture of the host, e.g. `amd64`, `arm64` |
| `${SOURCE}` | how the task was created: `api` or `watchfolder` |
| `${UUID}` | a new random UUID (each occurrence differs) |

## Metadata

`${METADATA_<path>}` reads the task's `metadata` with a [gjson](https://github.com/tidwall/gjson) path.
A path that does not exist resolves to an empty string.

- `metadata: {"show": {"title": "Pilot"}}` → `${METADATA_show.title}` is `Pilot`.
- Tasks created by a watchfolder carry `metadata.ffmate.watchfolder` with `uuid`, `path`,
  `relativePath` and `relativeDir` (relative to the watchfolder), e.g.
  `/out/${METADATA_ffmate.watchfolder.relativeDir}/${INPUT_FILE_BASENAME}.mp4` keeps the folder structure.
- With `preProcessing.importSidecar`, the pre-processing script can change `metadata` (and `command`,
  `inputFile`, `outputFile`, `name`, `priority`, `labels`) by rewriting the sidecar JSON before FFmpeg runs.
