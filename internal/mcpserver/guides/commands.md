# FFmate commands

## The command

- `command` holds the FFmpeg arguments only: never start it with `ffmpeg`. FFmate runs its configured
  FFmpeg binary directly, without a shell, so pipes, redirects and environment variables do not work.
- FFmate appends `-progress pipe:2` and, unless the command sets it, `-stats_period 1` to follow progress.
- Use `${INPUT_FILE}` and `${OUTPUT_FILE}` (see `ffmate://docs/wildcards`). They are quoted automatically.
- Add `-y` when the output file may already exist: FFmpeg cannot ask for confirmation and fails otherwise.
- Arguments are split like a shell would: quote values containing spaces, e.g. `-vf "scale=1280:-2"`.

Example: `-y -i ${INPUT_FILE} -c:v libx264 -crf 23 -c:a aac ${OUTPUT_FILE}`

## Chaining

Several FFmpeg runs can be chained with `&&`, e.g. two-pass encoding:

`-y -i ${INPUT_FILE} -c:v libx264 -b:v 2M -pass 1 -f null - && ${FFMPEG} -y -i ${INPUT_FILE} -c:v libx264 -b:v 2M -pass 2 ${OUTPUT_FILE}`

Every part is an FFmpeg call; a leading `${FFMPEG}` is optional. The chain stops at the first failure.

## Paths

`inputFile`, `outputFile`, `scriptPath` and `sidecarPath` are paths on the FFmate host (or the worker that
runs the task), not on the client. Missing parent directories of `outputFile` are created.

## Presets

A task with `preset` (the preset's UUID) takes from the preset:

- `command`: always (the task's own command is ignored),
- `outputFile`, `priority`, `retries`: if the task does not set them,
- `preProcessing`, `postProcessing`: if the task does not set them,
- `labels`: if the task has none,
- `webhooks`: the preset's come first, the task's are added.

## Pre- and post-processing

`scriptPath` is a command line run on the host as the FFmate OS user before or after FFmpeg. `sidecarPath`
is where the task is written as JSON for the script. With `preProcessing.importSidecar`, the script may
rewrite the sidecar: its `command`, `inputFile`, `outputFile`, `metadata`, `name`, `priority` and `labels`
are applied to the task before FFmpeg runs (other fields are ignored). A failing script (non-zero exit)
fails the task.

## Retries, priority and labels

- `retries`: how often a failed task is run again; while retries are left, a failed task is queued again.
- `priority`: higher runs first; equal priorities run in creation order.
- `labels` (max 5, 1-32 characters, `*` matches anything): a task runs only on workers with a matching
  label (see `listClients`); a task without labels runs on any worker.
