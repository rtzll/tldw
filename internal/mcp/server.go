package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rtzll/tldw/internal/telemetry"
	"github.com/rtzll/tldw/internal/tldw"
)

// MCPServer wraps the MCP server and application dependencies
type MCPServer struct {
	engine                 MCPApplication
	log                    *slog.Logger
	tracer                 trace.Tracer
	version                string
	hexJobs                *hexJobs
	allowPaidTranscription bool
}

type MCPApplication interface {
	MetadataFor(context.Context, tldw.ContentRef) (*tldw.VideoMetadata, error)
	Transcript(context.Context, tldw.ContentRef, tldw.TranscriptRequest) (*tldw.Transcript, error)
}

const (
	mcpMethodCallTool = "tools/call"

	mcpGetMetadataDescription       = "Get title, channel, duration, caption availability and chapters for a YouTube video or single-video X post. For a specific topic, look for a relevant chapter and pass its start_time and end_time to get_youtube_transcript."
	mcpGetTranscriptDescription     = "Get free captions for a YouTube video or single-video X post. Call directly for a full transcript, summary or known time range. Set include_metadata=true for video details in the same call. For a specific topic, use get_youtube_metadata to find chapter times first."
	mcpHexTranscriptDescription     = mcpGetTranscriptDescription + " If captions are missing, Hex can transcribe the whole video when no range or timestamps are requested. For pending results, repeat the call after retry_after_seconds."
	mcpPaidTranscriptionDescription = "Transcribe a YouTube video or single-video X post using OpenAI's gpt-transcribe model (PAID). Requires OPENAI_API_KEY. Use only when captions are unavailable and the user explicitly approves the cost."
)

type mcpGetMetadataInput struct {
	URL string `json:"url" jsonschema:"YouTube video URL or single-video X post URL"`
}

type mcpGetTranscriptInput struct {
	URL               string   `json:"url" jsonschema:"YouTube video URL or single-video X post URL"`
	StartTime         *float64 `json:"start_time,omitempty" jsonschema:"Inclusive start in seconds, at least zero. Omit to start at the beginning. Ranges require timed captions."`
	EndTime           *float64 `json:"end_time,omitempty" jsonschema:"Exclusive end in seconds, greater than start_time. Omit to read through the end. Includes whole overlapping captions."`
	IncludeTimestamps bool     `json:"include_timestamps,omitempty" jsonschema:"Prefix caption lines with their original video timestamps. Optional even for a time range."`
	IncludeMetadata   bool     `json:"include_metadata,omitempty" jsonschema:"Include video details such as the title, channel, and chapters in the same call."`
}

func (input mcpGetTranscriptInput) hasRange() bool {
	return input.StartTime != nil || input.EndTime != nil
}

func (input mcpGetTranscriptInput) output(ref tldw.ContentRef) mcpCaptionOutput {
	return mcpCaptionOutput{
		URL: ref.URL(), IncludeTimestamps: input.IncludeTimestamps,
		StartTime: input.StartTime, EndTime: input.EndTime,
	}
}

type mcpPaidTranscriptionInput struct {
	URL               string `json:"url" jsonschema:"YouTube video URL or single-video X post URL"`
	IncludeTimestamps bool   `json:"include_timestamps,omitempty" jsonschema:"Omit or set to false. Paid transcription returns plain text."`
}

type mcpChapterOutput struct {
	StartTime float64 `json:"start_time" jsonschema:"Video chapter start time in seconds"`
	EndTime   float64 `json:"end_time" jsonschema:"Video chapter end time in seconds"`
	Title     string  `json:"title" jsonschema:"Video chapter title"`
}

type mcpMetadataResult struct {
	mcpMetadataOutput
	Status            string `json:"status,omitempty" jsonschema:"Unavailable during a YouTube cooldown"`
	Reason            string `json:"reason,omitempty" jsonschema:"Reason video metadata is unavailable"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty" jsonschema:"Wait before retrying any uncached YouTube read"`
}

