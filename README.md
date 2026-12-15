<p align="center">
  <img style="text: center" src="internal/service/tray/assets/icon.png" />
</p>

<p align="center">
    <a href="https://github.com/welovemedia/ffmate/releases"><img src="https://img.shields.io/github/v/release/welovemedia/ffmate?include_prereleases" alt="Version"/></a>
    <a href="https://github.com/welovemedia/ffmate/actions"><img src="https://github.com/welovemedia/ffmate/workflows/CI/badge.svg" alt="Build Status"/></a>
    <a href="https://coveralls.io/github/welovemedia/ffmate?branch=main"><img src="https://coveralls.io/repos/github/welovemedia/ffmate/badge.svg?branch=main" alt="Coverage Status"/></a>
</p>

<p align="center">
    <a href="https://github.com/welovemedia/ffmate/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-AGPL--v3-green" alt="License"/></a>
    <a href="https://pkg.go.dev/github.com/welovemedia/ffmate/v2"><img src="https://pkg.go.dev/badge/github.com/welovemedia/ffmate/v2.svg" alt="Go Reference"></a>
    <a href="https://discord.gg/NzfeHn37jT"><img src="https://img.shields.io/discord/1330908876912066650?logo=discord" alt="Discord"/></a>
</p>


## FFmate

FFmate is an automation layer on top of [FFmpeg](https://ffmpeg.org/). It simplifies transcoding and works as an extensible engine for custom media workflows. Applications and services can use FFmpeg through a REST API, event-driven webhooks, and pre- and post-processing scripts.

FFmate fits custom media processing pipelines, transcoding inside existing systems, and tools built around FFmpeg.

## Core features

- **REST API** – Create and control tasks, presets, watchfolders and webhooks from any app or script
- **Queueing System** – Submit as many tasks as you like; they wait in a queue and run by priority, with a limit on how many run at the same time
- **MCP Server** – Let AI agents control FFmate end to end
- **Cluster Support** – Run multiple FFmate instances on different machines, even in different locations, that share one PostgreSQL database for scaling and redundancy
- **Labels** – Decide which cluster instances take which tasks, for example only those with a GPU
- **Automatic Retries** – Set how many times a failed task is retried
- **Wildcards** – Insert file names, dates, metadata and more into commands, file paths and scripts
- **Webhook Notifications** – Get real-time updates when a task, batch, preset or watchfolder changes, so external workflows can react
- **Watchfolders** – Detect and process new files automatically as they appear in a directory
- **Pre/Post Processing** – Run custom commands or scripts before and after transcoding
- **Preconfigured Presets** – 20 ready-to-use presets for common workflows, plus your own
- **Web UI** – Follow tasks live, manage presets, watchfolders and webhooks, see every instance and read logs in the browser
- **Monitoring** – Health endpoint to check each instance is up and ready, plus core metrics for Prometheus
- **API Keys** – Give each app, script or AI agent its own key with `read` or `write` access
- **Runs Everywhere** – Windows, macOS, Linux and Docker

## Documentation

The documentation covers the API, the Web UI and real-world examples: [https://docs.ffmate.io](https://docs.ffmate.io)

## Getting started for developers

### Prerequisites

*   FFmpeg, installed and in `$PATH`.
*   Git, for cloning the repository.
*   A scripting language such as Python, Bash or Node.js for pre- and post-processing scripts.

To build from source, you also need:

*   Go 1.27.5 or newer.
*   Node.js and pnpm, to build the Web UI.

### Installation and setup

There are four options.

1.  Use a pre-compiled binary:
    *   Download the archive for your system from [GitHub Releases](https://github.com/welovemedia/ffmate/releases), for example `ffmate_Linux_x86_64.tar.gz`. Windows archives are `.zip`.
    *   Unpack it: `tar -xzf ffmate_Linux_x86_64.tar.gz`
    *   Optionally move the `ffmate` binary to a directory in your `$PATH`.
    *   Start FFmate: `./ffmate server`

2.  Install the `.deb` or `.rpm` package (Linux, amd64 and arm64):
    *   Download the package for your system from [GitHub Releases](https://github.com/welovemedia/ffmate/releases) and install it with `sudo apt install ./ffmate_<version>_amd64.deb` or `sudo dnf install ./ffmate-<version>-1.x86_64.rpm`. This installs `ffmate` to `/usr/bin` and FFmpeg as a recommended package (on RHEL, Rocky and Fedora only if [RPM Fusion](https://rpmfusion.org/) is enabled).
    *   Start FFmate: `ffmate server`
    *   To update, install the newer package the same way.

3.  Build from source:
    *   Clone the repository with its Web UI submodule:
        ```bash
        git clone --recurse-submodules https://github.com/welovemedia/ffmate.git
        cd ffmate
        ```
    *   Build the Web UI. Without this step, `/ui` shows a placeholder page:
        ```bash
        make build+frontend
        ```
    *   Build the binary:
        ```bash
        go build -o ffmate main.go
        ```
    *   Start FFmate. For development, turn on debug logging:
        ```bash
        ./ffmate server --debug="debug:*"
        ```

4.  Use the Docker image (Alpine with FFmpeg, bash, jq and curl; on amd64 it also includes the Intel media driver for hardware HEVC):
    ```bash
    docker run -p 3000:3000 -v ffmate-db:/app/db ghcr.io/welovemedia/ffmate
    ```
    Configure the container with the `PORT`, `DATABASE`, `MAX_CONCURRENT_TASKS`, `IDENTIFIER` and `DEBUGO` environment variables.

The API is available at `http://localhost:3000/api/v1` and the Web UI at `http://localhost:3000/ui`. Swagger is at `/swagger`, the health check at `/health` and Prometheus metrics at `/metrics`.

Useful `server` flags (see `./ffmate server --help` for all):

*   `--database`: path to the SQLite file (default `~/.ffmate/db.sqlite`), or a `postgresql://` URI to run in cluster mode.
*   `--port`, `--host`: where to listen (default `0.0.0.0:3000`).
*   `--max-concurrent-tasks`: how many tasks run at the same time (default `3`).
*   `--labels`: comma-separated labels for this instance, used to route tasks in a cluster.
*   `--basic-auth`: enable authentication in the form `username:password`. API keys are managed under `/api/v1/apikeys` with these credentials.
*   `--ffmpeg`: path to the FFmpeg binary, if it is not in `$PATH`.

To let AI agents control a running instance, start the MCP server with `./ffmate mcp stdio --server http://localhost:3000` or `./ffmate mcp http --server http://localhost:3000` (listens on `127.0.0.1:3001`). Each release also ships an `.mcpb` bundle for MCP clients that support it.

### Running as a service

`ffmate service install` runs FFmate in the background for the current user. It needs no administrator rights, so run it without `sudo`. Pass `server` flags after `--`:

```bash
ffmate service install -- --port=8080 --max-concurrent-tasks=5
```

| Command | |
|---|---|
| `service install [-- server flags]` | install and start the service. Run it again to change the flags |
| `service uninstall` | stop and remove the service. The database and logs are kept |
| `service restart` | restart the service, for example after an update |
| `service status [--json]` | show whether the service is installed and running |
| `service check [--json] [-- server flags]` | check the prerequisites (database folder, port, FFmpeg) |

The service restarts if it fails. How it runs depends on the system:

*   macOS: a LaunchAgent, started at login. Logs are in `~/Library/Logs/ffmate/ffmate.log`.
*   Linux: a systemd user unit, started at boot. To make this work, the installation enables lingering for the user (`loginctl enable-linger`). Show the logs with `journalctl --user -u ffmate.service`.
*   Windows: a scheduled task without a window, started at logon. Logs are in `%LOCALAPPDATA%\ffmate\ffmate.log`.

On macOS and Linux the service uses the `PATH` of the shell that installed it. Install it again if FFmpeg moves to a directory that was not in `PATH`. Stopping or restarting the service interrupts running tasks.

### Extension points

*   Integrating with an existing application: submit tasks with `/api/v1/tasks` (or several at once with `/api/v1/batches`) and use `/api/v1/webhooks` to get status updates back. Give each integration its own API key with `read` or `write` access.
*   Custom logic around transcoding: set `scriptPath` and `sidecarPath` inside `preProcessing` or `postProcessing` in task and preset requests.
*   Custom dashboard or UI: the Web UI only uses the public REST API and a WebSocket at `/api/v1/ws`. The WebSocket sends live updates for tasks, presets, watchfolders, webhooks and their executions, settings, FFmate instances and logs.
*   Ingestion workflows: create watchfolders with `/api/v1/watchfolders` and presets that run the custom processing.
*   AI agents: `ffmate mcp` exposes the REST API as MCP tools, so agents can queue and monitor tasks and manage presets, watchfolders, webhooks and settings.

## Internals and code structure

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
*   `cmd/` holds the CLI commands (`server`, `mcp`, `update`, `version`), built with Cobra.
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

## Contributing

Contributions are welcome.

1.  Check the existing [GitHub Issues](https://github.com/welovemedia/ffmate/issues), or talk about your idea on Discord first.
2.  Fork the repository, clone your fork and build from source as described above.
3.  Create a branch, for example `git checkout -b feature/my-change`.
4.  Write the code and add tests where they make sense.
5.  Run `go fmt ./...`, `go vet ./...`, `make lint` and `make test`.
6.  Commit with a conventional message, for example `git commit -m 'feat: add my change'`.
7.  Push the branch and open a pull request against the `dev` branch of `welovemedia/ffmate` with a clear description of the change.

## Community and support

*   Discord: join the [FFmate community](https://discord.gg/NzfeHn37jT) to talk about extending FFmate, ask technical questions and share projects.
*   GitHub: report bugs and propose enhancements in [GitHub Issues](https://github.com/welovemedia/ffmate/issues).

## Sponsor

FFmate is created and maintained by developers and product managers at [MoovIT GmbH](https://moovit.de), a German systems integrator and software company that brings video production and IT together. MoovIT sponsors FFmate by letting the team build and maintain it during their working hours, alongside MoovIT's own projects.

## License

FFmate is licensed under the AGPL-3.0. See the [LICENSE](LICENSE) file for details.
