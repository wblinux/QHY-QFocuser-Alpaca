package focuser

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/serialport"
)

func newTestStore(t *testing.T, tweak func(*config.Config)) *config.Store {
	t.Helper()
	s, err := config.LoadOrCreate(filepath.Join(t.TempDir(), "cfg.json"))
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	_ = s.Update(func(c *config.Config) {
		c.OpenSettleMs = 10
		c.DrainWindowMs = 10
		c.CommandTimeoutMs = 250
		c.SubTimeoutKickMs = 40
		c.MaxRetries = 3
		if tweak != nil {
			tweak(c)
		}
	})
	return s
}

func TestManager_ScreenshotReproduction_StaleIdx5Pos5000OnHandshake(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()

	// Preload buffer AND inject sticky {"idx":5,"pos":5000} right as {"cmd_id":1} arrives,
	// fragmented 3 bytes per Read() — reproducing the exact N.I.N.A. COM16 failure screenshot!
	sim.PreloadOnOpen = "\xff{\"idx\":5,\"pos\":4990}"
	sim.InjectOnFirstCmd = `{"idx":4,"o_t":19200,"c_t":25100,"c_r":122}{"idx":5,"pos":5000}`
	sim.FragmentSize = 3

	store := newTestStore(t, nil)
	mgr := NewManager(store, sim)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect failed on stale idx:5 frame: %v", err)
	}

	st := mgr.Snapshot()
	if !st.Connected {
		t.Fatalf("expected Connected=true")
	}
	if st.Position != 5000 {
		t.Fatalf("expected Position=5000 absorbed from frame, got %d", st.Position)
	}
	if st.FirmwareVersion != "20240828" || st.BoardVersion != "208" {
		t.Fatalf("unexpected version info: %+v", st)
	}
	if st.Stats.AbsorbedFrames < 2 {
		t.Fatalf("expected at least 2 absorbed mismatched frames, got %d", st.Stats.AbsorbedFrames)
	}
	if st.Stats.RetriedCommands != 0 {
		t.Fatalf("expected 0 retries when frames absorbed cleanly, got %d", st.Stats.RetriedCommands)
	}
}

func TestManager_OneReplyBehindUSB_NewlineKickRecovery(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.OneReplyBehind = true

	store := newTestStore(t, func(c *config.Config) {
		c.NewlineKickOnSubTimeout = true
		c.SubTimeoutKickMs = 30
		c.CommandTimeoutMs = 300
	})
	mgr := NewManager(store, sim)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect failed in OneReplyBehind USB mode: %v", err)
	}
	if err := mgr.SyncPosition(context.Background(), 7777); err != nil {
		t.Fatalf("SyncPosition failed in OneReplyBehind mode: %v", err)
	}
	st := mgr.Snapshot()
	if st.Position != 7777 {
		t.Fatalf("expected synced position 7777, got %d", st.Position)
	}
}

func TestManager_HandshakeTimeoutBackoffAndRetry(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.DropNextCommands = 2 // first 2 {"cmd_id":1} attempts time out, 3rd succeeds

	store := newTestStore(t, func(c *config.Config) {
		c.CommandTimeoutMs = 120
		c.SubTimeoutKickMs = 40
		c.MaxRetries = 3
	})
	mgr := NewManager(store, sim)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("expected Connect to succeed on retry, got: %v", err)
	}
	st := mgr.Snapshot()
	if st.Stats.RetriedCommands != 2 {
		t.Fatalf("expected 2 retries, got %d", st.Stats.RetriedCommands)
	}
}

