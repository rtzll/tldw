package mcpserver

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/rtzll/tldw/internal/telemetry"
	"github.com/rtzll/tldw/internal/tldw"
)

const (
	maxActiveHexJobs     = 8
	maxCompletedHexJobs  = 16
	hexInlineWait        = 3 * time.Second
	hexRetryAfterSeconds = 15
)

var errHexQueueFull = errors.New("transcription queue for Hex is full")

// hexJobs tracks work across tool requests. The engine limits each audio stage.
type hexJobs struct {
	mu        sync.Mutex
	active    int
	closed    bool
	jobs      map[string]*hexJob
	completed []*hexJob
	workers   sync.WaitGroup
}

type hexJob struct {
	key         string
	done        chan struct{}
	initiator   trace.SpanID
	spanContext trace.SpanContext
	// Closing done publishes the result and its completion time.
	completedAt time.Time
	transcript  *tldw.Transcript
	err         error
}

func (q *hexJobs) lookup(key string) *hexJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.jobs[key]
}

func (q *hexJobs) start(ctx context.Context, engine MCPApplication, ref tldw.ContentRef) (job *hexJob, waitInline bool, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := ref.CacheKey()
	if job := q.jobs[key]; job != nil {
		return job, false, nil
	}
	if q.closed || ctx.Err() != nil {
		return nil, false, context.Canceled
	}
	if q.active >= maxActiveHexJobs {
		return nil, false, errHexQueueFull
	}
	initiator := trace.SpanContextFromContext(ctx).SpanID()
	ctx, span := telemetry.Start(ctx, "mcp.hex.job", trace.WithAttributes(
		attribute.String("tldw.video.id", key),
		attribute.Int("tldw.hex.jobs.active", q.active+1),
		attribute.Int("tldw.hex.jobs.limit", maxActiveHexJobs),
	))
	job = &hexJob{key: key, done: make(chan struct{}), initiator: initiator, spanContext: span.SpanContext()}
	if q.jobs == nil {
		q.jobs = make(map[string]*hexJob)
	}
	q.jobs[key] = job
	waitInline = q.active == 0
	q.active++
	q.workers.Add(1)
	go func() {
		defer q.workers.Done()
		job.transcript, job.err = engine.Transcript(ctx, ref, tldw.HexOnly)
		job.completedAt = time.Now()
		tldw.EndOperation(span, job.err)

		q.mu.Lock()
		defer q.mu.Unlock()
		q.active--
		q.completed = append(q.completed, job)
		if len(q.completed) > maxCompletedHexJobs {
			oldest := q.completed[0]
			q.completed[0] = nil
			q.completed = q.completed[1:]
			if q.jobs[oldest.key] == oldest {
				delete(q.jobs, oldest.key)
			}
		}
		close(job.done)
	}()
	return job, waitInline, nil
}

// forget lets later requests use the normal cache path. Only the first reader
// of the completed job reports the pickup delay.
func (q *hexJobs) forget(job *hexJob) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[job.key] == job {
		delete(q.jobs, job.key)
		return true
	}
	return false
}

func (q *hexJobs) wait() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.workers.Wait()
}

func (s *MCPServer) beginHexJob(lifetime, request context.Context, ref tldw.ContentRef) (*hexJob, bool, error) {
	if err := request.Err(); err != nil {
		return nil, false, err
	}
	// Keep the initiating trace while using the server's lifetime.
	ctx := trace.ContextWithSpan(lifetime, trace.SpanFromContext(request))
	return s.hexJobs.start(ctx, s.engine, ref)
}
