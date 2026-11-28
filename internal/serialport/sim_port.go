package serialport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"qfocuser-alpaca/internal/protocol"
)

// SimDevice models a realistic QHY Q-Focuser (High-Precision GD32 MCU) with configurable
// hardware quirks for both bench simulation (--sim) and deterministic fault-injection tests.
type SimDevice struct {
	mu sync.Mutex

	PortName        string
	VID             string
	PID             string
	DeviceID        string
	FirmwareVersion int
	BoardVersion    int

	Position             int
	Target               int
	Moving               bool
	StepRatePerTick      int
	Reverse              bool
	Speed                int
	HoldForce            bool
	IHold                int
	IRun                 int
	PdnMode              int
	Tcool                int
	StallGuard           int
	ExternalProbePresent bool
	ExternalTempMilliC   int
	ChipTempMilliC       int
	VoltageDeciV         int

	// Fault injection hooks for unit/integration tests:
	// PreloadOnOpen injects bytes into RX immediately when port opens (cleared by PurgeRx).
	PreloadOnOpen string
	// InjectOnFirstCmd injects late stale bytes RIGHT BEFORE replying to the first command
	// (survives PurgeRx on open, reproducing firmware emitting {"idx":5,"pos":5000} right as {"cmd_id":1} arrives!).
	InjectOnFirstCmd string
	// FragmentSize > 0 splits Read() calls to at most FragmentSize bytes per call.
	FragmentSize int
	// DropNextCommands drops the next N commands without replying (timeout simulation).
	DropNextCommands int
	// AbortRepliesIdx5 makes cmd_id:3 reply with {"idx":5,"pos":...} instead of {"idx":3}.
	AbortRepliesIdx5 bool
	// OneReplyBehind simulates real GD32 USB CDC xHCI OUT-boundary lag: a command's reply
	// stays in pendingReply until the NEXT write (such as a '\n' kick or next command) arrives.
	OneReplyBehind bool
	// MuteTelemetry drops cmd_id:4 replies (reproducing firmware's 10s post-move telemetry silence).
	MuteTelemetry bool
	// Severed simulates an unplugged USB cable (Read/Write fail with I/O error; ListPorts hides port if HideWhenSevered).
	Severed         bool
	HideWhenSevered bool
	// ReplyDelayMs simulates real 9600-baud + GD32 main-loop reply latency (~190-210ms on FW 20230710).
	ReplyDelayMs int
	// PoisonRxOnNewline simulates FW 20230710's rx_buf corruption when '\n' arrives within 500ms before a JSON command,
	// plus dual debug replies on cmd_id 7 & 13!
	PoisonRxOnNewline bool
	lastNewlineAt     time.Time
	// PipelineDepth > 0 simulates the exact N-deep reply FIFO observed on live rig COM16 (FW 20230710):
	// each valid incoming command executes immediately, pushes its reply to the back of replyFIFO,
	// and pops ONLY 1 oldest reply from the front of replyFIFO (~25ms later)!
	PipelineDepth int
	replyFIFO     []string

	pendingReply string
	rxBuf        []byte
	txFramer     protocol.Framer
	firstCmdSeen bool
	openCount    int
	stopTicker   chan struct{}
}

func NewSimDevice() *SimDevice {
	d := &SimDevice{
		PortName:             "COM16",
		VID:                  "28E9",
		PID:                  "018A",
		DeviceID:             "SC8HP-SIM",
		FirmwareVersion:      20240828,
		BoardVersion:         208,
		Position:             5000,
		Target:               5000,
		StepRatePerTick:      250,
		Speed:                1,
		HoldForce:            true,
		IHold:                4,
		IRun:                 8,
		PdnMode:              1,
		ExternalProbePresent: true,
		ExternalTempMilliC:   18600,
		ChipTempMilliC:       24800,
		VoltageDeciV:         122, // 12.2V
		stopTicker:           make(chan struct{}),
	}
	go d.motionLoop()
	return d
}