func TestManager_MoveAndHalt_CompatIdx3AndIdx5(t *testing.T) {
	for _, altIdx5 := range []bool{false, true} {
		name := "halt_idx3"
		if altIdx5 {
			name = "halt_idx5"
		}
		t.Run(name, func(t *testing.T) {
			sim := serialport.NewSimDevice()
			defer sim.CloseSimulator()
			sim.StepRatePerTick = 50 // slow enough to catch mid-move
			sim.AbortRepliesIdx5 = altIdx5

			store := newTestStore(t, nil)
			mgr := NewManager(store, sim)
			defer mgr.Close()

			if err := mgr.Connect(context.Background()); err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if err := mgr.Move(context.Background(), 20000); err != nil {
				t.Fatalf("Move: %v", err)
			}
			if !mgr.Snapshot().IsMoving {
				t.Fatalf("expected IsMoving=true right after Move")
			}

			time.Sleep(80 * time.Millisecond)
			if err := mgr.Halt(context.Background()); err != nil {
				t.Fatalf("Halt failed (%s): %v", name, err)
			}
			st := mgr.Snapshot()
			if st.IsMoving {
				t.Fatalf("expected IsMoving=false immediately after Halt")
			}
			if st.Position <= 5000 || st.Position >= 20000 {
				t.Fatalf("expected halted mid-way position between 5000 and 20000, got %d", st.Position)
			}
		})
	}
}

func TestManager_ConcurrentOperationsSerializedNoCrossTalk(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()

	store := newTestStore(t, nil)
	mgr := NewManager(store, sim)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx := context.Background()
			switch id % 4 {
			case 0:
				_ = mgr.SetSpeed(ctx, (id%8)+1)
			case 1:
				_ = mgr.SetReverse(ctx, id%2 == 0)
			case 2:
				_ = mgr.SetHoldSettings(ctx, true, 5, 10, 1)
			case 3:
				_ = mgr.Snapshot()
			}
		}(i)
	}
	wg.Wait()

	st := mgr.Snapshot()
	if !st.Connected || st.Stats.ParseErrors != 0 {
		t.Fatalf("unexpected state after concurrency storm: connected=%v parseErrors=%d", st.Connected, st.Stats.ParseErrors)
	}
}

func TestManager_PostMoveTelemetrySilence_AndAutoReconnect(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()

	store := newTestStore(t, func(c *config.Config) {
		c.AutoReconnect = true
		c.CommandTimeoutMs = 120
		c.MaxRetries = 1
	})
	mgr := NewManager(store, sim)
	mgr.SetPollIntervalsForTest(40*time.Millisecond, 80*time.Millisecond, 120*time.Millisecond)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// 1. Mute telemetry (firmware post-move 10s silence): must NOT drop connection!
	sim.SetMuteTelemetry(true)
	time.Sleep(220 * time.Millisecond)
	if !mgr.Snapshot().Connected {
		t.Fatalf("connection dropped during telemetry silence; expected resilience")
	}
	sim.SetMuteTelemetry(false)

	// 2. Transient USB unplug -> auto-reconnect when replugged
	sim.SetSevered(true)
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if mgr.Snapshot().Reconnecting {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	sim.SetSevered(false) // Replug USB!

	deadline = time.Now().Add(2000 * time.Millisecond)
	for time.Now().Before(deadline) {
		st := mgr.Snapshot()
		if st.Connected && !st.Reconnecting && st.Stats.ReconnectCount >= 1 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("expected silent auto-reconnect after USB replug, got state: %+v", mgr.Snapshot())
}

func TestManager_TemperatureFallbackAndTempComp(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.SetExternalProbe(false, -111311) // unplugged sentinel!

	store := newTestStore(t, func(c *config.Config) {
		c.TemperatureSource = "auto"
	})
	mgr := NewManager(store, sim)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// In "auto" mode, unplugged probe (-111.3C) falls back to chip temp (24.8C)
	temp, err := mgr.EffectiveTemperature()
	if err != nil || math.Abs(temp-24.8) > 0.05 {
		t.Fatalf("expected auto fallback to 24.8C chip temp, got %v (err=%v)", temp, err)
	}

	// In strict "external" mode with unplugged probe, returns ErrTemperatureUnavailable
	_ = store.Update(func(c *config.Config) { c.TemperatureSource = "external" })
	_, err = mgr.EffectiveTemperature()
	if !errors.Is(err, ErrTemperatureUnavailable) {
		t.Fatalf("expected ErrTemperatureUnavailable when external selected without probe, got %v", err)
	}
}

func TestManager_RealHardwareFW20230710_ContinuousStabilityZeroDrops(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	// Exact FW 20230710 hardware timing & quirks captured from live rig COM16:
	// - ~200ms command-to-reply latency
	// - '\n' kicks poison rx_buf for 500ms
	// - cmd_id:7 and cmd_id:13 emit dual JSON frames
	sim.ReplyDelayMs = 200
	sim.PoisonRxOnNewline = true
	sim.FirmwareVersion = 20230710
	sim.VoltageDeciV = 642

	s, err := config.LoadOrCreate(filepath.Join(t.TempDir(), "cfg-fw20230710.json"))
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}

	mgr := NewManager(s, sim)
	mgr.SetPollIntervalsForTest(120*time.Millisecond, 250*time.Millisecond, 200*time.Millisecond)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect failed on FW 20230710 profile: %v", err)
	}

	// Let background polling run across multiple position + telemetry cycles (~1.6s)
	time.Sleep(1600 * time.Millisecond)

	st := mgr.Snapshot()
	if !st.Connected || st.Reconnecting {
		t.Fatalf("link dropped during idle polling! connected=%v reconnecting=%v lastErr=%q stats=%+v",
			st.Connected, st.Reconnecting, st.LastError, st.Stats)
	}
	if st.Stats.ReconnectCount != 0 {
		t.Fatalf("expected ZERO reconnects on healthy FW 20230710 link, got %d (stats=%+v)", st.Stats.ReconnectCount, st.Stats)
	}
	if st.Stats.RetriedCommands != 0 {
		t.Fatalf("expected ZERO command timeouts/retries on healthy 200ms FW 20230710 link, got %d", st.Stats.RetriedCommands)
	}
}