// Keep successful zero values on the wire, but omit all video fields during a cooldown.
type mcpMetadataOutput struct {
	Title            *string            `json:"title,omitempty" jsonschema:"Video title"`
	Channel          *string            `json:"channel,omitempty" jsonschema:"Upload channel or X account name"`
	Creators         []string           `json:"creators,omitempty" jsonschema:"Creators or collaborators associated with the video"`
	DurationSeconds  *float64           `json:"duration_seconds,omitempty" jsonschema:"Duration in seconds"`
	Description      *string            `json:"description,omitempty" jsonschema:"Video description"`
	Language         string             `json:"language,omitempty" jsonschema:"Detected video language"`
	HasCaptions      *bool              `json:"has_captions,omitempty" jsonschema:"Whether captions are available"`
	CaptionLanguages []string           `json:"caption_languages,omitempty" jsonschema:"Available caption language codes"`
	Tags             []string           `json:"tags,omitempty" jsonschema:"Video tags"`
	Categories       []string           `json:"categories,omitempty" jsonschema:"Video categories"`
	Chapters         []mcpChapterOutput `json:"chapters,omitempty" jsonschema:"Video chapters"`
}

type mcpTranscriptOutput struct {
	URL               string `json:"url" jsonschema:"Requested YouTube video URL or single-video X post URL"`
	Transcript        string `json:"transcript,omitempty" jsonschema:"Transcript text when available"`
	Source            string `json:"source,omitempty" jsonschema:"Transcript source (captions, hex, or paid_transcription)"`
	IncludeTimestamps bool   `json:"include_timestamps" jsonschema:"Whether timestamps were requested in the transcript text"`
}

type mcpCaptionOutput struct {
	mcpTranscriptOutput
	StartTime         *float64           `json:"start_time,omitempty" jsonschema:"Requested inclusive start in seconds, when supplied"`
	EndTime           *float64           `json:"end_time,omitempty" jsonschema:"Requested exclusive end in seconds, when supplied"`
	Metadata          *mcpMetadataOutput `json:"metadata,omitempty" jsonschema:"Video details when requested and available"`
	Status            string             `json:"status" jsonschema:"Transcript status (ready, pending, unavailable, or approval_required)"`
	Backend           string             `json:"backend,omitempty" jsonschema:"Backend that transcribed or is transcribing the audio"`
	Reason            string             `json:"reason,omitempty" jsonschema:"Reason the transcript is unavailable"`
	RetryAfterSeconds int                `json:"retry_after_seconds,omitempty" jsonschema:"Suggested wait before retrying with the same URL"`
	NextTool          string             `json:"next_tool,omitempty" jsonschema:"Paid tool to offer for explicit user approval"`
}

type Option func(*MCPServer)

// WithPaidTranscription exposes the separate paid tool on both transports.
func WithPaidTranscription() Option {
	return func(s *MCPServer) { s.allowPaidTranscription = true }
}

// NewMCPServer creates a server with only free tools unless explicitly enabled.
func NewMCPServer(engine MCPApplication, version string, logger *slog.Logger, tracer trace.Tracer, options ...Option) *MCPServer {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if tracer == nil {
		tracer = noop.NewTracerProvider().Tracer("mcp")
	}
	server := &MCPServer{engine: engine, version: version, log: logger, tracer: tracer}
	for _, option := range options {
		option(server)
	}
	if app, ok := engine.(interface{ HexEnabled() bool }); ok && app.HexEnabled() {
		server.hexJobs = &hexJobs{}
	}
	return server
}

// Each transport owns its protocol server and its middleware.
func (s *MCPServer) protocolServer(ctx context.Context, transport string) *mcp.Server {
	mcpServer := mcp.NewServer(&mcp.Implementation{
		Name:    "tldw-server",
		Version: s.version,
	}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{ListChanged: true},
		},
	})

	if transport == "stdio" {
		mcpServer.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			serialized := serializeStdioToolCalls(next)
			return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
				if call, ok := request.(*mcp.CallToolRequest); s.hexJobs != nil && ok && call.Params != nil && call.Params.Name == "get_youtube_transcript" {
					return next(ctx, method, request)
				}
				return serialized(ctx, method, request)
			}
		})
	}
	mcpServer.AddReceivingMiddleware(traceToolCalls(s.tracer, transport))
	s.registerTools(ctx, mcpServer)
	return mcpServer
}

func serializeStdioToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	token := make(chan struct{}, 1)
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		if method != mcpMethodCallTool {
			return next(ctx, method, request)
		}

		_, wait := telemetry.Start(ctx, "mcp.stdio.wait")
		select {
		case token <- struct{}{}:
			defer func() { <-token }()
			tldw.EndOperation(wait, ctx.Err())
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		case <-ctx.Done():
			tldw.EndOperation(wait, ctx.Err())
			return nil, ctx.Err()
		}

		return next(ctx, method, request)
	}
}

