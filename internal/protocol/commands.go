package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Command IDs used by QHY Q-Focuser (Standard & High-Precision GD32 CDC-ACM JSON protocol).
const (
	CmdRebootNotice   = -1
	CmdGetVersion     = 1  // {"cmd_id":1} -> {"idx":1,"id":"...","version":20231207,"bv":208}
	CmdRelativeMove   = 2  // {"cmd_id":2,"dir":1|-1,"step":N} -> {"idx":2,...}
	CmdAbort          = 3  // {"cmd_id":3} -> {"idx":3,...} or {"idx":5,"pos":N}
	CmdGetTelemetry   = 4  // {"cmd_id":4} -> {"idx":4,"o_t":mC,"c_t":mC,"c_r":dV,"sg":N}
	CmdGetPosition    = 5  // {"cmd_id":5} -> {"idx":5,"pos":N}
	CmdAbsoluteMove   = 6  // {"cmd_id":6,"tar":N} -> {"idx":6,...}
	CmdSetReverse     = 7  // {"cmd_id":7,"rev":0|1} -> {"idx":7,...}
	CmdSyncPosition   = 11 // {"cmd_id":11,"init_val":N} -> {"idx":11,...}
	CmdSetHoldForce   = 12 // {"cmd_id":12,"force":0|1} -> {"idx":12,...}
	CmdSetSpeed       = 13 // {"cmd_id":13,"speed":1..8} -> {"idx":13,...}
	CmdSoftReset      = 15 // {"cmd_id":15,"reset":1} -> {"idx":15|-1}
	CmdSetHoldCurrent = 16 // {"cmd_id":16,"ihold":0..16,"irun":0..30} -> {"idx":16,...}
	CmdSetTcool       = 17 // {"cmd_id":17,"tcool":N} -> {"idx":17,...}
	CmdSetStallGuard  = 18 // {"cmd_id":18,"sgthrs":N} -> {"idx":18,...}
	CmdSetPdnMode     = 19 // {"cmd_id":19,"pdn_d":0|1} -> {"idx":19,...} (optional reply on some fw)
)

const (
	// NoProbeFloorMilliC detects Q-Focuser's unplugged external probe sentinel
	// (hardware reports -111311, -105846, or -273150 milli-C).
	NoProbeFloorMilliC = -55000
	// Min12VSupplyVolts is INDI/QHY's threshold (> 11.5V on decivolt firmware, or c_r > 80 on raw ADC firmware).
	Min12VSupplyVolts = 11.5
)

// ParsedFrame represents any decoded {"idx": ...} message from Q-Focuser firmware.
type ParsedFrame struct {
	Raw string
	Idx int

	// Handshake (idx == 1)
	HasVersion      bool
	DeviceID        string
	FirmwareVersion string
	BoardVersion    string

	// Telemetry (idx == 4)
	HasTelemetry         bool
	RawOutTempMilliC     int
	RawChipTempMilliC    int
	RawVoltageDeciV      int
	ExternalProbePresent bool
	ExternalTempC        float64
	ChipTempC            float64
	VoltageV             float64
	VoltageIsRawADC      bool
	Has12VPower          bool
	HasStallGuard        bool
	StallGuard           int

	// Position (idx == 5, or carried alongside other frames)
	HasPosition bool
	Position    int

	// Motion state (idx == 6 on FW 20230710: {"idx":6,"step":1,"tar":2000} moving, {"idx":6,"step":0,"tar":0} arrived)
	HasMoveState  bool
	MoveActive    bool
	MoveRemaining int

	// Unsolicited MCU reboot (idx == -1)
	IsReboot bool
}

func BuildGetVersion() string {
	return `{"cmd_id":1}`
}

func BuildRelativeMove(dir int, step int) string {
	d := 1
	if dir < 0 {
		d = -1
	}
	if step < 0 {
		step = -step
	}
	return fmt.Sprintf(`{"cmd_id":2,"dir":%d,"step":%d}`, d, step)
}

func BuildAbort() string {
	return `{"cmd_id":3}`
}

func BuildGetTelemetry() string {
	return `{"cmd_id":4}`
}

func BuildGetPosition() string {
	return `{"cmd_id":5}`
}

func BuildAbsoluteMove(target int) string {
	return fmt.Sprintf(`{"cmd_id":6,"tar":%d}`, target)
}

func BuildSetReverse(reverse bool) string {
	v := 0
	if reverse {
		v = 1
	}
	return fmt.Sprintf(`{"cmd_id":7,"rev":%d}`, v)
}

func BuildSyncPosition(pos int) string {
	return fmt.Sprintf(`{"cmd_id":11,"init_val":%d}`, pos)
}

func BuildSetHoldForce(enable bool) string {
	v := 0
	if enable {
		v = 1
	}
	return fmt.Sprintf(`{"cmd_id":12,"force":%d}`, v)
}

func BuildSetSpeed(speed int) string {
	return fmt.Sprintf(`{"cmd_id":13,"speed":%d}`, speed)
}

func BuildSoftReset() string {
	return `{"cmd_id":15,"reset":1}`
}

func BuildSetHoldCurrent(ihold, irun int) string {
	return fmt.Sprintf(`{"cmd_id":16,"ihold":%d,"irun":%d}`, ihold, irun)
}

func BuildSetTcool(tcool int) string {
	return fmt.Sprintf(`{"cmd_id":17,"tcool":%d}`, tcool)
}

func BuildSetStallGuard(sgthrs int) string {
	return fmt.Sprintf(`{"cmd_id":18,"sgthrs":%d}`, sgthrs)
}

func BuildSetPdnMode(pdn int) string {
	return fmt.Sprintf(`{"cmd_id":19,"pdn_d":%d}`, pdn)
}

