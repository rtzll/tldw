package mcpserver

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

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
	key        string
	done       chan struct{}
	transcript *tldw.Transcript
	err        error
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
	job = &hexJob{key: key, done: make(chan struct{})}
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

// forget lets later requests use the normal caption and transcript cache path.
func (q *hexJobs) forget(job *hexJob) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[job.key] == job {
		delete(q.jobs, job.key)
	}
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
