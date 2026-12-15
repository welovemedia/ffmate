VERSION := $(shell cat .version)
DOCKER_TAG=latest
DOCKER_REPO=ghcr.io/welovemedia/ffmate
.PHONY: e2e

prepare:
	go mod tidy

test:
	go test -race ./...

test+coverage:
	go test -race -coverprofile=coverage.txt -covermode=atomic -coverpkg=./... ./...

test+coverage+func:
	go test -race -coverprofile=coverage.txt -covermode=atomic -coverpkg=./... ./...

lint:
	golangci-lint run --timeout=5m ./...

vulncheck:
	govulncheck ./...

dev+sqlite:
	CGO_ENABLED=0 go run -race main.go server --identifier="sev.moovit.de" --debug="info:?,debug:?,warn:?,error:?" --send-telemetry=false --no-ui=true --database="${FFMATE_DB_SQLITE}" --labels="hardware-red,hardware-blue, hardware-yellow" --ffmpeg="/opt/homebrew/bin/ffmpeg" --owl

dev+sqlite+basic:
	CGO_ENABLED=0 go run -race main.go server --identifier="sev.moovit.de" --debug="info:?,debug:?,warn:?,error:?" --send-telemetry=false --no-ui=true --database="${FFMATE_DB_SQLITE}" --labels="hardware-red,hardware-blue, hardware-yellow" --ffmpeg="/opt/homebrew/bin/ffmpeg" --basic-auth="test:test"

dev+sqlite+memory:
	go run -race main.go server --identifier="sev.moovit.de" --debug="info:?,debug:?,warn:?,error:?" --send-telemetry=false --no-ui=true --database=":memory:"

dev+postgres:
	go run -race main.go server --identifier="sev.moovit.de" --debug="*" --send-telemetry=false --no-ui=true --database="${FFMATE_DB_POSTGRES}" --labels="dev"

dev+postgres+2:
	go run -race main.go server --identifier="sev-2.moovit.de" --debug="*" --send-telemetry=false --no-ui=true --database="${FFMATE_DB_POSTGRES}" --port 2999 --labels="dev2"

dev+e2e:
	rm -rf /tmp/test.db
	go run -race main.go server --identifier="test.e2e" --debug="info:?,debug:?,warn:?,error:?" --send-telemetry=false --no-ui=true --database="/tmp/test.db"

swagger:
	go run github.com/swaggo/swag/cmd/swag@v1.16.6 init --outputTypes go -o internal/docs

mkdir+bin:
	mkdir -p _bin

build+frontend:
	mv internal/controller/ui/ui-build/index.html index.html
	cd ui && pnpm i && pnpm run generate
	cp -r ui/.output/public/* internal/controller/ui/ui-build/

build: test swagger build+frontend mkdir+bin build+darwin build+linux build+windows

build+darwin+only: test swagger build+frontend mkdir+bin build+darwin
	rm -rf internal/controller/ui/ui-build/*
	mv index.html internal/controller/ui/ui-build/

build+linux+only: test swagger build+frontend mkdir+bin build+linux
	rm -rf internal/controller/ui/ui-build/*
	mv index.html internal/controller/ui/ui-build/

build+darwin:
	CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -ldflags "-s -w" -o _bin/darwin-arm64 main.go
	CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 go build -ldflags "-s -w" -o _bin/darwin-amd64 main.go

build+linux:
	CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC=aarch64-linux-musl-gcc go build -ldflags "-s -w -linkmode external -extldflags "-static"" -o _bin/linux-arm64 main.go
	CGO_ENABLED=1 GOOS=linux GOARCH=amd64 CC=x86_64-linux-musl-gcc go build -ldflags "-s -w -linkmode external -extldflags "-static"" -o _bin/linux-amd64 main.go

build+windows:
	CGO_ENABLED=1 GOOS=windows GOARCH=arm64 go build -ldflags "-s -w" -o _bin/windows-arm64.exe main.go
	CGO_ENABLED=1 GOOS=windows GOARCH=amd64 go build -ldflags "-s -w" -o _bin/windows-amd64.exe main.go

build+app: build
	cp _bin/darwin-arm64 _app/ffmate_arm64/ffmate.app/Contents/MacOS/ffmate
	cp _bin/darwin-amd64 _app/ffmate_amd64/ffmate.app/Contents/MacOS/ffmate

update: build
	rm -rf _update
	go-selfupdate -o=_update/ffmate _bin/ $(VERSION)
	aws s3 sync _update s3://ffmate/_update --profile cloudflare-r2 --delete --checksum-algorithm=CRC32

air:
	air -c .air.toml