func (d *SimDevice) CloseSimulator() {
	select {
	case <-d.stopTicker:
	default:
		close(d.stopTicker)
	}
}

func (d *SimDevice) motionLoop() {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-d.stopTicker:
			return
		case <-ticker.C:
			d.mu.Lock()
			if d.Moving {
				step := d.StepRatePerTick
				if step <= 0 {
					step = 200
				}
				diff := d.Target - d.Position
				if diff == 0 {
					d.Moving = false
				} else if diff > 0 {
					if diff <= step {
						d.Position = d.Target
						d.Moving = false
					} else {
						d.Position += step
					}
				} else {
					if -diff <= step {
						d.Position = d.Target
						d.Moving = false
					} else {
						d.Position -= step
					}
				}
			}
			d.mu.Unlock()
		}
	}
}

func (d *SimDevice) SetSevered(severed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Severed = severed
}

func (d *SimDevice) SetMuteTelemetry(muted bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.MuteTelemetry = muted
}

func (d *SimDevice) SetExternalProbe(present bool, milliC int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ExternalProbePresent = present
	if present {
		d.ExternalTempMilliC = milliC
	} else {
		d.ExternalTempMilliC = -111311
	}
}

func (d *SimDevice) SetVoltageDeciV(deciV int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.VoltageDeciV = deciV
}

func (d *SimDevice) SeedPipelineFIFO(frames ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.replyFIFO = append([]string(nil), frames...)
}

func (d *SimDevice) StateSnapshot() (pos int, moving bool, reverse bool, speed int, holdForce bool, ihold int, irun int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Position, d.Moving, d.Reverse, d.Speed, d.HoldForce, d.IHold, d.IRun
}

func (d *SimDevice) ListPorts(targetVID, targetPID string) ([]PortInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Severed && d.HideWhenSevered {
		return nil, nil
	}
	info := PortInfo{
		Name:         d.PortName,
		FriendlyName: fmt.Sprintf("GD32 Virtual COM Port (%s)", d.PortName),
		VID:          d.VID,
		PID:          d.PID,
		HardwareID:   fmt.Sprintf(`USB\VID_%s&PID_%s\QFOCUSER_HP`, d.VID, d.PID),
		IsSimulated:  true,
	}
	info.IsQHYCandidate = MatchesQHY(info, targetVID, targetPID)
	return []PortInfo{info}, nil
}

func (d *SimDevice) Open(name string, opts OpenOptions) (Port, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Severed {
		return nil, errors.New("usb device disconnected or port unavailable")
	}
	if !strings.EqualFold(strings.TrimSpace(name), d.PortName) && !strings.EqualFold(strings.TrimSpace(name), "SIM") {
		return nil, fmt.Errorf("port %s not found", name)
	}
	d.openCount++
	d.txFramer.Reset()
	d.rxBuf = nil
	if d.PreloadOnOpen != "" {
		d.rxBuf = append(d.rxBuf, []byte(d.PreloadOnOpen)...)
	}
	p := &simPort{
		dev:    d,
		name:   d.PortName,
		notify: make(chan struct{}, 1),
	}
	return p, nil
}

type simPort struct {
	dev      *SimDevice
	name     string
	mu       sync.Mutex
	closed   bool
	deadline time.Time
	notify   chan struct{}
}

func (p *simPort) Name() string { return p.name }

func (p *simPort) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deadline = t
	return nil
}

func (p *simPort) PurgeRx() error {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return ErrPortClosed
	}
	p.dev.mu.Lock()
	p.dev.rxBuf = nil
	p.dev.mu.Unlock()
	return nil
}

func (p *simPort) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	select {
	case p.notify <- struct{}{}:
	default:
	}
	return nil
}

