# Troubleshooting

## Check the installation

Run `tldw doctor` in the same environment as the CLI, or `tldw doctor --mcp`
in the environment used to launch the server. Pass the same `--config` if you
use one. MCP ignores implicit working-directory settings. The command checks
the configuration for a new process; it doesn't query a running server.

The report shows which executables are on `PATH`, checks storage paths and
flags invalid settings. It doesn't run external programs, test writes, verify
credentials or download a video. A missing OpenAI key is normal for captions.
Enabling Hex or paid MCP transcription makes the corresponding audio tools
required. Configure a speech model separately for Hex.

Use `--json` for an array of `name`, `status` and `message` checks on stdout.
Any `fail` makes the command exit `1` after printing the report. `warn` and
`info` describe optional features and don't change the exit code.

## Missing captions or timestamps

Run `tldw metadata <video-id> --refresh --pretty` to check which captions
are available. `tldw` prefers original English automatic captions, then
manual English captions, then a direct track in another language. It requests
one track per download and excludes automatic translations.

If the video has no captions, omit `--timestamps` and choose a
[plain-text transcription option](cli.md#videos-without-captions).
`tldw` caches a report of missing captions for 15 minutes. It checks again
before falling back to paid transcription. For a failed check, download,
file read, or subtitle parse, the CLI shows the underlying error. MCP returns
a short description to keep local paths, command output and provider responses
private. [Trace the request](#trace-a-failed-mcp-request) or reproduce it
locally with `tldw transcribe <video-id> --verbose`.

## YouTube rate limits

If `tldw` suggests a retry time, wait before requesting another uncached
YouTube video. Metadata and caption requests share a cooldown in the running
process. Cached results and X posts remain available. A caption rate limit
never triggers paid transcription.

`tldw` honors `Retry-After` when yt-dlp reports one. Otherwise:

- A rate limit with a sign-in challenge starts a one-minute cooldown.
  Repeated challenges increase it to two, four, then five minutes.
- Other rate limits start at about 10 seconds and double up to two minutes.
- A sign-in prompt alone does not start a cooldown.

One request checks for recovery when the cooldown expires. Each call can
retry once and spend up to 20 seconds waiting, subject to its own deadline.
For longer waits, [MCP tools](mcp.md#tools) return `retry_after_seconds`.

Even without a rate limit, YouTube metadata and playlist lookups use yt-dlp's
0.75-second delay between extraction requests. The first caption download
can reuse a track found by the same process in the past minute. Retries look
up the video again. Both paths wait five seconds before requesting subtitles.

## Trace a failed MCP request

Run `tldw paths` to find the config and cache directories. Set
`mcp_log_enabled = true` in `config.toml` and restart the server. For the
[launchd tunnel](mcp.md#run-at-login-on-macos), run `just tunnel-launchd-restart`.

Reproduce the error and look up its `trace_id` in `mcp.log` in the cache
directory. With the default macOS cache location and `jq` installed:

```bash
id='paste-the-32-character-trace-id-here'
log="$HOME/Library/Caches/tldw/mcp.log"
jq -Rc --arg id "$id" 'fromjson? | select(.trace_id == $id)' "$log"
```

`just tunnel-launchd-logs --tail` follows the tunnel logs and the local MCP
trace file when present. If there is no HTTP arrival around a failure, check
the server startup record and the tunnel logs for the same time window.
The trace omits raw command output, full URLs, prompts, and transcripts.

| What you see | What to check |
| --- | --- |
| An HTTP arrival and response without a `tools/call` span | Check the HTTP status, route, and any linked MCP trace. Discovery and initialization also stop here. |
| `yt-dlp.captions` ends with `http.response.status_code = 429` | The subprocess observed a rate limit. Its parent `youtube.fetch` records the attempt and cooldown. |
| `yt-dlp.captions` ends with `error.type = empty_caption_response` | yt-dlp received no caption bytes. After two empty YouTube downloads, `tldw` waits 10 seconds and tries once more. Each `captions.acquire` span records its attempt number. |
| `youtube.read` has a `cooldown.deferred` event | The remaining cooldown exceeded the request's wait budget. Follow `links[].trace_id` and `span_id` to the fetch that set the deadline. |
| `audio.acquire` is slow | Compare `yt-dlp.audio.lookup`, `yt-dlp.audio.download`, `ffmpeg.convert`, and `audio.cache.write`. A cache hit reuses the saved MP3. |
| `hex.audio.prepare.wait` or `hex.transcribe.wait` is slow | The job waited for a slot. The span reports how many slots were in use when the wait started. The processing timeout starts once the job acquires a slot. |
| A local `span.start` has no matching `span.end` | That stage may still be running, or the process or log may have been interrupted. |

### Interpret downloader errors

`tldw.yt_dlp.version` identifies the installed release or nightly build when
available. A failed subprocess records its exit code and HTTP status when
available. `error.type` describes the final error. Unrecognized diagnostics
use `process_failed`.

`tldw.yt_dlp.rate_limited` and `tldw.yt_dlp.sign_in_required` include earlier
diagnostics. Both can be true when a 429 warning precedes a sign-in prompt.
On `youtube.fetch` and `cooldown.deferred`, `tldw.cooldown.source` identifies
the active delay as `retry_after`, `sign_in_backoff`, or `backoff`.

`tldw` uses yt-dlp's player selection for YouTube metadata and captions.
Compare `tldw.caption.player_client` on completed `yt-dlp.captions` spans
across successful and failed attempts for the same video. It identifies
the player that supplied the subtitle URL, such as `tv_samsung` or `web`.
`unknown` means yt-dlp did not identify a recognized client.
`tldw.caption.reused_metadata=true` means the download used the preceding
metadata lookup and skipped a second watch-page lookup.

For audio downloads, yt-dlp's progress markers separate media lookup,
transfer, and MP3 conversion. The download span records bytes transferred
and, where available, the media duration and whether the input included video.
`tldw.audio.timing_complete=false` on `yt-dlp.audio` means the process ended
before all markers arrived. An open stage closes with
`tldw.audio.stage_complete=false` in that case.

## Trace a CLI command

Set `TLDW_TRACE_LOG` to an append-only JSON lines file. The same variable
overrides the MCP log path.

```bash
TLDW_TRACE_LOG="$PWD/tldw-trace.jsonl" tldw transcribe tAP1eZYEuKA
```

For a trace viewer, set `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318`
in the CLI or MCP environment to send spans over OTLP/HTTP. For a custom
trace URL, use `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` with the full path,
including `/v1/traces`. Search for the trace ID or the service `tldw`.
Local logging works independently of the collector.
[OTLP endpoint configuration](https://opentelemetry.io/docs/languages/sdk-configuration/otlp-exporter/)

## Find out why a Hex transcription took so long

Use the [MCP trace log](#trace-a-failed-mcp-request) to separate time spent
waiting in the queue, preparing audio, running Hex, and waiting for the
assistant to request the result. Enter a YouTube video ID or `x.<post-id>`
to inspect the most recent completed job for that video.

```bash
video='x.2123846497540489345'
log="$HOME/Library/Caches/tldw/mcp.log"
jq -Rsr --arg video "$video" '
  [split("\n")[] | fromjson? | select(.event? == "span.end")] as $spans
  | ($spans | map(select(.msg == "mcp.hex.job" and
      .attributes["tldw.video.id"] == $video)) | last) as $job
  | if $job == null then "No completed Hex job for \($video)"
    else
      ($spans | map(select(.trace_id == $job.trace_id and
        .span_id == $job.parent_span_id)) | first // $job) as $request
      | [($request | recurse(.span_id as $parent | $spans[]
          | select(.trace_id == $job.trace_id and .parent_span_id == $parent))),
         ($spans[] | select(any(.links[]?;
          .trace_id == $job.trace_id and .span_id == $job.span_id)))]
      | sort_by(.start)
      | (["span", "duration_ms", "status", "bytes", "pickup_delay_ms"],
         (.[] | select(.msg | test("^(mcp\\.hex\\.job|tools/call |transcript\\.|audio\\.|hex\\.|yt-dlp\\.|ffmpeg\\.)"))
           | [.msg, .duration_ms,
              (.attributes["tldw.transcript.status"] // .attributes["error.type"] // .outcome),
              (.attributes["tldw.audio.download.bytes"] // .attributes["tldw.audio.bytes"] // ""),
              (.attributes["tldw.hex.pickup_delay_ms"] // "")]))
      | @tsv
    end
' "$log"
```

`mcp.hex.job` measures server work from admission through completion. Its
child spans show queue waits and processing in milliseconds. The download
row shows transferred bytes, and the cache write row shows the size of the
saved MP3. `pickup_delay_ms` measures the time between job completion and
the first call that observes it. For tunnel transport timing, compare the
MCP call timestamps with the tunnel log.
