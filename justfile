fmt:
    gofmt -w .

vet:
    go vet ./...

tidy:
    go mod tidy

# The single source of truth for the version, stamped into the binary at build
# time. Bump it here rather than in Go code.
VERSION := "0.0.39-alpha"
LDFLAGS := "-X github.com/MamunAlshawa/PodmeCli/internal/store.Version=" + VERSION
PROD_LDFLAGS := "-s -w " + LDFLAGS + " -X github.com/MamunAlshawa/PodmeCli/cmd.logLevelName=warn"

# Build the Nuxt SPA and copy it into the Go embed directory.
ui:
    cd web && bun install --frozen-lockfile && bun run generate
    rm -rf internal/web/dist
    cp -r web/.output/public internal/web/dist
    touch internal/web/dist/.gitkeep

# Development build with the UI embedded.
build-ui: ui build

# Development build.
build:
    go build -ldflags "{{LDFLAGS}}" -o podmecli .

# Production build: strips binary metadata and drops the log level to warn, so
# debug-level narration is silenced but warnings and errors stay visible. Pass
# --verbose to a production binary to get the full trace back.
build-prod: ui
    go build -ldflags "{{PROD_LDFLAGS}}" -o podmecli .

# Release archive downloaded by install.sh. CGO is off so the binary is static
# and runs on older glibc than the machine that built it.
package: ui
    rm -rf dist
    mkdir -p dist
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "{{PROD_LDFLAGS}}" -o dist/podmecli .
    cd dist && zip -q podme-linux-amd64.zip podmecli
    cd dist && sha256sum podme-linux-amd64.zip > podme-linux-amd64.zip.sha256

# Run before tagging a release. A published tag is immutable: bump VERSION
# instead of moving the tag and replacing its asset.
release-check:
    @test -z "$(git tag -l 'v{{VERSION}}')" || { echo "v{{VERSION}} is already tagged; bump VERSION in the justfile"; exit 1; }

lint:
    @command -v golangci-lint >/dev/null || { echo "golangci-lint is not installed (see https://golangci-lint.run)"; exit 1; }
    golangci-lint run

fmt-web:
    cd web && bun run format

check-web:
    cd web && bun run lint && bun run format:check && bun run typecheck

# Store checkout checked for drift. Point STORE at your clone when it is not a
# sibling of this repository.
STORE := "../PodmeStore"

check:
    test -z "$(gofmt -l .)"
    go vet ./...
    go run . store gen --store {{STORE}} --check

default: fmt vet tidy build