// registerTools registers all available MCP tools
func (s *MCPServer) registerTools(ctx context.Context, server *mcp.Server) {
	// get_youtube_metadata tool
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_youtube_metadata",
		Description: mcpGetMetadataDescription,
		Annotations: mcpToolAnnotations(true),
	}, s.handleGetMetadata)

	description := mcpGetTranscriptDescription
	if s.hexJobs != nil {
		description = mcpHexTranscriptDescription
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_youtube_transcript",
		Description: description,
		Annotations: mcpToolAnnotations(true),
	}, func(callCtx context.Context, _ *mcp.CallToolRequest, input mcpGetTranscriptInput) (*mcp.CallToolResult, mcpCaptionOutput, error) {
		return s.handleGetTranscript(callCtx, ctx, input)
	})

	if !s.allowPaidTranscription {
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "transcribe_video_paid",
		Description: mcpPaidTranscriptionDescription,
		Annotations: mcpToolAnnotations(false),
	}, s.handlePaidTranscription)
}

func mcpToolAnnotations(readOnly bool) *mcp.ToolAnnotations {
	destructive := false
	openWorld := true
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    readOnly,
		DestructiveHint: &destructive,
		OpenWorldHint:   &openWorld,
	}
}

func mcpTextResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

// The typed tool handler leaves StructuredContent empty on error results.
// Populate it explicitly so retry guidance stays available to MCP clients.
func mcpStructuredError(result *mcp.CallToolResult, output any) *mcp.CallToolResult {
	result.StructuredContent = output
	return result
}

// Return a tool error with structured guidance for clients that can retry.
// The delay is shared across videos and includes any remaining partial second.
func youtubeRetry(err error) (*mcp.CallToolResult, int) {
	limited, ok := errors.AsType[*tldw.YouTubeRateLimitError](err)
	if !ok {
		return nil, 0
	}
	seconds := max(1, int(math.Ceil(limited.RetryAfter.Seconds())))
	result := mcpTextResult(fmt.Sprintf("YouTube is rate limiting requests. Wait %ds before retrying any uncached YouTube lookup.", seconds))
	result.IsError = true
	return result, seconds
}

// Only known, static errors may cross the MCP boundary. The original chain
// can include local paths, command output, signed URLs and provider responses.
func toolFailure(operation string, err error) error {
	for _, safe := range []error{
		context.Canceled, context.DeadlineExceeded, tldw.ErrRateLimited,
		tldw.ErrTranscriptTimestampsUnavailable, tldw.ErrDownloadFailed,
		tldw.ErrXMultipleMedia, tldw.ErrXNoVideo,
	} {
		if errors.Is(err, safe) {
			return fmt.Errorf("%s: %w", operation, safe)
		}
	}
	return fmt.Errorf("%s failed; check the tldw server diagnostics", operation)
}

// handleGetMetadata implements the get_youtube_metadata tool
func (s *MCPServer) handleGetMetadata(ctx context.Context, _ *mcp.CallToolRequest, input mcpGetMetadataInput) (*mcp.CallToolResult, mcpMetadataResult, error) {
	var zero mcpMetadataResult
	parsed, err := tldw.ParseVideoRef(input.URL)
	if err != nil {
		return nil, zero, fmt.Errorf("invalid video URL: %w", err)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("tldw.video.id", parsed.CacheKey()))

	// Get video metadata
	metadata, err := s.engine.MetadataFor(ctx, parsed)
	if err != nil {
		if result, seconds := youtubeRetry(err); result != nil {
			output := mcpMetadataResult{Status: "unavailable", Reason: "rate_limited", RetryAfterSeconds: seconds}
			return mcpStructuredError(result, output), output, nil
		}
		return nil, zero, toolFailure("getting video metadata", err)
	}

	details, output := formatMetadata(metadata)
	return mcpTextResult(details), mcpMetadataResult{mcpMetadataOutput: output}, nil
}

