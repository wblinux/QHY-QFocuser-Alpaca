package protocol

import (
	"reflect"
	"strings"
	"testing"
)

func TestFramer_StickyAndChunkedFrames(t *testing.T) {
	var f Framer
	// Exact user screenshot scenario + sticky handshake reply without newline
	raw := `{"idx":5,"pos":5000}{"idx":1,"id":"SC8HP","version":20231207,"bv":208}`
	frames := f.Feed([]byte(raw))
	want := []string{
		`{"idx":5,"pos":5000}`,
		`{"idx":1,"id":"SC8HP","version":20231207,"bv":208}`,
	}
	if !reflect.DeepEqual(frames, want) {
		t.Fatalf("got %v, want %v", frames, want)
	}
}

func TestFramer_ByteByByteAndLeadingNoise(t *testing.T) {
	var f Framer
	stream := "\xff\x00}garbage\r\n{\"idx\":5,\"pos\":5000}\n\n{\"idx\":4,\"o_t\":-111311,\"c_t\":25400,\"c_r\":121}"
	var got []string
	for i := 0; i < len(stream); i++ {
		out := f.Feed([]byte{stream[i]})
		got = append(got, out...)
	}
	want := []string{
		`{"idx":5,"pos":5000}`,
		`{"idx":4,"o_t":-111311,"c_t":25400,"c_r":121}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if f.DroppedBytes() == 0 {
		t.Fatalf("expected non-zero dropped noise bytes")
	}
}

func TestFramer_QuotedBracesAndEscapes(t *testing.T) {
	var f Framer
	raw := `{"idx":1,"id":"@\u0019SC8HP{v2}\"ok\"","version":20231207}`
	got := f.Feed([]byte(raw))
	if len(got) != 1 || got[0] != raw {
		t.Fatalf("unexpected frame parse: %v", got)
	}
}

func TestFramer_OverlongCorruptRecovery(t *testing.T) {
	var f Framer
	corrupt := "{" + strings.Repeat("x", MaxFrameBytes+32) + `{"idx":5,"pos":1234}`
	got := f.Feed([]byte(corrupt))
	want := []string{`{"idx":5,"pos":1234}`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if f.OverflowResets() != 1 {
		t.Fatalf("expected 1 overflow reset, got %d", f.OverflowResets())
	}
}