func (p *simPort) Write(b []byte) (int, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return 0, ErrPortClosed
	}

	p.dev.mu.Lock()
	defer p.dev.mu.Unlock()
	if p.dev.Severed {
		return 0, io.ErrUnexpectedEOF
	}

	// In OneReplyBehind mode, ANY USB OUT packet (including a '\n' kick or next command)
	// clocks out whatever reply was waiting in pendingReply first!
	if p.dev.OneReplyBehind && p.dev.pendingReply != "" {
		p.dev.rxBuf = append(p.dev.rxBuf, []byte(p.dev.pendingReply)...)
		p.dev.pendingReply = ""
	}

	if p.dev.PoisonRxOnNewline {
		for _, ch := range b {
			if ch == '\n' {
				p.dev.lastNewlineAt = time.Now()
			}
		}
	}

	frames := p.dev.txFramer.Feed(b)
	for _, raw := range frames {
		if p.dev.PoisonRxOnNewline && !p.dev.lastNewlineAt.IsZero() && time.Since(p.dev.lastNewlineAt) < 500*time.Millisecond {
			// Real FW 20230710 behavior: '\n' still in rx_buf causes next command within 500ms to be rejected!
			p.dev.lastNewlineAt = time.Time{}
			continue
		}
		reply := p.dev.handleFrameLocked(raw)
		if reply != "" {
			if p.dev.PipelineDepth > 0 {
				p.dev.replyFIFO = append(p.dev.replyFIFO, reply)
				if len(p.dev.replyFIFO) > p.dev.PipelineDepth {
					popped := p.dev.replyFIFO[0]
					p.dev.replyFIFO = p.dev.replyFIFO[1:]
					p.dev.rxBuf = append(p.dev.rxBuf, []byte(popped)...)
				}
			} else if p.dev.OneReplyBehind {
				p.dev.pendingReply = reply
			} else if p.dev.ReplyDelayMs > 0 {
				delay := time.Duration(p.dev.ReplyDelayMs) * time.Millisecond
				dev := p.dev
				notify := p.notify
				go func(rep string) {
					time.Sleep(delay)
					dev.mu.Lock()
					dev.rxBuf = append(dev.rxBuf, []byte(rep)...)
					dev.mu.Unlock()
					select {
					case notify <- struct{}{}:
					default:
					}
				}(reply)
			} else {
				p.dev.rxBuf = append(p.dev.rxBuf, []byte(reply)...)
			}
		}
	}

	if len(p.dev.rxBuf) > 0 {
		select {
		case p.notify <- struct{}{}:
		default:
		}
	}
	return len(b), nil
}

