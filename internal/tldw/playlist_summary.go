package tldw

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/tiktoken-go/tokenizer/codec"
)

const (
	DefaultPlaylistTokenBudget = 96000
	DefaultPlaylistMaxRequests = 16
)

// SetLimits bounds each rendered prompt and the total number of summary calls.
func (r *PlaylistSummaryRequest) SetLimits(tokenBudget, maxRequests int) error {
	if tokenBudget < 2048 || tokenBudget > 256000 {
		return fmt.Errorf("playlist token budget must be between 2048 and 256000")
	}
	if maxRequests < 1 || maxRequests > 256 {
		return fmt.Errorf("playlist request limit must be between 1 and 256")
	}
	r.tokenBudget, r.maxRequests = tokenBudget, maxRequests
	return nil
}

// o200k_base is a local estimate. Small prompts cannot have more byte-pair
// tokens than bytes, so ordinary requests need no vocabulary initialization.
var playlistEncoding = sync.OnceValue(codec.NewO200kBase)

func (app *Engine) summarizePlaylist(ctx context.Context, title, source string, request PlaylistSummaryRequest) (string, error) {
	remaining := request.maxRequests
	for {
		prompts, err := app.planPlaylist(ctx, title, source, request.tokenBudget, remaining)
		if err != nil {
			return "", fmt.Errorf("planning playlist summary after %d requests: %w", request.maxRequests-remaining, err)
		}
		if len(prompts) > 1 && request.OnSplit != nil {
			request.OnSplit(len(prompts))
		}
		var notes strings.Builder
		fmt.Fprintf(&notes, "Playlist: %s\n\nCombine these section summaries in playlist order:\n", title)
		for i, prompt := range prompts {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			markdown, err := app.ai.Summary(ctx, prompt)
			if err != nil {
				return "", fmt.Errorf("generating playlist summary (request %d): %w", request.maxRequests-remaining+1, err)
			}
			remaining--
			if len(prompts) == 1 {
				return markdown, nil
			}
			fmt.Fprintf(&notes, "\nSection %d:\n%s\n", i+1, markdown)
		}
		if notes.Len() >= len(source) {
			return "", fmt.Errorf("playlist section summaries did not shrink; request shorter summaries or increase the token budget")
		}
		source = notes.String()
	}
}

// Plan a complete round before spending any of its calls. Each split also
// needs at least one later call to combine the intermediate results.
func (app *Engine) planPlaylist(ctx context.Context, title, source string, budget, remaining int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Probe a bounded prefix first. Expand only if it fits: some templates
	// compress the source, and splitting those would incur unnecessary calls.
	window := 8 * budget
	for {
		n := playlistBreak(source, window)
		prompt, tokens, err := app.playlistPrompt(source[:n], "", budget)
		if err != nil {
			return nil, err
		}
		if tokens > budget {
			window = scaledCut(n, budget, tokens)
			break
		}
		if n == len(source) {
			return []string{prompt}, nil
		}
		window *= 2
	}

	var prompts []string
	for len(source) > 0 {
		if len(prompts)+1 >= remaining || remaining < 3 {
			return nil, fmt.Errorf("playlist would exceed the summary request limit; increase --playlist-max-requests or --playlist-token-budget")
		}
		instruction := fmt.Sprintf("Prepare concise notes for part %d of playlist %q. Preserve the details needed for the final summary in under 400 words.\n\n", len(prompts)+1, title)
		prompt, n, err := app.playlistPart(ctx, source, instruction, budget, window)
		if err != nil {
			return nil, err
		}
		prompts = append(prompts, prompt)
		source = source[n:]
		// Allow for a change in language or token density in the next part.
		window = min(8*budget, max(budget, n+n/4))
	}
	return prompts, nil
}

func (app *Engine) playlistPrompt(source, instruction string, budget int) (string, int, error) {
	prompt, err := app.promptManager.CreatePrompt(source, nil)
	if err != nil {
		return "", 0, fmt.Errorf("creating prompt: %w", err)
	}
	prompt = instruction + prompt
	if len(prompt) <= budget {
		return prompt, len(prompt), nil
	}
	tokens, err := playlistEncoding().Count(prompt)
	if err != nil {
		return "", 0, fmt.Errorf("counting playlist tokens: %w", err)
	}
	return prompt, tokens, nil
}

func (app *Engine) playlistPart(ctx context.Context, source, instruction string, budget, window int) (string, int, error) {
	n := playlistBreak(source, window)
	// Custom templates may repeat or transform the transcript. Measure the
	// complete rendered prompt again after each cut, including instructions.
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		prompt, tokens, err := app.playlistPrompt(source[:n], instruction, budget)
		if err != nil {
			return "", 0, err
		}
		if tokens <= budget {
			return prompt, n, nil
		}
		// Account for fixed overhead instead of repeatedly shrinking the
		// transcript when a large template consumes most of the budget.
		empty, err := app.promptManager.CreatePrompt("", nil)
		if err != nil {
			return "", 0, fmt.Errorf("creating prompt: %w", err)
		}
		overhead, err := playlistEncoding().Count(instruction + empty)
		if err != nil {
			return "", 0, fmt.Errorf("counting playlist template tokens: %w", err)
		}
		if overhead >= budget {
			break
		}
		n = playlistBreak(source, scaledCut(n, budget-overhead, tokens-overhead))
	}
	return "", 0, fmt.Errorf("playlist prompt leaves no room for the transcript; shorten the template or increase --playlist-token-budget")
}

func scaledCut(bytes, budget, tokens int) int {
	return int(int64(bytes) * int64(budget) * 95 / (int64(tokens) * 100))
}

// Prefer complete videos, then lines and words near the target. An oversized
// single cue may have no whitespace, so always allow a UTF-8 boundary.
func playlistBreak(text string, target int) int {
	if target >= len(text) {
		return len(text)
	}
	for _, separator := range []string{"\n\n---\n\n", "\n", " "} {
		if i := strings.LastIndex(text[:target], separator); i >= target*2/3 {
			return i + len(separator)
		}
	}
	for target > 0 && !utf8.RuneStart(text[target]) {
		target--
	}
	return target
}
