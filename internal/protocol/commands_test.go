package protocol

import (
	"encoding/json"
	"math"
	"testing"
)

func TestBuildCommands_AllCmdIDs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want map[string]any
	}{
		{"version", BuildGetVersion(), map[string]any{"cmd_id": float64(1)}},
		{"rel_move", BuildRelativeMove(1, 250), map[string]any{"cmd_id": float64(2), "dir": float64(1), "step": float64(250)}},
		{"abort", BuildAbort(), map[string]any{"cmd_id": float64(3)}},
		{"telemetry", BuildGetTelemetry(), map[string]any{"cmd_id": float64(4)}},
		{"position", BuildGetPosition(), map[string]any{"cmd_id": float64(5)}},
		{"abs_move", BuildAbsoluteMove(12500), map[string]any{"cmd_id": float64(6), "tar": float64(12500)}},
		{"reverse_on", BuildSetReverse(true), map[string]any{"cmd_id": float64(7), "rev": float64(1)}},
		{"reverse_off", BuildSetReverse(false), map[string]any{"cmd_id": float64(7), "rev": float64(0)}},
		{"sync", BuildSyncPosition(5000), map[string]any{"cmd_id": float64(11), "init_val": float64(5000)}},
		{"hold_force", BuildSetHoldForce(true), map[string]any{"cmd_id": float64(12), "force": float64(1)}},
		{"speed", BuildSetSpeed(2), map[string]any{"cmd_id": float64(13), "speed": float64(2)}},
		{"reset", BuildSoftReset(), map[string]any{"cmd_id": float64(15), "reset": float64(1)}},
		{"hold_current", BuildSetHoldCurrent(4, 8), map[string]any{"cmd_id": float64(16), "ihold": float64(4), "irun": float64(8)}},
		{"tcool", BuildSetTcool(120), map[string]any{"cmd_id": float64(17), "tcool": float64(120)}},
		{"sgthrs", BuildSetStallGuard(10), map[string]any{"cmd_id": float64(18), "sgthrs": float64(10)}},
		{"pdn", BuildSetPdnMode(1), map[string]any{"cmd_id": float64(19), "pdn_d": float64(1)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("invalid json %q: %v", tc.raw, err)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("key %q: got %v, want %v (raw=%s)", k, got[k], v, tc.raw)
				}
			}
		})
	}
}

func TestParseFrame_HandshakeNumericAndOptionalBoard(t *testing.T) {
	// Firmware 20231207 sends numeric version & bv plus control escapes in id
	f1, err := ParseFrame(`{"idx":1,"id":"@\u0019SC8HP\u0006TH2A","version":20231207,"bv":208}`)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if f1.Idx != 1 || f1.FirmwareVersion != "20231207" || f1.BoardVersion != "208" {
		t.Fatalf("unexpected handshake parse: %+v", f1)
	}

	// Older firmware without bv
	f2, err := ParseFrame(`{"idx":1,"id":"QFOCUS","version":"20220901"}`)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if f2.Idx != 1 || f2.FirmwareVersion != "20220901" || f2.BoardVersion != "" {
		t.Fatalf("unexpected handshake parse without bv: %+v", f2)
	}
}

func TestParseFrame_TelemetryConversionsAndProbeSentinel(t *testing.T) {
	// With external probe attached + 12.2V supply
	f1, err := ParseFrame(`{"idx":4,"o_t":18450,"c_t":24300,"c_r":122,"sg":0}`)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !f1.HasTelemetry || !f1.ExternalProbePresent || !f1.Has12VPower {
		t.Fatalf("expected probe + 12V flags: %+v", f1)
	}
	if math.Abs(f1.ExternalTempC-18.45) > 1e-6 || math.Abs(f1.ChipTempC-24.3) > 1e-6 || math.Abs(f1.VoltageV-12.2) > 1e-6 {
		t.Fatalf("wrong unit scaling: %+v", f1)
	}

	// Unplugged probe sentinel (-111311 milli-C) + USB-only 0V
	f2, err := ParseFrame(`{"idx":4,"o_t":-111311,"c_t":27100,"c_r":0}`)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if f2.ExternalProbePresent {
		t.Fatalf("expected ExternalProbePresent=false for -111311 sentinel")
	}
	if f2.Has12VPower || f2.VoltageV != 0 {
		t.Fatalf("expected USB-only 0V: %+v", f2)
	}
}

func TestParseFrame_PositionAndReboot(t *testing.T) {
	fp, err := ParseFrame(`{"idx":5,"pos":-350}`)
	if err != nil || !fp.HasPosition || fp.Position != -350 {
		t.Fatalf("unexpected pos frame: %+v, err=%v", fp, err)
	}
	fr, err := ParseFrame(`{"idx":-1}`)
	if err != nil || !fr.IsReboot {
		t.Fatalf("unexpected reboot frame: %+v, err=%v", fr, err)
	}
}

func TestParseFrame_RealHardwareFW20230710_RawCRAndRawADC(t *testing.T) {
	// Real frame from COM16 FW 20230710 containing raw unescaped \r (0x0D) inside "id"
	rawVer := "{\"idx\":1,\"id\":\"6GSA7PN\rTH2A\",\"version\":20230710}"
	fv, err := ParseFrame(rawVer)
	if err != nil {
		t.Fatalf("expected raw control byte inside id to parse cleanly, got err: %v", err)
	}
	if fv.FirmwareVersion != "20230710" || fv.DeviceID != "6GSA7PNTH2A" {
		t.Fatalf("unexpected FW 20230710 version parse: %+v", fv)
	}

	// Real telemetry frame from COM16 FW 20230710: c_r=642 (raw ADC, NOT 64.2V!)
	rawTel := `{"idx":4,"temp":-273150,"c_t":20226,"c_r":642,"o_t":25847}`
	ft, err := ParseFrame(rawTel)
	if err != nil {
		t.Fatalf("unexpected telemetry err: %v", err)
	}
	if !ft.Has12VPower || !ft.VoltageIsRawADC || ft.VoltageV > 20.0 {
		t.Fatalf("expected c_r=642 to be detected as raw ADC 12V present (not 64.2V), got: %+v", ft)
	}
}
