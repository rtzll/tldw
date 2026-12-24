package ytdlp

import (
	"fmt"
	"strings"
	"testing"
)

func BenchmarkParseSRT(b *testing.B) {
	var srt strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&srt, "%d\n00:%02d:%02d,000 --> 00:%02d:%02d,900\nThis is a three second caption.\n\n",
			i+1, i/20, i%20*3, i/20, i%20*3+2)
	}
	text := srt.String()
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		if len(parseSRT(text)) != 1200 {
			b.Fatal("lost captions")
		}
	}
}