func (d *SimDevice) handleFrameLocked(raw string) string {
	var req map[string]any
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return ""
	}
	cmdFloat, ok := req["cmd_id"].(float64)
	if !ok {
		return ""
	}
	cmdID := int(cmdFloat)

	if !d.firstCmdSeen {
		d.firstCmdSeen = true
		if d.InjectOnFirstCmd != "" {
			d.rxBuf = append(d.rxBuf, []byte(d.InjectOnFirstCmd)...)
		}
	}

	if d.DropNextCommands > 0 {
		d.DropNextCommands--
		return ""
	}

	switch cmdID {
	case protocol.CmdGetVersion:
		return fmt.Sprintf(`{"idx":1,"id":%q,"version":%d,"bv":%d}`, d.DeviceID, d.FirmwareVersion, d.BoardVersion)
	case protocol.CmdRelativeMove:
		dir, _ := req["dir"].(float64)
		step, _ := req["step"].(float64)
		delta := int(step)
		if dir < 0 {
			delta = -delta
		}
		d.Target = d.Position + delta
		d.Moving = d.Target != d.Position
		return `{"idx":2,"debug":8}`
	case protocol.CmdAbort:
		d.Moving = false
		d.Target = d.Position
		if d.AbortRepliesIdx5 {
			return fmt.Sprintf(`{"idx":5,"pos":%d}`, d.Position)
		}
		return `{"idx":3,"debug":8}`
	case protocol.CmdGetTelemetry:
		if d.MuteTelemetry {
			return ""
		}
		ot := d.ExternalTempMilliC
		if !d.ExternalProbePresent {
			ot = -111311
		}
		return fmt.Sprintf(`{"idx":4,"o_t":%d,"c_t":%d,"c_r":%d,"sg":0}`, ot, d.ChipTempMilliC, d.VoltageDeciV)
	case protocol.CmdGetPosition:
		return fmt.Sprintf(`{"idx":5,"pos":%d}`, d.Position)
	case protocol.CmdAbsoluteMove:
		if tar, ok := req["tar"].(float64); ok {
			d.Target = int(tar)
			d.Moving = d.Target != d.Position
		}
		return `{"idx":6,"debug":8}`
	case protocol.CmdSetReverse:
		if rev, ok := req["rev"].(float64); ok {
			d.Reverse = int(rev) != 0
		}
		if d.PoisonRxOnNewline {
			r := 0
			if d.Reverse {
				r = 1
			}
			return fmt.Sprintf(`{"idx":7,"debug":8}{"idx":7,"debug":%d}`, r)
		}
		return `{"idx":7,"debug":8}`
	case protocol.CmdSyncPosition:
		if initVal, ok := req["init_val"].(float64); ok {
			d.Position = int(initVal)
			d.Target = d.Position
			d.Moving = false
		}
		return `{"idx":11,"debug":8}`
	case protocol.CmdSetHoldForce:
		if force, ok := req["force"].(float64); ok {
			d.HoldForce = int(force) != 0
		}
		return `{"idx":12,"debug":8}`
	case protocol.CmdSetSpeed:
		if sp, ok := req["speed"].(float64); ok {
			d.Speed = int(sp)
		}
		if d.PoisonRxOnNewline {
			return fmt.Sprintf(`{"idx":13,"debug":8}{"idx":13,"debug":%d}`, d.Speed)
		}
		return `{"idx":13,"debug":8}`
	case protocol.CmdSetHoldCurrent:
		if ih, ok := req["ihold"].(float64); ok {
			d.IHold = int(ih)
		}
		if ir, ok := req["irun"].(float64); ok {
			d.IRun = int(ir)
		}
		return `{"idx":16,"debug":8}`
	case protocol.CmdSetTcool:
		if tc, ok := req["tcool"].(float64); ok {
			d.Tcool = int(tc)
		}
		return `{"idx":17,"debug":8}`
	case protocol.CmdSetStallGuard:
		if sg, ok := req["sgthrs"].(float64); ok {
			d.StallGuard = int(sg)
		}
		return `{"idx":18,"debug":8}`
	case protocol.CmdSetPdnMode:
		if pdn, ok := req["pdn_d"].(float64); ok {
			d.PdnMode = int(pdn)
		}
		return `{"idx":19,"debug":8}`
	default:
		return ""
	}
}

func (p *simPort) Read(b []byte) (int, error) {
	for {
		p.mu.Lock()
		closed := p.closed
		dl := p.deadline
		p.mu.Unlock()
		if closed {
			return 0, ErrPortClosed
		}

		p.dev.mu.Lock()
		if p.dev.Severed {
			p.dev.mu.Unlock()
			return 0, io.EOF
		}
		if len(p.dev.rxBuf) > 0 {
			maxN := len(b)
			if p.dev.FragmentSize > 0 && p.dev.FragmentSize < maxN {
				maxN = p.dev.FragmentSize
			}
			if maxN > len(p.dev.rxBuf) {
				maxN = len(p.dev.rxBuf)
			}
			copy(b, p.dev.rxBuf[:maxN])
			p.dev.rxBuf = p.dev.rxBuf[maxN:]
			p.dev.mu.Unlock()
			return maxN, nil
		}
		p.dev.mu.Unlock()

		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return 0, ErrReadTimeout
			}
			wait := rem
			if wait > 15*time.Millisecond {
				wait = 15 * time.Millisecond
			}
			select {
			case <-p.notify:
			case <-time.After(wait):
			}
		} else {
			select {
			case <-p.notify:
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
}
