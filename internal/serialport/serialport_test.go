package serialport

import (
	"testing"
	"time"
)

func TestMatchesQHY_VIDPIDAndDescription(t *testing.T) {
	p1 := PortInfo{Name: "COM16", VID: "28e9", PID: "018a", FriendlyName: "USB Serial Device (COM16)"}
	if !MatchesQHY(p1, "28E9", "018A") {
		t.Fatalf("expected VID 28E9 PID 018A to match")
	}

	p2 := PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", FriendlyName: "Silicon Labs CP210x"}
	if MatchesQHY(p2, "28E9", "018A") {
		t.Fatalf("expected non-QHY CP210x port not to match")
	}

	p3 := PortInfo{Name: "COM9", FriendlyName: "GD32 Virtual COM Port (COM9)"}
	if !MatchesQHY(p3, "28E9", "018A") {
		t.Fatalf("expected GD32 Virtual COM Port friendly name to match")
	}
}

func TestSimDevice_FragmentationAndOneReplyBehind(t *testing.T) {
	sim := NewSimDevice()
	defer sim.CloseSimulator()
	sim.FragmentSize = 4
	sim.OneReplyBehind = true

	p, err := sim.Open("COM16", OpenOptions{BaudRate: 9600})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer p.Close()

	// Send {"cmd_id":1}: in OneReplyBehind mode no reply arrives until next OUT write
	if _, err := p.Write([]byte(`{"cmd_id":1}`)); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	_ = p.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	var buf [64]byte
	if _, err := p.Read(buf[:]); err != ErrReadTimeout {
		t.Fatalf("expected ErrReadTimeout before kick in OneReplyBehind mode, got %v", err)
	}

	// Send '\n' kick -> pending {"idx":1,...} clocks out in 4-byte fragments
	_, _ = p.Write([]byte("\n"))
	_ = p.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var out []byte
	for len(out) < 20 {
		n, err := p.Read(buf[:])
		if err != nil {
			break
		}
		if n > 4 {
			t.Fatalf("expected FragmentSize<=4, got %d", n)
		}
		out = append(out, buf[:n]...)
	}
	if len(out) == 0 {
		t.Fatalf("expected reply bytes after newline kick")
	}
}