func formatMetadata(metadata *tldw.VideoMetadata) (string, mcpMetadataOutput) {
	output := mcpMetadataOutput{
		Title:            &metadata.Title,
		Channel:          &metadata.Channel,
		Creators:         metadata.Creators,
		DurationSeconds:  &metadata.Duration,
		Description:      &metadata.Description,
		Language:         metadata.Language,
		HasCaptions:      &metadata.HasCaptions,
		CaptionLanguages: metadata.CaptionLanguages,
		Tags:             metadata.Tags,
		Categories:       metadata.Categories,
		Chapters:         make([]mcpChapterOutput, 0, len(metadata.Chapters)),
	}
	for _, ch := range metadata.Chapters {
		output.Chapters = append(output.Chapters, mcpChapterOutput(ch))
	}

	// Format metadata as text
	var buf strings.Builder
	fmt.Fprintf(&buf, "Title: %s\n", metadata.Title)
	fmt.Fprintf(&buf, "Channel: %s\n", metadata.Channel)
	if len(metadata.Creators) > 0 {
		fmt.Fprintf(&buf, "Creators: %s\n", strings.Join(metadata.Creators, ", "))
	}
	fmt.Fprintf(&buf, "Duration: %.0f seconds\n", metadata.Duration)
	fmt.Fprintf(&buf, "Description: %s\n", metadata.Description)

	// Caption availability information
	fmt.Fprintf(&buf, "Has Captions: %t\n", metadata.HasCaptions)

	if len(metadata.Tags) > 0 {
		fmt.Fprintf(&buf, "Tags: %s\n", strings.Join(metadata.Tags, ", "))
	}

	if len(metadata.Categories) > 0 {
		fmt.Fprintf(&buf, "Categories: %s\n", strings.Join(metadata.Categories, ", "))
	}

	for _, ch := range metadata.Chapters {
		fmt.Fprintf(&buf, "Chapter (%g–%g): %s\n", ch.StartTime, ch.EndTime, ch.Title)
	}

	return buf.String(), output
}

func (s *MCPServer) handleGetTranscript(ctx, lifetime context.Context, input mcpGetTranscriptInput) (result *mcp.CallToolResult, response mcpCaptionOutput, err error) {
	var zero mcpCaptionOutput
	parsed, err := tldw.ParseVideoRef(input.URL)
	if err != nil {
		return nil, zero, fmt.Errorf("invalid video URL: %w", err)
	}
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(attribute.String("tldw.video.id", parsed.CacheKey()))
	defer func() { recordTranscriptStatus(span, response) }()

	if err := tldw.ValidateTranscriptRange(input.StartTime, input.EndTime); err != nil {
		return input.output(parsed).unavailable("invalid_time_range", err.Error())
	}

	request := tldw.CaptionsOnly
	if input.IncludeTimestamps || input.hasRange() {
		request = tldw.TimestampedCaptions
	} else if s.hexJobs != nil {
		if job := s.hexJobs.lookup(parsed.CacheKey()); job != nil {
			return s.hexJobResult(ctx, parsed, input, job)
		}
		request = tldw.CaptionsOrCachedHex
	}
	structured, err := s.engine.Transcript(ctx, parsed, request)
	if err == nil {
		return s.transcriptResult(ctx, parsed, input, structured)
	}
	if result, seconds := youtubeRetry(err); result != nil {
		output := input.output(parsed)
		output.Status, output.Reason, output.RetryAfterSeconds = "unavailable", "rate_limited", seconds
		return mcpStructuredError(result, output), output, nil
	}
	if request == tldw.CaptionsOrCachedHex && tldw.CanOfferPaidTranscription(err) {
		return s.startHexTranscription(ctx, lifetime, parsed, input)
	}
	if errors.Is(err, tldw.ErrCaptionsUnavailable) || errors.Is(err, tldw.ErrTranscriptTimestampsUnavailable) {
		return s.unavailableCaptions(parsed, input, err)
	}
	return nil, zero, toolFailure("getting transcript", err)
}

func (output mcpCaptionOutput) unavailable(reason, message string) (*mcp.CallToolResult, mcpCaptionOutput, error) {
	output.Status, output.Reason = "unavailable", reason
	result := mcpTextResult(message)
	result.IsError = true
	return mcpStructuredError(result, output), output, nil
}

func (s *MCPServer) unavailableCaptions(ref tldw.ContentRef, input mcpGetTranscriptInput, err error) (*mcp.CallToolResult, mcpCaptionOutput, error) {
	output := input.output(ref)
	if input.hasRange() {
		return output.unavailable("timestamps_unavailable", "Time ranges require timed captions. For a full plain-text transcript, omit start_time, end_time and include_timestamps.")
	}
	if input.IncludeTimestamps {
		return output.unavailable("timestamps_unavailable", "Timestamps are unavailable. Retry with include_timestamps omitted for a plain-text transcript.")
	}
	message := "Captions are unavailable for this video."
	if !s.allowPaidTranscription || !tldw.CanOfferPaidTranscription(err) {
		return output.unavailable("captions_unavailable", message)
	}
	output.Status, output.Reason, output.NextTool = "approval_required", "captions_unavailable", "transcribe_video_paid"
	message += " Offer transcribe_video_paid for a plain-text transcript (paid) and ask for confirmation first."
	result := mcpTextResult(message)
	result.IsError = true
	return mcpStructuredError(result, output), output, nil
}

