//go:build smoke

package ytdlp

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/rtzll/tldw/internal/tldw"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestAudioTraceWithInstalledYtDlp(t *testing.T) {
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is required", name)
		}
	}
	// One second of 8 kHz, 16-bit mono PCM. Serve it over HTTP so the real
	// downloader and postprocessor both report progress.
	wav := make([]byte, 44+16000)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 8000)
	binary.LittleEndian.PutUint32(wav[28:], 16000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], uint32(len(wav)-44))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "audio.wav", time.Time{}, bytes.NewReader(wav))
	}))
	defer server.Close()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(t.Context(), "request")
	defer span.End()
	ref, err := tldw.ParseVideoRef("dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	client := New(dir, dir, false, true)
	out, err := client.run(ctx, "audio", ref, []string{
		"--ignore-config", "--proxy", "", "--extract-audio", "--audio-format", "mp3",
		"-o", filepath.Join(dir, "audio.%(ext)s"), server.URL + "/audio.wav",
	}, nil)
	if err != nil {
		t.Fatalf("yt-dlp: %v\n%s", err, out)
	}
	want := map[string]bool{"yt-dlp.audio.lookup": false, "yt-dlp.audio.download": false, "ffmpeg.convert": false}
	for _, span := range recorder.Ended() {
		if _, ok := want[span.Name()]; ok {
			want[span.Name()] = true
		}
		switch span.Name() {
		case "yt-dlp.audio.download":
			if got := audioAttr(span, "tldw.audio.download.bytes").AsInt64(); got != int64(len(wav)) {
				t.Fatalf("download bytes = %d, want %d", got, len(wav))
			}
		case "yt-dlp.audio":
			if audioAttr(span, "tldw.audio.timing_complete") != attribute.BoolValue(true) {
				t.Fatalf("timing incomplete:\n%s", out)
			}
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("missing span %s:\n%s", name, out)
		}
	}
}
