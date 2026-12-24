# Connect tldw to an assistant

Install `tldw` with `brew install rtzll/tap/tldw`. Its Model Context Protocol
(MCP) server gives your assistant video transcripts and metadata. The assistant
writes the summary or answers your questions. Reading existing captions
through `tldw` requires no OpenAI API key.

## Claude Desktop

```bash
tldw mcp setup-claude
```

This adds `tldw` to your existing `claude_desktop_config.json` and preserves
other servers. Restart Claude Desktop, then try asking:

> Use tldw to summarize https://youtu.be/tAP1eZYEuKA

![Claude reading video metadata and captions with tldw](../assets/claude-tldw-screenshot.png)

## ChatGPT

OpenAI Secure MCP Tunnel connects ChatGPT to your local `tldw mcp` server
without exposing a public HTTP endpoint. You'll need a tunnel ID from
OpenAI Platform and a runtime API key for the tunnel.

### Start the tunnel

The `just` commands use this repository's `Justfile`. Run them from a local
checkout. If you already have one, skip the clone and use that directory.

```bash
brew install openai/tools/tunnel-client just
git clone https://github.com/rtzll/tldw.git
cd tldw

export CONTROL_PLANE_API_KEY="sk-..."  # OpenAI runtime API key
export TLDW_TUNNEL_ID="tunnel_..."     # From Platform tunnel settings

just tunnel-init
just tunnel-doctor
just tunnel-run
```

Open **ChatGPT → Settings → Connectors → Create**, choose **Tunnel**, and
select or paste your tunnel ID. Keep `just tunnel-run` running while you
use the connector. To reuse a summary prompt, save it in a ChatGPT Project
and enable the connector in chats from that project.

### Run at login on macOS

Stop the foreground `just tunnel-run` with Ctrl+C first. Run
`just tunnel-launchd-install` to store the runtime key in Keychain and start
both the local HTTP MCP server and the tunnel at login.

After upgrading `tldw` or `openai/tools/tunnel-client`, run
`just tunnel-launchd-restart` to load the new binary. Use
`just tunnel-launchd-status` to check the service. Set `TLDW_TUNNEL_CLIENT`
if you use a non-Homebrew tunnel client.

### Change the tunnel configuration

By default, the MCP server listens on `127.0.0.1:8765` and the tunnel
client's health and UI listener uses `127.0.0.1:8080`. Set
`TLDW_MCP_HTTP_HOST` or `TLDW_MCP_HTTP_PORT` before `just tunnel-init`
to change the MCP address.

For an existing profile, `just tunnel-update` opens the MCP URL and health
address in `$VISUAL` or `$EDITOR`. The client validates the edited profile
before reinstalling the background service.

The foreground commands and launchd look for profiles in
`TLDW_TUNNEL_PROFILE_DIR`, then `TUNNEL_CLIENT_PROFILE_DIR`, then
`$XDG_CONFIG_HOME/tunnel-client` (usually `~/.config/tunnel-client`).

## Other MCP clients

Use `tldw` as the command and `mcp` as its argument for stdio. For a local
HTTP server, run `tldw mcp --transport=http` and connect to
`http://127.0.0.1:8765/mcp`.

Keep the HTTP listener on loopback. It does not authenticate clients.
The server accepts request bodies up to 256 KiB and processes up to eight
HTTP requests at once across `/mcp` and `/`. Send headers within five
seconds and the full request within 15 seconds. These limits apply to
incoming requests; large transcript responses can still stream. On HTTP
503, wait for the `Retry-After` interval. On HTTP 413, reduce the request size.

## Tools

By default the server exposes two tools. Both accept YouTube videos and
public X posts with one video.

| Tool | When to use it |
| --- | --- |
| `get_youtube_transcript` | Request a full transcript for a summary, or read a known time range. |
| `get_youtube_metadata` | Check caption availability or find a chapter about a specific topic. |

Set `include_metadata=true` on `get_youtube_transcript` to get the transcript
and available details such as title, channel, and chapters in one call.
Set `include_timestamps=true` for timestamped caption lines.

When YouTube limits reads, the metadata and transcript tools return a tool
error with `status: "unavailable"`, `reason: "rate_limited"`, and
`retry_after_seconds`. Wait that long before retrying any uncached YouTube
lookup on this server. Cached results remain available.

### Read a chapter or time range

For a question about one topic, call `get_youtube_metadata` with the video
URL. If `chapters` contains a relevant entry, pass its `start_time` and
`end_time` to `get_youtube_transcript`. Skip the metadata call if you already
know the times. For example, these arguments select “Leveraging AI for research”
at 02:20–03:38 in the [example video](https://youtu.be/tAP1eZYEuKA?t=140):

```json
{
  "url": "https://youtu.be/tAP1eZYEuKA",
  "start_time": 140,
  "end_time": 218,
  "include_timestamps": true
}
```

Times are in seconds and may include fractions. Omit `start_time` to read
from the beginning or `end_time` to read through the end. The start is
inclusive and the end exclusive. Captions that overlap either boundary stay
intact, so the first timestamp can precede the requested start. Omit
`include_timestamps` for plain text. The cache keeps the full transcript.

Range requests require timed captions and never trigger Hex or offer paid
transcription. If the tool returns `status: "unavailable"`, check `reason`:

- `invalid_time_range`: Use a nonnegative start and an end greater than the start.
- `no_captions_in_range`: Check the chapter times or widen the interval.
- `timestamps_unavailable`: Omit both bounds and `include_timestamps` to try
  for a full plain-text transcript.

## Optional paid transcription

Starting with v0.31.0, `transcribe_video_paid` is **off by default**, even
when the server has an OpenAI API key. After upgrading, restart the server
and refresh the tool list in your assistant. With paid transcription off,
missing captions return `unavailable` unless you have enabled [Hex](#local-transcription-with-hex).

To enable paid transcription, provide `OPENAI_API_KEY` to the server or
set `openai_api_key` in its configuration. Add this to the `config.toml`
shown by `tldw paths` and restart the server:

```toml
mcp_allow_paid_transcription = true
```

You can also set `TLDW_MCP_ALLOW_PAID_TRANSCRIPTION=true` or start one
server with `tldw mcp --allow-paid-transcription`. The flag overrides the
environment, which overrides the file. Use `--allow-paid-transcription=false`
to disable it for one run. MCP ignores configuration files in the working
directory unless you select one with `--config`. An explicit opt-in without
a key stops server startup with a configuration error.

The tool sends audio to OpenAI and can incur charges. Enable it only for
trusted clients. When captions are missing, `approval_required` tells the
assistant to ask before calling the tool. The client handles per-video
approval; the server setting grants access to every connected client.
This setting has no effect on [CLI transcription](cli.md#videos-without-captions).

## Local transcription with Hex

Install the [Hex CLI](https://github.com/anomalyco/hex/blob/v3.6.1/docs/cli.md)
and a speech model on the machine running `tldw`. Set
`transcription_backend = "hex"` in [config.toml](cli.md#configuration) and
restart the server, or run `tldw mcp --transcription-backend=hex`.

The server tries captions first. If it confirms they are missing and you
requested the full transcript without timestamps, Hex transcribes the audio
as plain text.

- For `pending`, call the same tool with the same URL after `retry_after_seconds`.
  Repeated calls share the job or read the cached transcript.
- For `queue_full`, wait for the suggested retry interval. The server accepts
  eight jobs at a time. Two can prepare audio concurrently and one can run Hex.
  Caption lookups and cached reads continue independently.

Restarting the server stops unfinished jobs. Completed transcripts stay in
the cache. See [Troubleshooting](troubleshooting.md) for failed or slow calls.
