# tldw architecture

`tldw` is a CLI and MCP server built around one transport-neutral application
module. Dependencies point inward: transports compose the application, while the
application knows only domain interfaces.

Release archives include all four guides and their screenshots. Links to Go
files in this guide are relative to the [source repository](https://github.com/rtzll/tldw).

## Package map

```text
main.go
└── cmd/                    Cobra commands, terminal presentation, composition
    ├── build.go            Constructs production adapters and the engine
    ├── flags.go            Maps Cobra flags into runtime configuration
    ├── summary.go          Summary progress and presentation
    └── mcp.go              Starts the MCP transport

internal/
├── tldw/                   Domain model and application workflows
├── store/                  Filesystem transcript/metadata adapter
├── ytdlp/                  Video adapter
│   ├── client.go           Construction, public interface, shared command policy
│   ├── metadata.go         Video metadata and caption-language discovery
│   ├── captions.go         Caption selection, download, and cache lookup
│   ├── srt.go              Deterministic subtitle parsing and normalization
│   ├── audio.go            Audio download and cache placement
│   └── playlist.go         Playlist decoding and video-reference validation
├── openai/                 OpenAI summaries, transcription and ffmpeg audio preparation
├── mcp/                    MCP tools and HTTP/stdio transports
├── telemetry/              Trace provider, local span recorder and OTLP export
├── process/                External command execution and error reporting
├── config.go               XDG configuration used by CLI composition
└── prompt.go               Filesystem-backed prompt template adapter

smoke/
└── transcription_test.go   Opt-in real CLI + HTTP MCP transcription check
```

## Dependency direction

```text
cmd ───────────────► tldw
 │                    ▲
 ├──► store ──────────┤
 ├──► ytdlp ──────────┤
 ├──► hex ────────────┤
 ├──► openai ─────────┤
 └──► mcp ────────────┘

ytdlp ──► process
hex ────► process
openai ─► process
```

`internal/tldw` does not import transports or concrete adapters. It defines the
interfaces for video access, persistence, AI work, prompt construction, and
logging. [cmd/build.go](../cmd/build.go) supplies the concrete implementations.

Each CLI invocation owns its Cobra command tree and configuration. `stats`
computes its report from `MetadataScan` directly. Metadata lookups and
caption-only requests need just the video adapter and store. MCP constructs
the OpenAI adapter only when paid transcription is enabled. Only summary
commands initialize prompt templates and apply the summary timeout.

## Primary workflow

1. A CLI command or MCP tool parses input into a validated `tldw.ContentRef`.
2. The transport calls `tldw.VideoLibrary` for metadata and transcripts.
   `tldw.Engine` adds prompts and summaries on top of that library.
3. The library checks the store through its persistence interface.
4. On a miss, the engine asks yt-dlp for metadata, captions, or audio.
5. Audio transcription uses the chosen Hex or OpenAI adapter. Summaries go through OpenAI.
6. CLI or MCP formats the result for its caller.

The CLI, summaries, playlists, and MCP tools all call `VideoLibrary.Transcript`.
The caller chooses one acquisition intent. Both timestamped intents can only
fetch captions. A playlist that prompts for paid transcription starts each
item with free captions and applies approval to that item alone.

MCP validates [time ranges](mcp.md#read-a-chapter-or-time-range) before
acquisition. Either bound selects `TimestampedCaptions`, even for plain-text
output. `Transcript.RenderRange` filters the full transcript after acquisition
so every chapter shares the same cache entry and per-video lock.

The [playlist planner](../internal/tldw/playlist_summary.go) checks the
rendered prompt against an offline `o200k_base` token estimate. It prefers
video boundaries and can split a long video at line, word or UTF-8 boundaries.
It plans each round before sending requests, reserving a call for synthesis.
If the ordered notes still exceed the budget, the planner repeats the process.
Cancellation, a failed request, a lack of progress or the request cap stops
the workflow. [Playlist limits](cli.md#control-playlist-costs)

On a cache miss, `readCaptions` owns caption recovery. A missing track triggers
a metadata refresh and one retry if captions remain available. A retryable
download failure gets a second attempt after one second. If both attempts
returned empty YouTube caption responses, tldw waits another 10 seconds before
a final attempt. Each YouTube download also uses yt-dlp’s five-second subtitle
delay. The request context covers every wait and download. Only confirmed
caption absence can trigger audio transcription. The engine checks whether the
request permits it. [Caption recovery](../internal/tldw/captions.go)

YouTube throttling is shared across requests. After a rate limit, one caller
probes for recovery when the delay expires. Its success can reopen access only
if no newer rate limit has arrived. Each transcript request also has a bounded
wait across its metadata and caption reads. [YouTube cooldown](../internal/tldw/youtube_cooldown.go)

MCP registers the paid tool only on [explicit opt-in](mcp.md#optional-paid-transcription).
The CLI can read cached paid transcripts without a key. On a miss, the engine
checks the paid adapter's configuration before downloading audio.
Paid transcription prepares and size-checks every audio chunk before the first
upload. The request owns its temporary split directories and cleans them up on
every exit. The downloaded source audio stays in the cache. [Audio preparation](../internal/openai/client.go)

Hex audio preparation and inference each have their own concurrency limit and
start their processing timeout after acquiring a slot. Hex uses a separate
per-video cache lock so a pending job can coexist with caption reads for the
same video. MCP confirms caption absence before admitting background work, and
repeat calls for the same video share the job. The server context owns accepted
jobs so a caller deadline ends the wait while downloads and inference continue.
The `mcp.hex.job` span belongs to the trace that started the job. Follow-up
tool calls link to that span and record their response status. The first call
that observes completion records `tldw.hex.pickup_delay_ms`.
[Hex stages](../internal/tldw/hex.go) · [MCP jobs](../internal/mcp/hex_jobs.go)

## Tracing

The CLI owns one OpenTelemetry provider per invocation. The MCP server owns one
for its lifetime. Application and adapter operations inherit the active span’s
provider through `context.Context`. Pass the derived context to child work,
including callbacks admitted by the YouTube cooldown. Each admitted fetch
records its own attempt. The cooldown keeps only the span context that
established its current deadline and links waiting requests back to that fetch.
A probe starts with a failed outcome until the fetch returns. A rate limit
updates the cooldown window. Only a successful probe from the current generation
can reopen access. Cancellation, failure, and panic release the probe and wake
waiting requests so another caller can try.
[Cooldown implementation](../internal/tldw/youtube_cooldown.go)

HTTP records arrival before routing or protocol validation and returns its
trace ID in `X-Tldw-Trace-Id`. Each MCP tool records its own outcome, including
tool errors carried by HTTP 200. W3C trace context in MCP `_meta` takes
precedence over HTTP headers. When the HTTP and MCP parents differ, the spans
link in both directions. Stdio callers can supply the same metadata and see
how long they waited for the serialized handler. The local HTTP listener is
the first observable boundary when an upstream client supplies no context.
[MCP instrumentation](../internal/mcp/tracing.go)

The local recorder writes a start and an end record for each span. End records
include elapsed time, outcome, attributes, events, and causal links when
present. OTLP batches completed spans and gets a bounded flush on shutdown.
Tracing records all spans when either sink is configured. Local files are
append-only and retention is managed by the operator.
[Provider and export](../internal/telemetry/runtime.go) · [Reading traces](troubleshooting.md#trace-a-failed-mcp-request)

Use stable operation names and bounded failure categories. Video IDs, caption
languages, subprocess exit codes and HTTP statuses are useful diagnostic
fields. Keep raw URLs, arbitrary headers, user input, prompts, transcripts,
credentials, and subprocess output out of span names, attributes and events.
Use span links for dependencies between requests and parent spans for work
performed by one request. The concurrency regression test asserts that a second
video can be deferred without running yt-dlp and identifies the first video’s
fetch as the cause. [Concurrency regression test](../internal/ytdlp/tracing_test.go)

## Persistence

Each engine keeps the 256 most recently used video metadata snapshots in
memory. Eviction leaves the metadata on disk and preserves first-seen dates
for `tldw stats`. A cache hit returns a copy owned by the caller.

The filesystem store owns all on-disk formats:

- `<video-id>.captions.transcript.json` — captions with verified origin and optional timing
- `<video-id>.paid.transcript.json` — paid plain-text transcript
- `<video-id>.hex.transcript.json` — plain-text transcript generated by Hex
- `<video-id>.transcript.json` — earlier single-record format, read by recorded origin
- `<video-id>.txt` — plain-text compatibility copy of the most recently saved transcript
- `<video-id>.meta.json` — versioned metadata cache with first-seen time used by
  unique-video stats

Path validation is inside the store adapter. Audio files live under the XDG
cache directory. Paid and Hex transcription hold a shared per-video audio
lock from download through inference. `cache prune --apply` tries an exclusive
lock, checks that the file is still the same regular MP3, then removes it.
Preview scans do not acquire locks or delete files. [Cache maintenance](../internal/store/cache.go)

The engine checks the transcript cache after acquiring the per-video lock.
Concurrent CLI and MCP processes can reuse the completed result. Each file is
published atomically. Structured JSON is committed first and stays authoritative
if writing the plain-text copy fails. A separate metadata lock protects the
original first-seen time across concurrent updates. [Filesystem store](../internal/store/file.go)

## Verification

- `go test ./...` runs deterministic package and workflow tests.
- `go test -race ./...` checks concurrent paths under the race detector.
- `just bench` measures metadata cache hits, transcript rendering, playlist
  formatting and token budgeting, disk usage scans and SRT parsing using local
  fixtures. Compare `ns/op`, `B/op`
  and `allocs/op` on the same machine. No network calls or API key are needed.
- `just fuzz` exercises cache ages, Hex responses, video references, caption
  selection and SRT parsing for five seconds each.
- `just lint` runs the standard golangci-lint checks plus `modernize` and
  `unconvert`, using the same configuration as CI.
- `just vulncheck` checks the current build against the Go vulnerability database.
- `just smoke-transcription` builds the real binary and fetches captions for
  the [example video](../README.md#try-it-in-the-terminal) independently
  through the CLI and HTTP MCP. With yt-dlp off its path, the CLI must reproduce
  the timestamped MCP result exactly from the cache. Set `TLDW_SMOKE_VIDEO_URL`
  to change the YouTube fixture.

The smoke suite uses isolated temporary XDG directories and free captions.
It also checks two public X posts with a cold cache for each transport. The
captioned post must produce matching text. For the uncaptioned post, the CLI
explains how to opt in to paid transcription and the default MCP server
reports unavailable captions without offering the paid tool.

The smoke test is opt-in because it requires `yt-dlp` and network access. Pull
requests, pushes to `main`, and releases run module tidiness, tests with
the race detector, `govulncheck`, and lint in CI.