func (s *MCPServer) startHexTranscription(ctx, lifetime context.Context, ref tldw.ContentRef, input mcpGetTranscriptInput) (*mcp.CallToolResult, mcpCaptionOutput, error) {
	job, waitInline, err := s.beginHexJob(lifetime, ctx, ref)
	if errors.Is(err, errHexQueueFull) {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("tldw.hex.jobs.active", maxActiveHexJobs),
			attribute.Int("tldw.hex.jobs.limit", maxActiveHexJobs))
		output := mcpCaptionOutput{
			URL: ref.URL(), Status: "unavailable", Backend: "hex",
			Reason: "queue_full", RetryAfterSeconds: hexRetryAfterSeconds,
		}
		return mcpTextResult("The Hex queue is full. Retry get_youtube_transcript with the same URL in 15 seconds."), output, nil
	}
	if err != nil {
		return nil, mcpCaptionOutput{}, err
	}
	if waitInline {
		timer := time.NewTimer(hexInlineWait)
		defer timer.Stop()
		select {
		case <-job.done:
		case <-timer.C:
		case <-ctx.Done():
			return nil, mcpCaptionOutput{}, ctx.Err()
		}
	}
	return s.hexJobResult(ctx, ref, input, job)
}

func (s *MCPServer) hexJobResult(ctx context.Context, ref tldw.ContentRef, input mcpGetTranscriptInput, job *hexJob) (*mcp.CallToolResult, mcpCaptionOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, mcpCaptionOutput{}, err
	}
	output := mcpCaptionOutput{URL: ref.URL(), Backend: "hex"}
	span := trace.SpanFromContext(ctx)
	if job.spanContext.IsValid() && span.SpanContext().SpanID() != job.initiator {
		span.AddLink(trace.Link{
			SpanContext: job.spanContext,
			Attributes:  []attribute.KeyValue{attribute.String("tldw.link.reason", "hex_job")},
		})
	}
	select {
	case <-job.done:
		observedAt := time.Now()
		if s.hexJobs.forget(job) {
			span.SetAttributes(attribute.Float64("tldw.hex.pickup_delay_ms", float64(observedAt.Sub(job.completedAt).Microseconds())/1000))
		}
		if job.err != nil {
			output.Status, output.Reason = "unavailable", "hex_failed"
			return mcpTextResult(toolFailure("Hex transcription", job.err).Error()), output, nil
		}
		return s.transcriptResult(ctx, ref, input, job.transcript)
	default:
		output.Status, output.RetryAfterSeconds = "pending", hexRetryAfterSeconds
		return mcpTextResult("Hex transcription is pending. Call get_youtube_transcript again with the same URL in 15 seconds."), output, nil
	}
}

func (s *MCPServer) transcriptResult(ctx context.Context, parsed tldw.ContentRef, input mcpGetTranscriptInput, structured *tldw.Transcript) (*mcp.CallToolResult, mcpCaptionOutput, error) {
	format := tldw.TranscriptRenderFormatPlain
	if input.IncludeTimestamps {
		format = tldw.TranscriptRenderFormatTimestamps
	}
	output := input.output(parsed)
	transcript, err := structured.RenderRange(format, input.StartTime, input.EndTime)
	if errors.Is(err, tldw.ErrNoCaptionsInRange) {
		return output.unavailable("no_captions_in_range", "No captions overlap this time range. Check the chapter times or try a wider range.")
	}
	if errors.Is(err, tldw.ErrTranscriptTimestampsUnavailable) {
		return s.unavailableCaptions(parsed, input, err)
	}
	if err != nil {
		return nil, mcpCaptionOutput{}, err
	}

	output.Transcript, output.Source, output.Status = transcript, string(structured.Source()), "ready"
	if structured.Source() == tldw.TranscriptSourceHex {
		output.Backend = "hex"
	}

	result := mcpTextResult(transcript)
	if input.IncludeMetadata {
		metadata, err := s.engine.MetadataFor(ctx, parsed)
		if ctx.Err() != nil {
			return nil, mcpCaptionOutput{}, ctx.Err()
		}
		details := "Video details unavailable."
		if err == nil && metadata != nil {
			text, fields := formatMetadata(metadata)
			details, output.Metadata = text, &fields
		} else {
			trace.SpanFromContext(ctx).AddEvent("metadata.unavailable")
		}
		result.Content = append(result.Content, &mcp.TextContent{Text: details})
	}
	return result, output, nil
}

