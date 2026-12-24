# tldw — too long; didn't watch

`tldw` turns a video link into a summary or a timestamped transcript.
Use it in the terminal or ask Claude or ChatGPT to find a specific moment.

It works with YouTube videos and public X posts that contain one video.
The CLI can also summarize an entire YouTube playlist. Large playlists may
use [multiple OpenAI summary requests](docs/cli.md#control-playlist-costs).

## Try it in the terminal

Install with Homebrew and get a transcript from existing captions. No API key required.

```bash
brew install rtzll/tap/tldw
tldw transcribe "https://youtu.be/tAP1eZYEuKA" --timestamps
```

Search the transcript for “Gemini” to find the [first mention at 02:20](https://youtu.be/tAP1eZYEuKA?t=140):

```text
[02:20] When Gemini came out, the really lovely
[02:23] thing is that it can read PDFs.
```

For a **Markdown summary**, the CLI sends the transcript to OpenAI using your API key:

```bash
export OPENAI_API_KEY="your-key"
tldw "https://youtu.be/tAP1eZYEuKA"
```

If a video has no captions, you can [transcribe the audio](docs/cli.md#videos-without-captions)
locally with Hex or opt in to paid OpenAI transcription.

## Ask Claude or ChatGPT

Through MCP, your assistant can read the full transcript or request
[a chapter or time range](docs/mcp.md#read-a-chapter-or-time-range) from timed captions.

- **Claude Desktop:** Run `tldw mcp setup-claude`, then restart Claude Desktop.
- **ChatGPT:** [Connect your local server with OpenAI Secure MCP Tunnel](docs/mcp.md#chatgpt).

Try asking:

> Use tldw on https://youtu.be/tAP1eZYEuKA. How did Thomas use Gemini
> to read research papers? Include timestamps so I can watch those parts.

## Guides

[CLI and configuration](docs/cli.md) · [MCP setup and tools](docs/mcp.md) ·
[Troubleshooting](docs/troubleshooting.md) · [Architecture](docs/architecture.md)
