<p align="center">
  <img src="internal/service/tray/assets/icon.png" alt="FFmate logo" width="128" />
</p>

<h1 align="center">FFmate</h1>

<p align="center">
  <strong>The self-hosted FFmpeg automation server.</strong><br/>
  Queue transcoding tasks through a REST API, watch folders, call webhooks and follow everything in a Web UI.
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="https://docs.ffmate.io">Documentation</a> ·
  <a href="https://github.com/welovemedia/ffmate/releases">Releases</a> ·
  <a href="https://discord.gg/NzfeHn37jT">Discord</a>
</p>

<p align="center">
    <a href="https://github.com/welovemedia/ffmate/releases"><img src="https://img.shields.io/github/v/release/welovemedia/ffmate" alt="Latest release"/></a>
    <a href="https://github.com/welovemedia/ffmate/actions"><img src="https://github.com/welovemedia/ffmate/workflows/CI/badge.svg" alt="Build status"/></a>
    <a href="https://coveralls.io/github/welovemedia/ffmate?branch=main"><img src="https://coveralls.io/repos/github/welovemedia/ffmate/badge.svg?branch=main" alt="Coverage"/></a>
    <a href="https://github.com/welovemedia/ffmate/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-AGPL--v3-green" alt="License: AGPL-3.0"/></a>
    <a href="https://pkg.go.dev/github.com/welovemedia/ffmate/v2"><img src="https://pkg.go.dev/badge/github.com/welovemedia/ffmate/v2.svg" alt="Go reference"></a>
    <a href="https://discord.gg/NzfeHn37jT"><img src="https://img.shields.io/discord/1330908876912066650?logo=discord" alt="Discord"/></a>
</p>

<p align="center">
  <img src=".github/assets/ffmate-web-ui-dashboard.webp" alt="The FFmate Web UI dashboard, with tasks queued, running and done" width="900" />
</p>

## What is FFmate?