func TestManager_ThreeDeepFIFOPipeline_FastConnectMoveAndReverse(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	// Exact 3-slot FIFO pipeline observed on live rig COM16 (seq 1..204):
	// 3 stale replies already sitting in MCU FIFO at open, '\n' poisons rx_buf,
	// each valid command pops 1 oldest reply and pushes 1 new reply!
	sim.PipelineDepth = 3
	sim.PoisonRxOnNewline = true
	sim.Position = 7000
	sim.Target = 7000
	sim.SeedPipelineFIFO(
		`{"idx":5,"pos":7000}`,
		`{"idx":4,"temp":-273150,"c_t":22099,"c_r":655,"o_t":25245}`,
		`{"idx":5,"pos":7000}`,
	)

	store := newTestStore(t, func(c *config.Config) {
		c.CommandTimeoutMs = 800
		c.InterCommandGapMs = 15
	})
	mgr := NewManager(store, sim)
	defer mgr.Close()

	start := time.Now()
	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect failed on 3-deep FIFO pipeline: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 1200*time.Millisecond {
		t.Fatalf("Connect took too long (%v) on 3-deep FIFO; expected fast pipeline flush", elapsed)
	}

	// Verify Move(5000) succeeds fast (no 5s N.I.N.A. timeout!) and NEVER disconnects link
	ctxMove, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := mgr.Move(ctxMove, 5000); err != nil {
		t.Fatalf("Move(5000) failed on 3-deep FIFO (reproduces N.I.N.A. move error): %v", err)
	}

	// Verify SetReverse(true) applies to hardware cleanly
	if err := mgr.SetReverse(context.Background(), true); err != nil {
		t.Fatalf("SetReverse(true) failed on 3-deep FIFO: %v", err)
	}
	_, _, rev, _, _, _, _ := sim.StateSnapshot()
	if !rev {
		t.Fatalf("expected hardware Reverse=true on SimDevice")
	}
	if st := mgr.Snapshot(); !st.Connected || st.Stats.RetriedCommands != 0 {
		t.Fatalf("expected Connected=true and 0 retries, got connected=%v retries=%d", st.Connected, st.Stats.RetriedCommands)
	}
}

