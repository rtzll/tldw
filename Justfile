set shell := ["bash", "-cu"]

binary := "tldw"
justfile_dir := justfile_directory()
tunnel_client := env_var_or_default("TLDW_TUNNEL_CLIENT", "tunnel-client")
tunnel_profile := env_var_or_default("TLDW_TUNNEL_PROFILE", "tldw")
tunnel_profile_dir := env_var_or_default("TLDW_TUNNEL_PROFILE_DIR", env_var_or_default("TUNNEL_CLIENT_PROFILE_DIR", env_var_or_default("XDG_CONFIG_HOME", env_var("HOME") + "/.config") + "/tunnel-client"))
tunnel_id := env_var_or_default("TLDW_TUNNEL_ID", "")
mcp_http_command := env_var_or_default("TLDW_MCP_HTTP_COMMAND", "tldw mcp --transport=http")
mcp_http_host := env_var_or_default("TLDW_MCP_HTTP_HOST", "127.0.0.1")
mcp_http_port := env_var_or_default("TLDW_MCP_HTTP_PORT", "8765")
mcp_server_url := env_var_or_default("TLDW_MCP_SERVER_URL", "http://" + mcp_http_host + ":" + mcp_http_port + "/mcp")
tunnel_health_addr := env_var_or_default("TLDW_TUNNEL_HEALTH_ADDR", "127.0.0.1:8080")
launchd_label := env_var_or_default("TLDW_TUNNEL_LAUNCHD_LABEL", "dev.rtzll.tldw.tunnel")
launchd_keychain_service := env_var_or_default("TLDW_TUNNEL_KEYCHAIN_SERVICE", "tldw-tunnel-control-plane-api-key")

default: help

build:
    go build -o {{binary}} -v .

test:
    go test ./...

test-race:
    go test -race ./...

bench:
    go test -run '^$' -bench . -benchmem ./internal/tldw ./internal/ytdlp ./internal/store

fuzz:
    go test ./cmd -run '^$' -fuzz '^FuzzCacheAge$' -fuzztime=5s
    go test ./internal/hex -run '^$' -fuzz '^FuzzHexResponse$' -fuzztime=5s
    go test ./internal/tldw -run '^$' -fuzz '^FuzzParseReference$' -fuzztime=5s
    go test ./internal/ytdlp -run '^$' -fuzz '^FuzzCaptionSelection$' -fuzztime=5s
    go test ./internal/ytdlp -run '^$' -fuzz '^FuzzParseSRT$' -fuzztime=5s

# Run the opt-in end-to-end transcription check (requires network access and yt-dlp).
smoke-transcription:
    go test -tags=smoke ./smoke ./internal/ytdlp -v -count=1

lint:
    golangci-lint run

vulncheck:
    go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

install-tools:
    @echo "Installing golangci-lint..."
    go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

tidy:
    go mod tidy

update:
    go get -u ./...
    go mod tidy

fmt:
    go fmt ./...

check: fmt lint test test-race

tunnel-init:
    #!/usr/bin/env bash
    set -euo pipefail
    test -n "{{tunnel_id}}" || { echo "Set TLDW_TUNNEL_ID=tunnel_..."; exit 1; }
    command -v "{{tunnel_client}}" > /dev/null || { echo "Install tunnel-client with 'brew install openai/tools/tunnel-client' or set TLDW_TUNNEL_CLIENT"; exit 1; }
    "{{tunnel_client}}" init \
        --sample sample_mcp_with_dcr \
        --profile "{{tunnel_profile}}" \
        --profile-dir "{{tunnel_profile_dir}}" \
        --tunnel-id "{{tunnel_id}}" \
        --mcp-server-url "{{mcp_server_url}}" \
        --health-listen-addr "{{tunnel_health_addr}}"

tunnel-doctor:
    command -v "{{tunnel_client}}" > /dev/null || { echo "Install tunnel-client with 'brew install openai/tools/tunnel-client' or set TLDW_TUNNEL_CLIENT"; exit 1; }
    "{{tunnel_client}}" doctor --profile "{{tunnel_profile}}" --profile-dir "{{tunnel_profile_dir}}" --explain

# Edit and validate the existing profile before restarting the background service.
tunnel-update:
    command -v "{{tunnel_client}}" > /dev/null || { echo "Install tunnel-client with 'brew install openai/tools/tunnel-client' or set TLDW_TUNNEL_CLIENT"; exit 1; }
    "{{tunnel_client}}" profiles edit "{{tunnel_profile}}" --profile-dir "{{tunnel_profile_dir}}"
    just --justfile "{{justfile_dir}}/Justfile" tunnel-launchd-install

tunnel-run:
    /bin/bash {{quote(justfile_dir + "/scripts/tunnel-run")}} {{quote(tunnel_client)}} {{quote(tunnel_profile)}} {{quote(mcp_http_command)}} {{quote(mcp_http_host)}} {{quote(mcp_http_port)}} {{quote(tunnel_profile_dir)}}

tunnel-launchd-install:
    /bin/bash "{{justfile_dir}}/scripts/tunnel-launchd" install \
        "{{launchd_label}}" \
        "{{launchd_keychain_service}}" \
        "{{tunnel_client}}" \
        "{{tunnel_profile}}" \
        "{{justfile_dir}}" \
        "{{mcp_http_command}}" \
        "{{mcp_http_host}}" \
        "{{mcp_http_port}}" \
        "{{tunnel_profile_dir}}"

tunnel-launchd-uninstall:
    /bin/bash "{{justfile_dir}}/scripts/tunnel-launchd" uninstall "{{launchd_label}}"

tunnel-launchd-status mode="":
    @/bin/bash "{{justfile_dir}}/scripts/tunnel-launchd" status "{{launchd_label}}" {{quote(mode)}}

tunnel-launchd-restart:
    /bin/bash "{{justfile_dir}}/scripts/tunnel-launchd" restart "{{launchd_label}}"

tunnel-launchd-logs mode="":
    /bin/bash "{{justfile_dir}}/scripts/tunnel-launchd" logs {{mode}}

help:
    @just --list