FFmate is an automation layer on top of [FFmpeg](https://ffmpeg.org/). You keep writing the FFmpeg commands you already know. FFmate runs them for you in a queue, retries them when they fail, and tells your other systems when they are done.

It is a single binary with a built-in Web UI. It runs on Windows, macOS, Linux, Docker and Kubernetes, and stores its data in SQLite, or in PostgreSQL when several FFmate instances work together as a cluster.

Typical uses:

- **Transcoding inside your own app.** Send FFmpeg tasks to the REST API and get the result back by webhook.
- **Drop folders.** Point a watchfolder at a directory and every new file is processed with a preset.
- **Render and encode farms.** Run FFmate instances on several machines with one PostgreSQL database, and send GPU work only to the instances with a GPU.
- **AI agents.** Let Claude or any other MCP client queue and monitor tasks through the built-in MCP server.

## Quick start

### 1. Install

| Platform | Install |
| --- | --- |
| macOS | `brew install ffmate` |
| Debian, Ubuntu | Download the `.deb` from [Releases](https://github.com/welovemedia/ffmate/releases), then `sudo apt install ./ffmate_<version>_amd64.deb` |
| Fedora, RHEL, Rocky | Download the `.rpm` from [Releases](https://github.com/welovemedia/ffmate/releases), then `sudo dnf install ./ffmate-<version>-1.x86_64.rpm` |
| Windows, other Linux | Download the `.zip` or `.tar.gz` for your system from [Releases](https://github.com/welovemedia/ffmate/releases) and unpack it |
| Docker | `ghcr.io/welovemedia/ffmate` (see below) |
| Kubernetes | The official [Helm chart](https://docs.ffmate.io/docs/kubernetes) |

FFmate needs FFmpeg. The Docker image ships with it, and the `.deb` and `.rpm` packages install it as a recommended package (on Fedora, RHEL and Rocky only if [RPM Fusion](https://rpmfusion.org/) is enabled). Everywhere else, install FFmpeg first, for example with `brew install ffmpeg`, and make sure it is in your `PATH`, or point FFmate at it with `--ffmpeg`.

### 2. Start FFmate

```bash
ffmate server --host 127.0.0.1
```

Or with Docker:

```bash
docker run -it --rm \
  -p 127.0.0.1:3000:3000 \
  -v $(pwd)/media:/media \
  -v $(pwd)/ffmate-data:/app/db \
  ghcr.io/welovemedia/ffmate:latest
```

The `media` folder is where the container reads and writes your files, and `ffmate-data` keeps the database between restarts.

Open the Web UI at [http://localhost:3000/ui](http://localhost:3000/ui).

> [!WARNING]
> Without `--host 127.0.0.1`, FFmate listens on every network interface, and with `-p 3000:3000` Docker publishes it on every interface too. FFmate has no password by default, and tasks can run [pre- and post-processing scripts](https://docs.ffmate.io/docs/pre-post-processing), so anyone who can reach the port can run commands on that machine. When other machines need access, turn on `--basic-auth` and limit access with a firewall. Never expose FFmate directly to the internet. Details are in [Getting Started](https://docs.ffmate.io/docs/getting-started).

> [!NOTE]
> FFmate sends anonymous usage data to `telemetry.ffmate.io`: its version, operating system, a few settings, counts of tasks, presets, watchfolders, webhooks and API calls, and which Web UI pages are opened. FFmpeg commands, file paths and media are not sent. Turn it off with `ffmate server --send-telemetry=false`. In Docker, add `/app/ffmate server --database=/app/db/sqlite.db --send-telemetry=false` after the image name. See [`--send-telemetry`](https://docs.ffmate.io/docs/flags#send-telemetry).

### 3. Run your first task

This task needs no video of your own. FFmpeg's `testsrc` creates a 10-second test pattern:

```bash
curl -X POST http://localhost:3000/api/v1/tasks \
  -H "Content-Type: application/json" \
  -d '{
    "name": "My first task",
    "command": "-y -f lavfi -i testsrc=duration=10:size=1280x720:rate=30 -c:v libx264 -preset fast -crf 23 ${OUTPUT_FILE}",
    "outputFile": "videos/output.mp4"
  }'
```

Watch it go from `QUEUED` to `DONE_SUCCESSFUL` in the Web UI. FFmate writes `videos/output.mp4` in the folder you started it from. In Docker, set `outputFile` to `/media/output.mp4`, and the file appears in your `media` folder.

To convert your own file, add `"inputFile": "/path/to/video.mov"` and use `-i ${INPUT_FILE}` in the command. [Getting Started](https://docs.ffmate.io/docs/getting-started) continues with presets, watchfolders and webhooks.

## Features

- **REST API**: create and control tasks, batches, presets, watchfolders and webhooks from any app or script. Swagger is at `/swagger`.
- **Queue**: tasks wait in a queue and run by priority, with a limit on how many run at the same time.
- **Web UI**: follow tasks live, manage presets, watchfolders and webhooks, see every FFmate instance and read logs.
- **Watchfolders**: process new files automatically as they appear in a directory.
- **Webhooks**: get notified when a task, batch, preset or watchfolder changes.
- **Pre- and post-processing**: run your own scripts before and after FFmpeg, for example to fetch, check or upload files.
- **Presets**: 20 ready-to-use presets for common formats, plus your own.
- **Wildcards**: insert file names, dates, metadata and more into commands, paths and scripts.
- **Automatic retries**: retry a failed task as often as you like.
- **Clusters**: run FFmate instances on several machines with one PostgreSQL database, and use labels to decide which instance takes which task.
- **MCP server**: let AI agents control FFmate end to end.
- **API keys**: give each app, script or agent its own key with `read` or `write` access.
- **Monitoring**: `/health` for liveness and readiness checks and `/metrics` for Prometheus.
- **Backup and restore**: `ffmate backup export` and `ffmate backup restore`, for example to move from SQLite to PostgreSQL.

## Documentation

Everything is documented at **[docs.ffmate.io](https://docs.ffmate.io)**. Good places to start:

- [Getting Started](https://docs.ffmate.io/docs/getting-started): install, first task, Docker and Docker Compose
- [Tasks](https://docs.ffmate.io/docs/tasks), [Presets](https://docs.ffmate.io/docs/presets), [Watchfolders](https://docs.ffmate.io/docs/watchfolder) and [Webhooks](https://docs.ffmate.io/docs/webhooks)
- [Web UI](https://docs.ffmate.io/docs/web-ui)
- [Clustering](https://docs.ffmate.io/docs/clustering) and [Kubernetes](https://docs.ffmate.io/docs/kubernetes)
- [MCP server](https://docs.ffmate.io/docs/mcp) for AI agents
- [Command-line flags](https://docs.ffmate.io/docs/flags)
- [Release notes](https://docs.ffmate.io/docs/release-notes), including breaking changes for each version

## Integrate FFmate

- **From your application**: submit tasks with `POST /api/v1/tasks`, or many at once with `POST /api/v1/batches`, and receive status updates with `/api/v1/webhooks`. Give each integration its own API key.
- **Custom logic around FFmpeg**: set `scriptPath` and `sidecarPath` in `preProcessing` or `postProcessing` on a task or preset.
- **Your own dashboard**: the Web UI only uses the public REST API and the WebSocket at `/api/v1/ws`, which sends live updates for tasks, presets, watchfolders, webhooks, settings, FFmate instances and logs.
- **AI agents**: `ffmate mcp stdio --server http://localhost:3000` or `ffmate mcp http --server http://localhost:3000` (listens on `127.0.0.1:3001`). Each release also ships an `.mcpb` bundle for MCP clients that support it.

## Build from source

You need Go 1.27.5 or newer, Node.js and pnpm (for the Web UI), and FFmpeg in your `PATH`.

```bash
git clone --recurse-submodules https://github.com/welovemedia/ffmate.git
cd ffmate
make build+frontend          # build the Web UI; without it, /ui shows a placeholder
go build -o ffmate main.go
./ffmate server --debug="debug:*"
```

## Internals and code structure

<details>
<summary>Architecture diagram and repository layout</summary>

FFmate is a Go application.

```mermaid
graph TD
    %% ─── UI & API ─────────────────────────
    YourApp["Your Application / Script"] -- REST API --> REST_API["FFmate REST API (Goyave)"]
    Agent["AI Agent"] -- MCP --> MCPServer["ffmate mcp (stdio / http)"]
    MCPServer -- REST API --> REST_API
    WebUI["FFmate Web UI (Nuxt)"] -- REST API / WebSockets --> REST_API

    %% ─── Services (single row) ───────────
    subgraph FFmate_Services ["Services Layer (./internal/service)"]
        direction LR
        TaskSvc["Task Service"]
        PresetSvc["Preset Service"]
        WatchfolderSvc["Watchfolder Service"]
        WebhookSvc["Webhook Service"]
    end
    REST_API --> TaskSvc
    REST_API --> PresetSvc
    REST_API --> WatchfolderSvc
    REST_API --> WebhookSvc

    %% ─── Core & DB side-by-side ───────────
    subgraph FFmate_Core ["Core Logic (./internal/service/task, ./internal/service/ffmpeg)"]
        direction LR
        Queue["Task Queue Processor"]
        PrePostScripts["Pre/Post-Processing Engine"]
        DB[(SQLite or PostgreSQL - GORM)]
    end
    TaskSvc --> Queue
    Queue --> PrePostScripts
    PrePostScripts --> FFMpegBinary["ffmpeg Binary Wrapper"]
    Queue --> DB
    WebhookSvc -- Event Bus/Direct Call --> YourAppWebhook["Your Webhook Endpoint"]

    FFMpegBinary -- system call --> ActualFFmpeg["ffmpeg (External Binary)"]


    %% ─── Styling ───────────
    style YourApp fill:#e6ffe6,stroke:#009933,stroke-width:1.5px,color:#000;
    style Agent fill:#e6ffe6,stroke:#009933,stroke-width:1.5px,color:#000;
    style YourAppWebhook fill:#e6ffe6,stroke:#009933,stroke-width:1.5px,color:#000;
    classDef ui     fill:#99d6ff,stroke:#2060a0,stroke-width:1.2px,color:#000000;
    classDef api    fill:#b3e0ff,stroke:#2060a0,stroke-width:1.2px,color:#000000;
    classDef svc    fill:#bdb4ff,stroke:#4b44a0,stroke-width:1.2px,color:#000000;
    classDef core   fill:#99ff99,stroke:#2d7a2d,stroke-width:1.2px,color:#000000;
    classDef db     fill:#ffcc80,stroke:#b36b00,stroke-width:1.2px,color:#000000;
    classDef ffbin  fill:#ff99cc,stroke:#b3366b,stroke-width:1.2px,color:#000000;
```

Repository layout:

*   `main.go` sets the version and starts the CLI.
*   `cmd/` holds the CLI commands (`server`, `mcp`, `backup`, `update`, `version`), built with Cobra.
*   `internal/` holds the application code. Other projects cannot import it.
    *   `controller/` has the HTTP handlers (Goyave) and the API routes, one package per feature. It also serves the Web UI, Swagger, health, metrics and the WebSocket.
    *   `service/` has the logic for each feature: tasks, presets, watchfolders, webhooks, API keys, clients, settings, updates, telemetry, the system tray and the WebSocket. The task queue is in `service/task`, the `ffmpeg` wrapper in `service/ffmpeg`.
    *   `dto/` has the data transfer objects.
    *   `database/` has the GORM models (`model/`) and the repositories (`repository/`).
    *   `middleware/` has the middleware used by Goyave.
    *   `mcpserver/` has the MCP server behind `ffmate mcp`, which forwards tool calls to a running instance's REST API.
    *   `metrics/` has the Prometheus metrics served at `/metrics`.
    *   `cfg/`, `debug/`, `validate/` and `exception/` have configuration, debug logging, request validation and error handling.
    *   `dialect/` registers the SQLite driver (pure Go, no CGO).
    *   `docs/` has the generated Swagger documentation.
*   `ui/` is the [ffmate-ui](https://github.com/welovemedia/ffmate-ui) submodule. `make build+frontend` copies its build into `internal/controller/ui/ui-build/`, which is embedded in the binary.
*   `testsuite/` has the integration tests.
*   `packaging/mcpb/` has the manifest and build script for the `.mcpb` MCP bundle that is published with each release.
*   `Dockerfile` and `.goreleaser.yaml` build the Docker image, the release archives and the `.deb` / `.rpm` packages.
*   `go.mod` and `go.sum` are the Go module files.

Good places to start:

*   API handlers in `internal/controller/`: extend an endpoint or add one.
*   Business logic in `internal/service/`: change or add behaviour for a feature.
*   Task processing, FFmpeg handling and pre/post-processing in `internal/service/task/` and `internal/service/ffmpeg/`.
*   Web UI in `ui/`.

</details>

## Contributing

Contributions are welcome.

1.  Check the existing [GitHub Issues](https://github.com/welovemedia/ffmate/issues), or talk about your idea on [Discord](https://discord.gg/NzfeHn37jT) first.
2.  Fork the repository, clone your fork and [build from source](#build-from-source).
3.  Create a branch, for example `git checkout -b feature/my-change`.
4.  Write the code and add tests where they make sense.
5.  Run `go fmt ./...`, `go vet ./...`, `make lint` and `make test`.
6.  Commit with a conventional message, for example `git commit -m 'feat: add my change'`.
7.  Push the branch and open a pull request against the `dev` branch of `welovemedia/ffmate` with a clear description of the change.

## Community and support

*   **Discord**: join the [FFmate community](https://discord.gg/NzfeHn37jT) to ask questions, talk about extending FFmate and share what you built.
*   **GitHub Issues**: report bugs and propose features in [GitHub Issues](https://github.com/welovemedia/ffmate/issues).

## Sponsor

FFmate is created and maintained by developers and product managers at [MoovIT GmbH](https://moovit.de), a German systems integrator and software company that brings video production and IT together. MoovIT sponsors FFmate by letting the team build and maintain it during their working hours, alongside MoovIT's own projects.

## License

FFmate is licensed under the [AGPL-3.0](LICENSE).