// handlePaidTranscription implements the transcribe_video_paid tool (paid OpenAI transcription)
func (s *MCPServer) handlePaidTranscription(ctx context.Context, _ *mcp.CallToolRequest, input mcpPaidTranscriptionInput) (*mcp.CallToolResult, mcpTranscriptOutput, error) {
	var zero mcpTranscriptOutput
	parsed, err := tldw.ParseVideoRef(input.URL)
	if err != nil {
		return nil, zero, fmt.Errorf("invalid video URL: %w", err)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("tldw.video.id", parsed.CacheKey()))
	if input.IncludeTimestamps {
		err := fmt.Errorf("paid transcription returns plain text without timestamps")
		return nil, zero, err
	}

	structured, err := s.engine.Transcript(ctx, parsed, tldw.PaidOnly)
	if err != nil {
		return nil, zero, toolFailure("paid transcription", err)
	}
	transcript, err := structured.Render(tldw.TranscriptRenderFormatPlain)
	if err != nil {
		return nil, zero, err
	}

	output := mcpTranscriptOutput{
		URL:               parsed.URL(),
		Transcript:        transcript,
		Source:            string(tldw.TranscriptSourcePaidTranscription),
		IncludeTimestamps: false,
	}

	return mcpTextResult(transcript), output, nil
}

// Start starts the MCP server using the specified transport
func (s *MCPServer) Start(ctx context.Context, transport, host string, port int) error {
	if s.hexJobs != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer func() {
			cancel()
			s.hexJobs.wait()
		}()
	}
	switch transport {
	case "http":
		if host == "" {
			host = "127.0.0.1"
		}

		addr := net.JoinHostPort(host, strconv.Itoa(port))
		s.log.Info("MCP server starting", "transport", transport, "address", addr)
		if ctx.Err() != nil {
			return ctx.Err()
		}

		server := s.protocolServer(ctx, transport)
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			return server
		}, &mcp.StreamableHTTPOptions{
			// MCP 2026-07-28 requires stateless HTTP. These tools do not
			// need persistent sessions or server-initiated client requests.
			Stateless:                    true,
			PropagateRequestCancellation: true,
			MaxRequestBodyBytes:          maxHTTPBodyBytes,
		})
		// Route only MCP endpoints to the protocol handler. In particular,
		// unsupported OAuth discovery URLs must return 404 so tunnel clients
		// recognize this as a plain MCP server, not malformed OAuth metadata.
		mux := http.NewServeMux()
		limited := limitHTTPConcurrency(handler)
		mux.Handle("/mcp", limited)
		mux.Handle("/{$}", limited) // Preserve the legacy root endpoint.
		httpServer := &http.Server{
			Addr:              addr,
			Handler:           traceHTTP(s.tracer, mux),
			BaseContext:       func(net.Listener) context.Context { return ctx },
			MaxHeaderBytes:    32 << 10,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			IdleTimeout:       time.Minute,
		}
		return serveHTTP(ctx, httpServer)
	case "stdio":
		s.log.Info("MCP server starting", "transport", transport)
		server := s.protocolServer(ctx, transport)
		err := server.Run(ctx, &mcp.StdioTransport{})
		return err
	default:
		return fmt.Errorf("invalid MCP transport %q; expected stdio or http", transport)
	}
}

const (
	maxHTTPBodyBytes = 256 << 10
	maxHTTPRequests  = 8
)

// Both routes share one budget. Reject excess requests before the SDK reads
// their bodies or allocates sessions. Long-running tool responses can stream.
func limitHTTPConcurrency(next http.Handler) http.Handler {
	slots := make(chan struct{}, maxHTTPRequests)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "MCP server busy; retry later", http.StatusServiceUnavailable)
		}
	})
}

func serveHTTP(ctx context.Context, server *http.Server) error {
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			if err := server.Close(); err != nil {
				return err
			}
		}
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return ctx.Err()
	}
}