func TestManager_SoftwareReversePreservesPositionAndInvertsHardwareMotion(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.PipelineDepth = 3
	sim.PoisonRxOnNewline = true
	sim.Position = 6000
	sim.Target = 6000
	sim.SeedPipelineFIFO(
		`{"idx":5,"pos":6000}`,
		`{"idx":4,"temp":-273150,"c_t":22099,"c_r":655,"o_t":25245}`,
		`{"idx":5,"pos":6000}`,
	)

	store := newTestStore(t, func(c *config.Config) {
		c.MaxStep = 100000
		c.CommandTimeoutMs = 800
		c.InterCommandGapMs = 15
	})
	mgr := NewManager(store, sim)
	mgr.SetPollIntervalsForTest(40*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := mgr.Snapshot().Position; got != 6000 {
		t.Fatalf("initial Position = %d, want 6000", got)
	}

	// Switch to Software Coordinate Reverse (for firmware batches where cmd_id:7 does not invert motor)
	if err := mgr.SetDirectionMode(context.Background(), false, true); err != nil {
		t.Fatalf("SetDirectionMode(false, true): %v", err)
	}

	// Displayed logical position MUST remain 6000 while raw hardware counter synced to 94000!
	st := mgr.Snapshot()
	if st.Position != 6000 {
		t.Fatalf("Position after SoftwareReverse = %d, want 6000 (raw=%d)", st.Position, st.RawPosition)
	}
	rawPos, _, hwRev, _, _, _, _ := sim.StateSnapshot()
	if rawPos != 94000 || hwRev {
		t.Fatalf("expected SimDevice rawPos=94000 hwRev=false, got rawPos=%d hwRev=%v", rawPos, hwRev)
	}

	// Jog +1000 in logical coordinates (6000 -> 7000) MUST drive hardware DOWN (94000 -> 93000),
	// physically rotating the focuser in the exact opposite direction!
	if err := mgr.MoveRelative(context.Background(), 1000); err != nil {
		t.Fatalf("MoveRelative(+1000): %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := mgr.Snapshot()
		if !cur.IsMoving && cur.Position == 7000 {
			rawAfter, _, _, _, _, _, _ := sim.StateSnapshot()
			if rawAfter != 93000 {
				t.Fatalf("expected raw hardware position 93000 after +1000 logical move, got %d", rawAfter)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for SoftwareReverse move to 7000; snapshot=%+v", mgr.Snapshot())
}

func TestManager_SetMaxStep_UnderSoftwareReversePreservesPosition(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.PipelineDepth = 3
	sim.PoisonRxOnNewline = true
	sim.Position = 92000
	sim.Target = 92000
	sim.SeedPipelineFIFO(
		`{"idx":5,"pos":92000}`,
		`{"idx":4,"temp":-273150,"c_t":25659,"c_r":641,"o_t":25928}`,
		`{"idx":5,"pos":92000}`,
	)

	// Reproduces exact live user state: MaxStep=100000, SoftwareReverse=true, logical Position=8000 (raw=92000)
	store := newTestStore(t, func(c *config.Config) {
		c.MaxStep = 100000
		c.SoftwareReverse = true
		c.CommandTimeoutMs = 800
		c.InterCommandGapMs = 15
	})
	mgr := NewManager(store, sim)
	mgr.SetPollIntervalsForTest(40*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)
	defer mgr.Close()

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := mgr.Snapshot().Position; got != 8000 {
		t.Fatalf("initial Position = %d, want 8000", got)
	}

	// User changes MaxStep from 100000 -> 20000 while at Position 8000 under SoftwareReverse
	if err := mgr.SetMaxStep(context.Background(), 20000); err != nil {
		t.Fatalf("SetMaxStep(20000): %v", err)
	}

	st := mgr.Snapshot()
	if st.MaxStep != 20000 {
		t.Fatalf("MaxStep = %d, want 20000", st.MaxStep)
	}
	if st.Position != 8000 {
		t.Fatalf("Position after SetMaxStep(20000) = %d, want 8000 (must NOT jump to -72000!)", st.Position)
	}
	rawPos, _, _, _, _, _, _ := sim.StateSnapshot()
	if rawPos != 12000 {
		t.Fatalf("expected raw hardware counter synced to 12000 (20000 - 8000), got %d", rawPos)
	}

	// Verify soft limit enforcement: Move(25000) must return ErrInvalidValue
	if err := mgr.Move(context.Background(), 25000); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("expected ErrInvalidValue for Move(25000) > MaxStep(20000), got %v", err)
	}
}

func TestManager_SyncPosition_GuardsZeroMoveAndTempCompAnchor(t *testing.T) {
	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	sim.Position = 20000
	sim.Target = 20000
	sim.StepRatePerTick = 20 // slow enough to stay moving while we assert rejection
	sim.ExternalTempMilliC = 20400

	store := newTestStore(t, func(c *config.Config) {
		c.MaxStep = 20000
		c.TempCompEnabled = true
		c.TempCompStepsPerDegC = 40
		c.TempCompThresholdDegC = 0.5
	})
	mgr := NewManager(store, sim)
	mgr.SetPollIntervalsForTest(40*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)
	defer mgr.Close()

	// 1. Disconnected -> ErrNotConnected
	if err := mgr.SyncPosition(context.Background(), 10000); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected before Connect, got %v", err)
	}

	if err := mgr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// 2. Out-of-range -> ErrInvalidValue
	if err := mgr.SyncPosition(context.Background(), -1); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("expected ErrInvalidValue for -1, got %v", err)
	}
	if err := mgr.SyncPosition(context.Background(), 20001); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("expected ErrInvalidValue for 20001, got %v", err)
	}

	// 3. Seed an old TempComp baseline (15.0°C vs current 20.4°C -> huge +5.4°C drift)
	mgr.stateMu.Lock()
	mgr.tempCompRefC = 15.0
	mgr.hasTempCompRef = true
	mgr.stateMu.Unlock()

	mgr.ClearLogs()

	// 4. Sync from 20000 -> 10000 (midpoint): must send cmd_id:11, zero cmd_id:6, motor stationary
	if err := mgr.SyncPosition(context.Background(), 10000); err != nil {
		t.Fatalf("SyncPosition(10000): %v", err)
	}

	st := mgr.Snapshot()
	if st.Position != 10000 || st.TargetPosition != 10000 || st.IsMoving {
		t.Fatalf("unexpected state after SyncPosition(10000): pos=%d target=%d moving=%v", st.Position, st.TargetPosition, st.IsMoving)
	}

	sawCmd11 := false
	sawCmd6 := false
	for _, entry := range st.RecentLogs {
		if entry.Direction != "TX" {
			continue
		}
		if entry.Payload == `{"cmd_id":11,"init_val":10000}` {
			sawCmd11 = true
		}
		if len(entry.Payload) >= 12 && entry.Payload[:12] == `{"cmd_id":6,` {
			sawCmd6 = true
		}
	}
	if !sawCmd11 {
		t.Fatalf("expected TX cmd_id:11 sync frame in logs, got %+v", st.RecentLogs)
	}
	if sawCmd6 {
		t.Fatalf("SyncPosition must NOT emit any cmd_id:6 Move frame, got %+v", st.RecentLogs)
	}

	// 5. TempComp anchor must now match current 20.4°C so next evaluateTempCompLocked does NOT move motor
	mgr.ioMu.Lock()
	mgr.evaluateTempCompLocked(context.Background(), store.Get())
	mgr.ioMu.Unlock()
	stAfterTc := mgr.Snapshot()
	if stAfterTc.IsMoving || stAfterTc.Position != 10000 {
		t.Fatalf("TempComp unexpectedly triggered move after SyncPosition: pos=%d moving=%v", stAfterTc.Position, stAfterTc.IsMoving)
	}
	mgr.stateMu.RLock()
	refC := mgr.tempCompRefC
	hasRef := mgr.hasTempCompRef
	mgr.stateMu.RUnlock()
	if !hasRef || math.Abs(refC-20.4) > 0.05 {
		t.Fatalf("expected TempComp anchor aligned to ~20.4°C, got hasRef=%v refC=%.2f", hasRef, refC)
	}

	// 6. Moving -> ErrBusyMoving (refuses mutating counter mid-motion)
	if err := mgr.Move(context.Background(), 15000); err != nil {
		t.Fatalf("Move(15000): %v", err)
	}
	if err := mgr.SyncPosition(context.Background(), 5000); !errors.Is(err, ErrBusyMoving) {
		t.Fatalf("expected ErrBusyMoving while motor is moving, got %v", err)
	}
	_ = mgr.Halt(context.Background())
}
