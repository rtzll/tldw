# CLI and configuration

Install with `brew install rtzll/tap/tldw`. Homebrew also installs `yt-dlp`
and `ffmpeg`. Run `tldw --help` for the command list or `tldw <command> --help`
for details.

## Get a transcript

Existing captions are free to read. Pass a YouTube URL, a video ID, or a
public X post containing one video.

```bash
tldw transcribe "https://youtu.be/tAP1eZYEuKA"
tldw transcribe "https://x.com/AmpCode/status/2123051353505443912"
tldw transcribe tAP1eZYEuKA --timestamps
tldw transcribe tAP1eZYEuKA -o transcript.txt
tldw cp tAP1eZYEuKA  # Copy the transcript to the clipboard
```

`--timestamps` works with `transcribe` and `cp` and requires captions with
timing data. Omit it for plain text. Summary commands do not accept this flag.
The CLI and [MCP server](mcp.md) share a local transcript cache.

## Videos without captions

Choose how to transcribe the audio if `tldw` confirms that captions are missing:

- **Local:** Install the [Hex CLI](https://github.com/anomalyco/hex/blob/v3.6.1/docs/cli.md)
  and a speech model. Hex runs on your machine without an OpenAI API key.
- **Paid:** Set `OPENAI_API_KEY` and pass `--allow-paid-transcription` to
  send audio to OpenAI for transcription with `gpt-transcribe`.

```bash
tldw transcribe tAP1eZYEuKA --transcription-backend=hex
tldw transcribe tAP1eZYEuKA --allow-paid-transcription
```

Both options also work with `tldw cp` and summaries. They produce plain text.
`--transcription-backend=off` disables a configured Hex fallback for one run.
`--allow-paid-transcription` selects OpenAI for that run even if Hex is configured.
Download errors and [rate limits](troubleshooting.md#youtube-rate-limits)
never trigger paid transcription.

The MCP server has a [separate opt-in for paid transcription](mcp.md#optional-paid-transcription).

## Summarize a video or playlist

CLI summaries require an OpenAI API key, even when you get the transcript
from captions or Hex. The terminal renders Markdown. Redirect the output to
save the Markdown source.

```bash
export OPENAI_API_KEY="your-key"
tldw "https://youtu.be/tAP1eZYEuKA"
tldw tAP1eZYEuKA -p "List the main findings: {{.Transcript}}" > notes.md
tldw "https://youtube.com/playlist?list=PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq"
```

Use a playlist URL to summarize the whole playlist. A video URL with a
`list` parameter selects only that video. Transcript and metadata commands
accept individual videos.

### Control playlist costs

A playlist that fits in one prompt uses one OpenAI summary request. Larger
playlists can cost more: tldw summarizes sections in order, then combines
the notes into one Markdown summary. It reports a split on stderr unless
you pass `--quiet`.

```bash
# Stop before summarizing if the playlist needs more than one call
tldw PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq --playlist-max-requests 1

# Allow up to five calls, including the final summary
tldw PLSE8ODhjZXjYDBpQnSymaectKjxCy6BYq --playlist-max-requests 5 --playlist-token-budget 64000
```

- `--playlist-token-budget` defaults to 96,000 estimated **input** tokens
  per request (range 2,048–256,000), including your prompt template. The
  local `o200k_base` estimate can differ from the model's count. Leave room
  for the answer and message overhead when choosing a budget.
- `--playlist-max-requests` defaults to 16 summary calls (range 1–256).
  A split needs at least two section calls and one final call. If the next
  round would exceed the limit, tldw stops before starting that round.
  Earlier calls can still incur charges. This limit excludes SDK retries
  and separately authorized audio transcription.

![A Markdown summary rendered in the terminal](../assets/cli-tldw-screenshot.png)

## Inspect video details and library stats

```bash
tldw metadata "https://youtu.be/tAP1eZYEuKA" --pretty
tldw metadata tAP1eZYEuKA -o metadata.json
tldw metadata tAP1eZYEuKA --refresh  # Bypass the metadata cache
tldw stats
tldw stats --period month --group-by day
tldw stats --period week --json
```

`tldw stats` adds up the runtime of unique videos in your local metadata
library. Filter by `today`, `week`, `month`, or `all`. Group results by
`day`, `week`, or `month`.

## Manage disk usage

```bash
tldw cache stats
tldw cache prune                      # Preview MP3s older than 30 days
tldw cache prune --older-than 7d       # Preview a shorter retention period
tldw cache prune --older-than 7d --apply
```

`cache stats` counts downloaded audio, structured transcripts, plain-text
files and metadata, including compatibility copies. It excludes logs,
lock files and temporary workspaces. Both commands accept `--json`.

`cache prune` uses the last modification time of each downloaded MP3.
Pass a positive duration such as `48h` or `7d` (one day is 24 hours).
Only `--apply` deletes files. It skips busy or changed downloads and keeps
all transcripts and metadata, including the history used by `tldw stats`.
If you need the audio again, tldw will download it again.

## Configuration

Run [`tldw doctor`](troubleshooting.md#check-the-installation) to check your
installation. Use `tldw doctor --mcp` to check the server configuration.

Run `tldw paths` to find the config, data, and cache directories. The first
summary command creates `config.toml` and `prompt.txt` in the config
directory, preserving any files you already have. Other commands read
existing settings without creating either file. To set defaults, create or
edit `config.toml`:

```toml
openai_api_key = "your-key"
# tldr_model = "gpt-6-luna"
# transcription_backend = "hex"
transcription_timeout = "10m"
prompt = "tldr: {{.Transcript}}"
```

You can also use environment variables:

```bash
export OPENAI_API_KEY="your-key"
export TLDW_TLDR_MODEL="gpt-6-luna"
export TLDW_TRANSCRIPTION_BACKEND="hex"
export TLDW_PROMPT="tldr: {{.Transcript}}"
```

The CLI checks `--model`, `TLDW_TLDR_MODEL`, then `tldr_model` in that order.
The default for a missing or blank setting is GPT-6 Luna (`gpt-6-luna`).
Leave `tldr_model` commented out to follow future defaults. Upgrades preserve
existing overrides. If an older model is no longer supported, remove its
setting or select a supported model.

To change the default summary prompt, edit `prompt.txt` in the config
directory. A `prompt` setting or `--prompt` flag can supply a template or
a path to one. Templates can use `{{.Transcript}}`, `{{.Title}}`,
`{{.Channel}}`, and `{{.Description}}`.

## Using tldw in scripts

Results go to stdout. Prompts, progress, and verbose logs go to stderr.
`tldw --version` and `tldw version` work before configuration. `-v` enables
verbose output.

Summaries prompt for paid transcription only when stdin and stderr are
terminals. Each playlist prompt covers one video. Redirecting stdout alone
still allows prompts. CI and `--non-interactive` disable them.

| Exit code | Meaning |
| --- | --- |
| `0` | Success, including an empty statistics report |
| `1` | Operational failure or partial result |
| `2` | Invalid arguments or required confirmation unavailable |
| `130` | Ctrl+C or declining a confirmation required to finish |
| `128 + signal` | Termination by signal, e.g. `143` for SIGTERM on Unix |

`metadata`, `stats --json` and `cache` commands with `--json` return a JSON error on stderr with `status`,
`reason`, and `message`. A partial `stats --json` report returns the available
totals, `incomplete: true`, and `warnings` on stdout and exits `1`.

A partial playlist exits `1`, with the summary on stdout and skipped videos
on stderr. With prompts disabled and no paid opt-in, `tldw` summarizes the
available videos. If every video needs paid transcription, it exits `2`
and explains how to authorize it.

For `metadata` and `transcribe`, `-o -` writes to stdout. A named file appears
atomically after the command succeeds. Pass `--force` to replace an existing
regular file. New exports have owner-only permissions on Unix. Replacements
preserve the file's permission bits. Use `-o ./-` for a file literally named `-`.