// ParseFrame decodes a raw JSON object emitted by Q-Focuser firmware.
// Pre-sanitizes raw control bytes (< 0x20, such as literal 0x0D '\r' inside "id" on FW 20230710).
func ParseFrame(raw string) (ParsedFrame, error) {
	cleaned := sanitizeRawControlBytesInStrings(raw)
	dec := json.NewDecoder(strings.NewReader(cleaned))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return ParsedFrame{}, fmt.Errorf("invalid focuser json: %w", err)
	}
	idxVal, ok := m["idx"]
	if !ok {
		return ParsedFrame{}, errors.New("missing idx field")
	}
	idx, err := asInt(idxVal)
	if err != nil {
		return ParsedFrame{}, fmt.Errorf("invalid idx field: %w", err)
	}

	out := ParsedFrame{
		Raw:      cleaned,
		Idx:      idx,
		IsReboot: idx == CmdRebootNotice,
	}

	if posVal, hasPos := m["pos"]; hasPos {
		if pos, err := asInt(posVal); err == nil {
			out.HasPosition = true
			out.Position = pos
		}
	}

	switch idx {
	case CmdGetVersion:
		verVal, hasVer := m["version"]
		if !hasVer {
			return ParsedFrame{}, errors.New("idx=1 frame missing version")
		}
		out.FirmwareVersion = asFlexibleString(verVal)
		if out.FirmwareVersion == "" {
			return ParsedFrame{}, errors.New("idx=1 frame empty version")
		}
		if idVal, hasID := m["id"]; hasID {
			out.DeviceID = sanitizePrintable(asFlexibleString(idVal))
		}
		if bvVal, hasBV := m["bv"]; hasBV {
			out.BoardVersion = asFlexibleString(bvVal)
		}
		out.HasVersion = true

	case CmdGetTelemetry:
		otVal, ok1 := m["o_t"]
		ctVal, ok2 := m["c_t"]
		crVal, ok3 := m["c_r"]
		if !ok1 || !ok2 || !ok3 {
			return ParsedFrame{}, errors.New("idx=4 frame missing o_t/c_t/c_r")
		}
		ot, err1 := asFloat(otVal)
		ct, err2 := asFloat(ctVal)
		cr, err3 := asFloat(crVal)
		if err1 != nil || err2 != nil || err3 != nil {
			return ParsedFrame{}, errors.New("idx=4 frame non-numeric telemetry")
		}
		out.HasTelemetry = true
		out.RawOutTempMilliC = int(ot)
		out.RawChipTempMilliC = int(ct)
		out.RawVoltageDeciV = int(cr)
		out.ExternalProbePresent = ot > NoProbeFloorMilliC && ot < 100000
		out.ExternalTempC = ot / 1000.0
		out.ChipTempC = ct / 1000.0

		// FW 20231207+ reports c_r in decivolts (0..240 => 0.0..24.0V; >11.5V means 12V active).
		// Earlier High-Precision FW 20230710 reports raw 12-bit ADC count (~630..700 when 12V active; QHY V24 checks c_r > 80).
		if cr > 240 {
			out.VoltageIsRawADC = true
			out.VoltageV = 12.0
			out.Has12VPower = true
		} else {
			out.VoltageIsRawADC = false
			out.VoltageV = cr / 10.0
			out.Has12VPower = out.VoltageV > Min12VSupplyVolts
		}

		if sgVal, hasSG := m["sg"]; hasSG {
			if sg, err := asInt(sgVal); err == nil {
				out.HasStallGuard = true
				out.StallGuard = sg
			}
		}

	case CmdGetPosition:
		if !out.HasPosition {
			return ParsedFrame{}, errors.New("idx=5 frame missing pos")
		}

	case CmdAbsoluteMove:
		if stepVal, hasStep := m["step"]; hasStep {
			if st, err := asInt(stepVal); err == nil {
				out.HasMoveState = true
				out.MoveActive = st != 0
				if tarVal, hasTar := m["tar"]; hasTar {
					if rem, err2 := asInt(tarVal); err2 == nil {
						out.MoveRemaining = rem
					}
				}
			}
		}
	}

	return out, nil
}

// sanitizeRawControlBytesInStrings strips raw control bytes (< 0x20) inside JSON string literals
// while preserving valid escape sequences, preventing RFC 8259 decode errors on FW 20230710.
func sanitizeRawControlBytesInStrings(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inStr {
			if c == '"' {
				inStr = true
			}
			b.WriteByte(c)
			continue
		}
		if esc {
			esc = false
			b.WriteByte(c)
			continue
		}
		if c == '\\' {
			esc = true
			b.WriteByte(c)
			continue
		}
		if c == '"' {
			inStr = false
			b.WriteByte(c)
			continue
		}
		if c < 0x20 {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func asInt(v any) (int, error) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i), nil
		}
		f, err := n.Float64()
		if err != nil {
			return 0, err
		}
		return int(f), nil
	case float64:
		return int(n), nil
	case int:
		return n, nil
	default:
		return 0, fmt.Errorf("expected number, got %T", v)
	}
}

func asFloat(v any) (float64, error) {
	switch n := v.(type) {
	case json.Number:
		return n.Float64()
	case float64:
		return n, nil
	case int:
		return float64(n), nil
	default:
		return 0, fmt.Errorf("expected float, got %T", v)
	}
}

func asFlexibleString(v any) string {
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case json.Number:
		return s.String()
	case float64:
		return strconv.FormatInt(int64(s), 10)
	case int:
		return strconv.Itoa(s)
	default:
		return ""
	}
}

func sanitizePrintable(s string) string {
	var b bytes.Buffer
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c <= 0x7e {
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}
