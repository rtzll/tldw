package tldw

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestHexSlotWaitAndStageTimeout(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		name := "slot becomes available"
		if canceled {
			name = "caller expires before a slot is available"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				recorder := tracetest.NewSpanRecorder()
				provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
				ctx, root := provider.Tracer("test").Start(t.Context(), "job")
				defer root.End()
				slots := make(chan struct{}, 1)
				slots <- struct{}{}
				const stageTimeout = 5 * time.Second
				const waitTime = 20 * time.Second
				if canceled {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, waitTime)
					defer cancel()
				} else {
					go func() {
						time.Sleep(waitTime)
						<-slots
					}()
				}
				result, err := runHexStage(ctx, slots, stageTimeout, "hex.transcribe", func(ctx context.Context) (string, error) {
					if canceled {
						t.Fatal("canceled job reached inference")
					}
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) != stageTimeout {
						t.Fatal("waiting consumed the inference timeout")
					}
					time.Sleep(2 * time.Second)
					return "speech", nil
				})
				spans := recorder.Ended()
				if len(spans) == 0 || spans[0].Name() != "hex.transcribe.wait" ||
					spans[0].EndTime().Sub(spans[0].StartTime()) != waitTime {
					t.Fatalf("unexpected wait spans: %v", spans)
				}
				attrs := attribute.NewSet(spans[0].Attributes()...)
				for _, key := range []attribute.Key{"tldw.hex.slots.in_use", "tldw.hex.slots.limit"} {
					if got, _ := attrs.Value(key); got.AsInt64() != 1 {
						t.Fatalf("%s = %v, want 1", key, got)
					}
				}
				if canceled {
					if !errors.Is(err, context.DeadlineExceeded) || len(spans) != 1 || spans[0].Status().Code != codes.Error {
						t.Fatalf("expired wait: result=%q err=%v spans=%v", result, err, spans)
					}
				} else if err != nil || result != "speech" || len(spans) != 2 || spans[1].Name() != "hex.transcribe" ||
					spans[1].EndTime().Sub(spans[1].StartTime()) != 2*time.Second {
					t.Fatalf("inference: result=%q err=%v spans=%v", result, err, spans)
				}
			})
		})
	}
}
