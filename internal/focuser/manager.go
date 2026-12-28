package focuser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/protocol"
	"qfocuser-alpaca/internal/serialport"
)

var (
	ErrNotConnected           = errors.New("focuser is not connected")
	ErrInvalidValue           = errors.New("value out of range")
	ErrBusyMoving             = errors.New("focuser is currently moving; halt before syncing position")
	ErrTemperatureUnavailable = errors.New("temperature sensor not available")
)

const (
	MaxRingLogEntries     = 160
	defaultMovePollPeriod = 240 * time.Millisecond
	defaultIdlePosPeriod  = 1500 * time.Millisecond
	defaultIdleTelPeriod  = 4000 * time.Millisecond
	defaultReconnectDelay = 1500 * time.Millisecond
	motionStallTimeout    = 10 * time.Second
	telemetryMissBackoff  = 5 * time.Second
)

// FrameLogEntry records a timestamped serial event or JSON frame in the ring buffer.
type FrameLogEntry struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp"`
	Direction string `json:"direction"` // "TX" | "RX" | "RX-ABSORBED" | "WARN" | "INFO" | "ERR"
	Payload   string `json:"payload"`
	Note      string `json:"note,omitempty"`
}

// Diagnostics tracks reliability and frame-absorption telemetry.
type Diagnostics struct {
	TxFrames         uint64 `json:"tx_frames"`
	RxFrames         uint64 `json:"rx_frames"`
	AbsorbedFrames   uint64 `json:"absorbed_frames"`
	RetriedCommands  uint64 `json:"retried_commands"`
	ParseErrors      uint64 `json:"parse_errors"`
	DroppedBytes     uint64 `json:"dropped_bytes"`
	ReconnectCount   uint64 `json:"reconnect_count"`
	NewlineKicksSent uint64 `json:"newline_kicks_sent"`
	RebootNotices    uint64 `json:"reboot_notices"`
}

// StateSnapshot represents an immutable, lock-free-readable view of the focuser state.
type StateSnapshot struct {
	Connected            bool            `json:"connected"`
	Connecting           bool            `json:"connecting"`
	Reconnecting         bool            `json:"reconnecting"`
	ActivePort           string          `json:"active_port"`
	LastError            string          `json:"last_error"`
	DeviceID             string          `json:"device_id"`
	FirmwareVersion      string          `json:"firmware_version"`
	BoardVersion         string          `json:"board_version"`
	Position             int             `json:"position"`
	RawPosition          int             `json:"raw_position"`
	TargetPosition       int             `json:"target_position"`
	IsMoving             bool            `json:"is_moving"`
	MaxStep              int             `json:"max_step"`
	MaxIncrement         int             `json:"max_increment"`
	StepSizeMicrons      float64         `json:"step_size_microns"`
	Reverse              bool            `json:"reverse"`
	SoftwareReverse      bool            `json:"software_reverse"`
	Speed                int             `json:"speed"`
	HoldForceEnabled     bool            `json:"hold_force_enabled"`
	HoldApplied          bool            `json:"hold_applied"`
	HoldCurrentIHold     int             `json:"hold_current_ihold"`
	HoldCurrentIRun      int             `json:"hold_current_irun"`
	PdnMode              int             `json:"pdn_mode"`
	HasTelemetry         bool            `json:"has_telemetry"`
	ExternalProbePresent bool            `json:"external_probe_present"`
	ExternalTempC        float64         `json:"external_temp_c"`
	ChipTempC            float64         `json:"chip_temp_c"`
	EffectiveTempC       float64         `json:"effective_temp_c"`
	EffectiveTempValid   bool            `json:"effective_temp_valid"`
	TemperatureSource    string          `json:"temperature_source"`
	VoltageV             float64         `json:"voltage_v"`
	VoltageIsRawADC      bool            `json:"voltage_is_raw_adc"`
	RawVoltageADC        int             `json:"raw_voltage_adc"`
	Has12VPower          bool            `json:"has_12v_power"`
	StallGuard           int             `json:"stallguard"`
	TempCompEnabled      bool            `json:"temp_comp_enabled"`
	TempCompStepsPerDegC float64         `json:"temp_comp_steps_per_degc"`
	TempCompThresholdC   float64         `json:"temp_comp_threshold_degc"`
	LastUpdatedUTC       time.Time       `json:"last_updated_utc"`
	Stats                Diagnostics     `json:"stats"`
	RecentLogs           []FrameLogEntry `json:"recent_logs"`
}

type transactOpts struct {
	altIdx        int
	matchPred     func(protocol.ParsedFrame) bool
	timeout       time.Duration
	maxRetries    int
	optionalReply bool
}

// Manager serializes all serial I/O, flushes multi-slot MCU reply FIFOs cleanly,
// absorbs out-of-order frames, runs smart polling, and heals transient USB disconnects.
type Manager struct {
	store    *config.Store
	provider serialport.Provider

	ioMu         sync.Mutex // Strictly serializes all serial port open/close/transact calls
	port         serialport.Port
	framer       protocol.Framer
	lastIoDoneAt time.Time

	stateMu              sync.RWMutex
	connected            bool
	connecting           bool
	reconnecting         bool
	desiredConnect       bool
	activePort           string
	lastError            string
	deviceID             string
	firmwareVersion      string
	boardVersion         string
	rawPosition          int
	hasInitialPos        bool
	rawTargetPosition    int
	isMoving             bool
	suppressPosFrames    int
	lastMoveProgress     time.Time
	hasTelemetry         bool
	externalProbePresent bool
	externalTempC        float64
	chipTempC            float64
	voltageV             float64
	voltageIsRawADC      bool
	rawVoltageADC        int
	has12VPower          bool
	holdApplied          bool
	holdPending12V       bool
	stallGuard           int
	tempFilter           []float64
	tempCompRefC         float64
	hasTempCompRef       bool
	consecutivePosMisses int
	nextTelemetryAllowed time.Time
	lastPositionPoll     time.Time
	lastUpdatedUTC       time.Time
	stats                Diagnostics
	logSeq               uint64
	ringLogs             []FrameLogEntry

	movePollInterval  time.Duration
	idlePosInterval   time.Duration
	idleTelInterval   time.Duration
	reconnectInterval time.Duration

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewManager(store *config.Store, provider serialport.Provider) *Manager {
	m := &Manager{
		store:             store,
		provider:          provider,
		lastUpdatedUTC:    time.Now().UTC(),
		movePollInterval:  defaultMovePollPeriod,
		idlePosInterval:   defaultIdlePosPeriod,
		idleTelInterval:   defaultIdleTelPeriod,
		reconnectInterval: defaultReconnectDelay,
		stopCh:            make(chan struct{}),
	}
	m.wg.Add(1)
	go m.supervisorLoop()
	return m
}

func toLogicalPos(raw int, cfg config.Config) int {
	if cfg.SoftwareReverse {
		return cfg.MaxStep - raw
	}
	return raw
}

func toRawPos(logical int, cfg config.Config) int {
	if cfg.SoftwareReverse {
		return cfg.MaxStep - logical
	}
	return logical
}

func (m *Manager) SetPollIntervalsForTest(movePoll, idlePos, reconnect time.Duration) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.movePollInterval = movePoll
	m.idlePosInterval = idlePos
	m.idleTelInterval = idlePos * 2
	m.reconnectInterval = reconnect
}

func (m *Manager) Close() {
	select {
	case <-m.stopCh:
		return
	default:
		close(m.stopCh)
	}
	m.wg.Wait()
	_ = m.Disconnect(context.Background())
}

func (m *Manager) ListPorts() ([]serialport.PortInfo, error) {
	cfg := m.store.Get()
	return m.provider.ListPorts(cfg.TargetVID, cfg.TargetPID)
}

func (m *Manager) ConnectAsync() {
	m.stateMu.Lock()
	if m.connected || m.connecting {
		m.stateMu.Unlock()
		return
	}
	m.connecting = true
	m.desiredConnect = true
	m.stateMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = m.Connect(ctx)
	}()
}

func (m *Manager) DisconnectAsync() {
	go func() {
		_ = m.Disconnect(context.Background())
	}()
}

func (m *Manager) Connect(ctx context.Context) error {
	m.stateMu.Lock()
	m.connecting = true
	m.desiredConnect = true
	m.lastError = ""
	m.stateMu.Unlock()

	defer func() {
		m.stateMu.Lock()
		m.connecting = false
		m.stateMu.Unlock()
	}()

	m.ioMu.Lock()
	defer m.ioMu.Unlock()

	err := m.connectLocked(ctx, false)
	if err != nil {
		m.stateMu.Lock()
		m.lastError = err.Error()
		m.stateMu.Unlock()
	}
	return err
}

func (m *Manager) connectLocked(ctx context.Context, isAutoReconnect bool) error {
	if m.port != nil {
		m.stateMu.RLock()
		already := m.connected && !m.reconnecting
		m.stateMu.RUnlock()
		if already {
			return nil
		}
		_ = m.port.Close()
		m.port = nil
	}

	cfg := m.store.Get()
	portName, err := m.resolveTargetPort(cfg)
	if err != nil {
		return err
	}

	p, err := m.provider.Open(portName, serialport.OpenOptions{
		BaudRate: cfg.BaudRate,
		DTR:      cfg.DtrEnable,
		RTS:      cfg.RtsEnable,
	})
	if err != nil {
		return err
	}

	m.port = p
	m.framer.Reset()
	m.lastIoDoneAt = time.Time{}

	if cfg.OpenSettleMs > 0 {
		select {
		case <-ctx.Done():
			_ = p.Close()
			m.port = nil
			return ctx.Err()
		case <-time.After(time.Duration(cfg.OpenSettleMs) * time.Millisecond):
		}
	}
	_ = p.PurgeRx()
	if cfg.DrainWindowMs > 0 {
		m.drainStrayFramesLocked(time.Duration(cfg.DrainWindowMs) * time.Millisecond)
	}

	m.stateMu.Lock()
	m.hasInitialPos = false
	m.suppressPosFrames = 0
	m.stateMu.Unlock()

	cmdTimeout := time.Duration(cfg.CommandTimeoutMs) * time.Millisecond

	// Step 1: Version Handshake (cmd_id: 1 -> idx: 1)
	// Pipeline-aware transactLocked automatically clocks out any 1..3 queued FIFO frames via {"cmd_id":5} probes!
	verFrame, err := m.transactLocked(ctx, protocol.BuildGetVersion(), protocol.CmdGetVersion, transactOpts{
		altIdx:     -999,
		timeout:    cmdTimeout,
		maxRetries: cfg.MaxRetries,
	})
	if err != nil {
		_ = p.Close()
		m.port = nil
		return fmt.Errorf("Q-Focuser handshake failed on %s: %w", portName, err)
	}

	// Step 2: Query initial position
	posFrame, posErr := m.transactLocked(ctx, protocol.BuildGetPosition(), protocol.CmdGetPosition, transactOpts{
		altIdx:     -999,
		timeout:    cmdTimeout,
		maxRetries: cfg.MaxRetries,
	})
	if posErr != nil {
		m.stateMu.RLock()
		hadAbsorbedPos := m.hasInitialPos
		m.stateMu.RUnlock()
		if !hadAbsorbedPos {
			_ = p.Close()
			m.port = nil
			return fmt.Errorf("initial position read failed on %s: %w", portName, posErr)
		}
	} else if posFrame.HasPosition {
		m.stateMu.Lock()
		m.rawPosition = posFrame.Position
		m.rawTargetPosition = posFrame.Position
		m.hasInitialPos = true
		m.stateMu.Unlock()
	}

	// Step 3: Apply speed & hardware reverse (when SoftwareReverse is active, cfg.Reverse is normalized to false)
	_, _ = m.transactLocked(ctx, protocol.BuildSetSpeed(cfg.Speed), protocol.CmdSetSpeed, transactOpts{
		altIdx:        -999,
		timeout:       cmdTimeout,
		maxRetries:    1,
		optionalReply: true,
	})
	_, _ = m.transactLocked(ctx, protocol.BuildSetReverse(cfg.Reverse), protocol.CmdSetReverse, transactOpts{
		altIdx:        -999,
		timeout:       cmdTimeout,
		maxRetries:    1,
		optionalReply: true,
	})

	// Step 4: Best-effort telemetry read
	telTimeout := 900 * time.Millisecond
	if cmdTimeout < telTimeout {
		telTimeout = cmdTimeout
	}
	telFrame, telErr := m.transactLocked(ctx, protocol.BuildGetTelemetry(), protocol.CmdGetTelemetry, transactOpts{
		altIdx:        -999,
		timeout:       telTimeout,
		maxRetries:    0,
		optionalReply: true,
	})
	if telErr == nil && telFrame.HasTelemetry {
		m.applyHoldPolicyLocked(ctx, cfg, telFrame.VoltageV, telFrame.Has12VPower)
	} else {
		m.stateMu.Lock()
		m.holdPending12V = true
		m.stateMu.Unlock()
	}

	m.stateMu.Lock()
	m.connected = true
	m.reconnecting = false
	m.activePort = p.Name()
	m.deviceID = verFrame.DeviceID
	m.firmwareVersion = verFrame.FirmwareVersion
	m.boardVersion = verFrame.BoardVersion
	m.isMoving = false
	m.rawTargetPosition = m.rawPosition
	m.consecutivePosMisses = 0
	m.hasTempCompRef = false
	m.lastError = ""
	m.lastUpdatedUTC = time.Now().UTC()
	logPos := toLogicalPos(m.rawPosition, cfg)
	if isAutoReconnect {
		m.stats.ReconnectCount++
		m.appendLogLocked("INFO", fmt.Sprintf("Auto-reconnected on %s (FW %s, Pos %d)", p.Name(), verFrame.FirmwareVersion, logPos), "")
	} else {
		m.appendLogLocked("INFO", fmt.Sprintf("Connected on %s (FW %s, Board %s, Pos %d)", p.Name(), verFrame.FirmwareVersion, verFrame.BoardVersion, logPos), "")
	}
	m.stateMu.Unlock()
	return nil
}

func (m *Manager) applyHoldPolicyLocked(ctx context.Context, cfg config.Config, voltage float64, has12V bool) {
	timeout := time.Duration(cfg.CommandTimeoutMs) * time.Millisecond
	if has12V {
		_, _ = m.transactLocked(ctx, protocol.BuildSetPdnMode(cfg.PdnMode), protocol.CmdSetPdnMode, transactOpts{
			altIdx:        -999,
			timeout:       350 * time.Millisecond,
			maxRetries:    0,
			optionalReply: true,
		})
		_, _ = m.transactLocked(ctx, protocol.BuildSetHoldCurrent(cfg.HoldCurrentIHold, cfg.HoldCurrentIRun), protocol.CmdSetHoldCurrent, transactOpts{
			altIdx:        -999,
			timeout:       timeout,
			maxRetries:    1,
			optionalReply: true,
		})
		_, _ = m.transactLocked(ctx, protocol.BuildSetHoldForce(cfg.HoldForceEnabled), protocol.CmdSetHoldForce, transactOpts{
			altIdx:        -999,
			timeout:       timeout,
			maxRetries:    1,
			optionalReply: true,
		})
		if cfg.TcoolThreshold > 0 {
			_, _ = m.transactLocked(ctx, protocol.BuildSetTcool(cfg.TcoolThreshold), protocol.CmdSetTcool, transactOpts{
				altIdx: -999, timeout: 350 * time.Millisecond, optionalReply: true,
			})
		}
		if cfg.StallGuardThreshold > 0 {
			_, _ = m.transactLocked(ctx, protocol.BuildSetStallGuard(cfg.StallGuardThreshold), protocol.CmdSetStallGuard, transactOpts{
				altIdx: -999, timeout: 350 * time.Millisecond, optionalReply: true,
			})
		}
		m.stateMu.Lock()
		m.holdApplied = cfg.HoldForceEnabled
		m.holdPending12V = false
		m.stateMu.Unlock()
	} else if voltage == 0 {
		_, _ = m.transactLocked(ctx, protocol.BuildSetHoldCurrent(0, 5), protocol.CmdSetHoldCurrent, transactOpts{
			altIdx:        -999,
			timeout:       timeout,
			maxRetries:    0,
			optionalReply: true,
		})
		m.stateMu.Lock()
		m.holdApplied = false
		m.holdPending12V = false
		m.stateMu.Unlock()
	}
}

func (m *Manager) resolveTargetPort(cfg config.Config) (string, error) {
	if cfg.PortMode == "sim" {
		return "SIM", nil
	}
	if cfg.PortMode == "manual" && strings.TrimSpace(cfg.ManualPort) != "" {
		return strings.TrimSpace(cfg.ManualPort), nil
	}
	ports, err := m.provider.ListPorts(cfg.TargetVID, cfg.TargetPID)
	if err == nil {
		for _, p := range ports {
			if p.IsQHYCandidate && !p.IsSimulated {
				return p.Name, nil
			}
		}
		for _, p := range ports {
			if p.IsQHYCandidate {
				return p.Name, nil
			}
		}
	}
	if strings.TrimSpace(cfg.ManualPort) != "" {
		return strings.TrimSpace(cfg.ManualPort), nil
	}
	return "", fmt.Errorf("no QHY Q-Focuser serial port found (VID_%s&PID_%s)", cfg.TargetVID, cfg.TargetPID)
}

func (m *Manager) Disconnect(ctx context.Context) error {
	m.stateMu.Lock()
	m.desiredConnect = false
	m.connecting = false
	m.reconnecting = false
	wasMoving := m.isMoving
	m.stateMu.Unlock()

	m.ioMu.Lock()
	defer m.ioMu.Unlock()

	if m.port != nil {
		if wasMoving {
			_, _ = m.transactLocked(ctx, protocol.BuildAbort(), protocol.CmdAbort, transactOpts{
				altIdx:        protocol.CmdGetPosition,
				timeout:       400 * time.Millisecond,
				maxRetries:    0,
				optionalReply: true,
			})
		}
		_ = m.port.Close()
		m.port = nil
	}

	m.stateMu.Lock()
	if m.connected {
		m.appendLogLocked("INFO", "Disconnected", "")
	}
	m.connected = false
	m.isMoving = false
	m.activePort = ""
	m.stateMu.Unlock()
	return nil
}

func (m *Manager) drainStrayFramesLocked(window time.Duration) {
	if m.port == nil || window <= 0 {
		return
	}
	deadline := time.Now().Add(window)
	_ = m.port.SetReadDeadline(deadline)
	var buf [128]byte
	for time.Now().Before(deadline) {
		n, err := m.port.Read(buf[:])
		if n > 0 {
			frames := m.framer.Feed(buf[:n])
			for _, raw := range frames {
				if pf, perr := protocol.ParseFrame(raw); perr == nil {
					m.absorbSideEffectFrame(pf, "drain")
				}
			}
		}
		if err != nil {
			break
		}
	}
	m.framer.Reset()
}

// transactLocked executes a single serialized command->response transaction with:
// 1. Streaming {...} JSON framing
// 2. Multi-slot MCU FIFO pipeline flushing via harmless {"cmd_id":5} probes whenever an older idx frame pops out
//    (eliminates 10s handshake stalls and N.I.N.A. Move timeouts on FW 20230710 without ever poisoning rx_buf with '\n')
// 3. Optional single '\n' sub-timeout kick only when explicitly enabled for empty-FIFO xHCI test mode
// 4. Stepped backoff retries if the line was genuinely silent
func (m *Manager) transactLocked(ctx context.Context, cmd string, expectedIdx int, opts transactOpts) (protocol.ParsedFrame, error) {
	if m.port == nil {
		return protocol.ParsedFrame{}, ErrNotConnected
	}
	cfg := m.store.Get()
	timeout := opts.timeout
	if timeout <= 0 {
		timeout = time.Duration(cfg.CommandTimeoutMs) * time.Millisecond
	}
	retries := opts.maxRetries
	if retries < 0 {
		retries = 0
	}

	settleSlice := 25 * time.Millisecond
	if cfg.CommandTimeoutMs <= 400 {
		settleSlice = 10 * time.Millisecond
	}

	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			m.stateMu.Lock()
			m.stats.RetriedCommands++
			m.appendLogLocked("WARN", cmd, fmt.Sprintf("retry %d/%d after %v", attempt, retries, lastErr))
			m.stateMu.Unlock()

			_ = m.port.PurgeRx()
			m.framer.Reset()
			backoff := time.Duration(attempt*80) * time.Millisecond
			select {
			case <-ctx.Done():
				return protocol.ParsedFrame{}, ctx.Err()
			case <-time.After(backoff):
			}
		}

		if cfg.InterCommandGapMs > 0 && !m.lastIoDoneAt.IsZero() {
			gap := time.Duration(cfg.InterCommandGapMs) * time.Millisecond
			if cfg.CommandTimeoutMs <= 400 && gap > 10*time.Millisecond {
				gap = 10 * time.Millisecond
			}
			if wait := gap - time.Since(m.lastIoDoneAt); wait > 0 {
				select {
				case <-ctx.Done():
					return protocol.ParsedFrame{}, ctx.Err()
				case <-time.After(wait):
				}
			}
		}

		m.stateMu.Lock()
		m.stats.TxFrames++
		m.appendLogLocked("TX", cmd, "")
		m.stateMu.Unlock()

		if _, err := m.port.Write([]byte(cmd)); err != nil {
			m.lastIoDoneAt = time.Now()
			if isFatalPortError(err) {
				return protocol.ParsedFrame{}, err
			}
			lastErr = err
			continue
		}

		attemptStart := time.Now()
		attemptDeadline := attemptStart.Add(timeout)
		kickSent := false
		kickAfter := time.Duration(cfg.SubTimeoutKickMs) * time.Millisecond
		if kickAfter >= timeout {
			kickAfter = timeout / 2
		}

		needPipelineProbe := false
		probesSent := 0
		const maxPipelineProbes = 5

		var readBuf [128]byte
		matched := false
		var matchedFrame protocol.ParsedFrame

		for time.Now().Before(attemptDeadline) {
			if err := ctx.Err(); err != nil {
				m.lastIoDoneAt = time.Now()
				return protocol.ParsedFrame{}, err
			}

			sliceDeadline := attemptDeadline
			if needPipelineProbe && probesSent < maxPipelineProbes {
				probeAt := time.Now().Add(settleSlice)
				if probeAt.Before(sliceDeadline) {
					sliceDeadline = probeAt
				}
			} else if cfg.NewlineKickOnSubTimeout && !kickSent {
				kickAt := attemptStart.Add(kickAfter)
				if kickAt.Before(sliceDeadline) {
					sliceDeadline = kickAt
				}
			}
			_ = m.port.SetReadDeadline(sliceDeadline)

			n, rerr := m.port.Read(readBuf[:])
			if n > 0 {
				rawFrames := m.framer.Feed(readBuf[:n])
				m.syncFramerStats()
				for _, raw := range rawFrames {
					pf, perr := protocol.ParseFrame(raw)
					if perr != nil {
						m.stateMu.Lock()
						m.stats.ParseErrors++
						m.appendLogLocked("WARN", raw, perr.Error())
						m.stateMu.Unlock()
						continue
					}
					isMatch := pf.Idx == expectedIdx ||
						(opts.altIdx != -999 && pf.Idx == opts.altIdx) ||
						(opts.matchPred != nil && opts.matchPred(pf))
					if isMatch {
						if !matched {
							m.applyMatchingFrame(pf)
							matched = true
							matchedFrame = pf
						} else {
							m.absorbSideEffectFrame(pf, "trailing duplicate ack")
						}
					} else {
						m.absorbSideEffectFrame(pf, fmt.Sprintf("expected idx=%d", expectedIdx))
						if expectedIdx != protocol.CmdGetPosition {
							needPipelineProbe = true
						}
					}
				}
				if matched {
					if isDualAckCommand(expectedIdx) && cfg.CommandTimeoutMs > 400 {
						m.drainStrayFramesLocked(25 * time.Millisecond)
					}
					m.lastIoDoneAt = time.Now()
					return matchedFrame, nil
				}
			}

			if rerr != nil {
				if errors.Is(rerr, serialport.ErrReadTimeout) {
					// If the MCU replied with an older FIFO frame (idx != expectedIdx), send a clean
					// read-only {"cmd_id":5} probe to advance the MCU's reply FIFO by 1 slot!
					if needPipelineProbe && probesSent < maxPipelineProbes && time.Now().Before(attemptDeadline) {
						needPipelineProbe = false
						probesSent++
						probeCmd := protocol.BuildGetPosition()
						if _, werr := m.port.Write([]byte(probeCmd)); werr == nil {
							m.stateMu.Lock()
							m.stats.TxFrames++
							m.appendLogLocked("TX", probeCmd, fmt.Sprintf("fifo-flush %d for idx=%d", probesSent, expectedIdx))
							m.stateMu.Unlock()
							continue
						}
					}
					if cfg.NewlineKickOnSubTimeout && !kickSent && time.Now().Before(attemptDeadline) {
						kickSent = true
						if _, werr := m.port.Write([]byte("\n")); werr == nil {
							m.stateMu.Lock()
							m.stats.NewlineKicksSent++
							m.stateMu.Unlock()
							continue
						}
					}
					if time.Now().Before(attemptDeadline) {
						continue
					}
					lastErr = fmt.Errorf("%w: waiting for idx=%d", serialport.ErrReadTimeout, expectedIdx)
					break
				}
				m.lastIoDoneAt = time.Now()
				return protocol.ParsedFrame{}, rerr
			}
		}

		m.lastIoDoneAt = time.Now()
		if lastErr == nil {
			lastErr = fmt.Errorf("%w: waiting for idx=%d", serialport.ErrReadTimeout, expectedIdx)
		}
		if opts.optionalReply {
			return protocol.ParsedFrame{}, lastErr
		}
	}

	return protocol.ParsedFrame{}, lastErr
}

func isDualAckCommand(idx int) bool {
	return idx == protocol.CmdSetReverse || idx == protocol.CmdSetHoldForce || idx == protocol.CmdSetSpeed || idx == protocol.CmdSetHoldCurrent
}

// flushPositionPipelineLocked sends 3 quick read-only GetPosition queries after a SyncPosition
// so stale pre-sync idx:5 frames sitting in a 3-deep MCU FIFO cannot revert the synced step reading.
func (m *Manager) flushPositionPipelineLocked(ctx context.Context) {
	if m.port == nil {
		return
	}
	for i := 0; i < 3; i++ {
		_, err := m.transactLocked(ctx, protocol.BuildGetPosition(), protocol.CmdGetPosition, transactOpts{
			altIdx:        -999,
			timeout:       300 * time.Millisecond,
			maxRetries:    0,
			optionalReply: true,
		})
		if err != nil {
			break
		}
	}
}

func (m *Manager) syncFramerStats() {
	dropped := m.framer.DroppedBytes()
	m.stateMu.Lock()
	m.stats.DroppedBytes = dropped
	m.stateMu.Unlock()
}

func (m *Manager) applyMatchingFrame(pf protocol.ParsedFrame) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.stats.RxFrames++
	m.appendLogLocked("RX", pf.Raw, "")
	m.updateCachedFieldsLocked(pf)
}

func (m *Manager) absorbSideEffectFrame(pf protocol.ParsedFrame, reason string) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.stats.RxFrames++
	m.stats.AbsorbedFrames++
	m.appendLogLocked("RX-ABSORBED", pf.Raw, reason)
	m.updateCachedFieldsLocked(pf)
}

func (m *Manager) updateCachedFieldsLocked(pf protocol.ParsedFrame) {
	now := time.Now().UTC()
	m.lastUpdatedUTC = now

	if pf.IsReboot {
		m.stats.RebootNotices++
		m.holdPending12V = true
	}
	if pf.HasVersion {
		m.deviceID = pf.DeviceID
		m.firmwareVersion = pf.FirmwareVersion
		if pf.BoardVersion != "" {
			m.boardVersion = pf.BoardVersion
		}
	}
	// Handle FW 20230710 motion completion notification {"idx":6,"step":0,"tar":0}
	if pf.HasMoveState {
		if pf.MoveActive {
			m.lastMoveProgress = now
		} else if m.isMoving {
			m.rawPosition = m.rawTargetPosition
			m.isMoving = false
			m.suppressPosFrames = 3 // ignore up to 3 older in-flight FIFO pos frames that preceded arrival
		}
	}
	if pf.HasPosition {
		if m.suppressPosFrames > 0 && pf.Position != m.rawTargetPosition {
			m.suppressPosFrames--
		} else {
			m.suppressPosFrames = 0
			prev := m.rawPosition
			m.rawPosition = pf.Position
			if !m.hasInitialPos {
				m.hasInitialPos = true
				if !m.isMoving {
					m.rawTargetPosition = pf.Position
				}
			}
			if m.isMoving {
				if pf.Position != prev {
					m.lastMoveProgress = now
				}
				if pf.Position == m.rawTargetPosition {
					m.isMoving = false
				}
			} else {
				m.rawTargetPosition = pf.Position
			}
		}
	}
	if pf.HasTelemetry {
		m.hasTelemetry = true
		m.externalProbePresent = pf.ExternalProbePresent
		m.externalTempC = pf.ExternalTempC
		m.chipTempC = pf.ChipTempC
		m.voltageV = pf.VoltageV
		m.voltageIsRawADC = pf.VoltageIsRawADC
		m.rawVoltageADC = pf.RawVoltageDeciV
		m.has12VPower = pf.Has12VPower
		if pf.HasStallGuard {
			m.stallGuard = pf.StallGuard
		}
		if sample, ok := m.rawActiveTempLocked(); ok {
			if len(m.tempFilter) >= 5 {
				m.tempFilter = append(m.tempFilter[1:], sample)
			} else {
				m.tempFilter = append(m.tempFilter, sample)
			}
		}
	}
}

func (m *Manager) rawActiveTempLocked() (float64, bool) {
	if !m.hasTelemetry {
		return 0, false
	}
	src := m.store.Get().TemperatureSource
	switch src {
	case "external":
		if !m.externalProbePresent {
			return 0, false
		}
		return m.externalTempC, true
	case "chip":
		return m.chipTempC, true
	default:
		if m.externalProbePresent {
			return m.externalTempC, true
		}
		return m.chipTempC, true
	}
}

func (m *Manager) EffectiveTemperature() (float64, error) {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	if !m.connected {
		return 0, ErrNotConnected
	}
	val, ok := m.rawActiveTempLocked()
	if !ok {
		return 0, ErrTemperatureUnavailable
	}
	return math.Round(val*100) / 100, nil
}

// Move commands an absolute focuser move (cmd_id: 6) within logical [0, MaxStep].
func (m *Manager) Move(ctx context.Context, logicalTarget int) error {
	cfg := m.store.Get()
	if logicalTarget < 0 || logicalTarget > cfg.MaxStep {
		return fmt.Errorf("%w: target %d outside [0, %d]", ErrInvalidValue, logicalTarget, cfg.MaxStep)
	}

	rawTarget := toRawPos(logicalTarget, cfg)

	m.stateMu.RLock()
	conn := m.connected
	curRaw := m.rawPosition
	m.stateMu.RUnlock()
	if !conn {
		return ErrNotConnected
	}
	if rawTarget == curRaw {
		m.stateMu.Lock()
		m.rawTargetPosition = rawTarget
		m.isMoving = false
		m.stateMu.Unlock()
		return nil
	}

	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil {
		return ErrNotConnected
	}

	// Mark target before sending cmd_id:6 so if an instant {"idx":6,"step":0,"tar":0} arrives
	// during FIFO flush, updateCachedFieldsLocked knows the exact destination!
	now := time.Now().UTC()
	m.stateMu.Lock()
	m.rawTargetPosition = rawTarget
	m.isMoving = true
	m.suppressPosFrames = 0
	m.lastMoveProgress = now
	m.hasTempCompRef = false
	m.stateMu.Unlock()

	mf, err := m.transactLocked(ctx, protocol.BuildAbsoluteMove(rawTarget), protocol.CmdAbsoluteMove, transactOpts{
		altIdx:     -999,
		timeout:    time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries: 1,
	})
	if err != nil {
		m.stateMu.Lock()
		m.isMoving = false
		m.rawTargetPosition = m.rawPosition
		m.stateMu.Unlock()
		if isFatalPortError(err) {
			m.handlePossibleLinkFaultLocked(err)
		}
		return err
	}

	m.stateMu.Lock()
	if mf.HasMoveState && !mf.MoveActive {
		m.rawPosition = rawTarget
		m.isMoving = false
	} else {
		m.isMoving = m.rawPosition != rawTarget
	}
	m.lastMoveProgress = time.Now().UTC()
	m.stateMu.Unlock()
	return nil
}

// MoveRelative jogs relative to current logical position, clamped cleanly to [0, MaxStep].
func (m *Manager) MoveRelative(ctx context.Context, delta int) error {
	cfg := m.store.Get()
	m.stateMu.RLock()
	conn := m.connected
	curLogical := toLogicalPos(m.rawPosition, cfg)
	m.stateMu.RUnlock()
	if !conn {
		return ErrNotConnected
	}
	target := curLogical + delta
	if target < 0 {
		target = 0
	} else if target > cfg.MaxStep {
		target = cfg.MaxStep
	}
	return m.Move(ctx, target)
}

// Halt immediately aborts focuser motion (cmd_id: 3), accepting either idx:3 or idx:5 per firmware behavior.
func (m *Manager) Halt(ctx context.Context) error {
	cfg := m.store.Get()
	m.stateMu.RLock()
	conn := m.connected
	m.stateMu.RUnlock()
	if !conn {
		return ErrNotConnected
	}

	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil {
		return ErrNotConnected
	}

	_, err := m.transactLocked(ctx, protocol.BuildAbort(), protocol.CmdAbort, transactOpts{
		altIdx:     protocol.CmdGetPosition,
		timeout:    time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries: 1,
	})
	if err != nil {
		if isFatalPortError(err) {
			m.handlePossibleLinkFaultLocked(err)
		}
		return err
	}

	if posFrame, perr := m.transactLocked(ctx, protocol.BuildGetPosition(), protocol.CmdGetPosition, transactOpts{
		altIdx:        -999,
		timeout:       time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries:    0,
		optionalReply: true,
	}); perr == nil && posFrame.HasPosition {
		m.stateMu.Lock()
		m.rawPosition = posFrame.Position
		m.stateMu.Unlock()
	}

	m.stateMu.Lock()
	m.isMoving = false
	m.suppressPosFrames = 0
	m.rawTargetPosition = m.rawPosition
	m.stateMu.Unlock()
	return nil
}

// SyncPosition calibrates the current logical step counter without moving the motor (cmd_id: 11).
// Refuses execution if disconnected or while the motor is moving, and aligns the temperature
// compensation baseline to the current temperature so subsequent ticks will not pull back to
// pre-sync step offsets.
func (m *Manager) SyncPosition(ctx context.Context, newLogicalPos int) error {
	cfg := m.store.Get()
	if newLogicalPos < 0 || newLogicalPos > cfg.MaxStep {
		return fmt.Errorf("%w: sync position %d outside [0, %d]", ErrInvalidValue, newLogicalPos, cfg.MaxStep)
	}
	rawSync := toRawPos(newLogicalPos, cfg)

	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil {
		return ErrNotConnected
	}

	m.stateMu.Lock()
	if !m.connected {
		m.stateMu.Unlock()
		return ErrNotConnected
	}
	if m.isMoving {
		m.stateMu.Unlock()
		return ErrBusyMoving
	}
	prevRaw := m.rawPosition
	prevTarget := m.rawTargetPosition
	m.suppressPosFrames = 4
	m.rawPosition = rawSync
	m.rawTargetPosition = rawSync
	m.isMoving = false
	m.stateMu.Unlock()

	_, err := m.transactLocked(ctx, protocol.BuildSyncPosition(rawSync), protocol.CmdSyncPosition, transactOpts{
		altIdx: -999,
		matchPred: func(pf protocol.ParsedFrame) bool {
			return pf.Idx == protocol.CmdGetPosition && pf.HasPosition && pf.Position == rawSync
		},
		timeout:    time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries: 1,
	})
	if err != nil {
		m.stateMu.Lock()
		m.rawPosition = prevRaw
		m.rawTargetPosition = prevTarget
		m.suppressPosFrames = 0
		m.stateMu.Unlock()
		if isFatalPortError(err) {
			m.handlePossibleLinkFaultLocked(err)
		}
		return err
	}

	m.flushPositionPipelineLocked(ctx)

	m.stateMu.Lock()
	m.rawPosition = rawSync
	m.rawTargetPosition = rawSync
	m.suppressPosFrames = 0
	m.isMoving = false
	m.lastUpdatedUTC = time.Now().UTC()
	if curTemp, ok := m.rawActiveTempLocked(); ok {
		m.tempCompRefC = curTemp
		m.hasTempCompRef = true
	} else {
		m.hasTempCompRef = false
	}
	m.appendLogLocked("INFO", fmt.Sprintf("Synced position to %d (raw %d, motor stationary)", newLogicalPos, rawSync), "")
	m.stateMu.Unlock()
	return nil
}

// SetDirectionMode configures Normal, Hardware Reverse (cmd_id:7), or Software Coordinate Invert (MaxStep - Pos).
// When switching into/out of SoftwareReverse while connected, it automatically syncs the hardware counter
// so the user's displayed step position stays unchanged while motor rotation direction flips immediately!
func (m *Manager) SetDirectionMode(ctx context.Context, hwReverse bool, swReverse bool) error {
	oldCfg := m.store.Get()
	m.stateMu.RLock()
	curLogical := toLogicalPos(m.rawPosition, oldCfg)
	conn := m.connected
	moving := m.isMoving
	m.stateMu.RUnlock()

	if swReverse {
		hwReverse = false
	}
	if err := m.store.Update(func(c *config.Config) {
		c.Reverse = hwReverse
		c.SoftwareReverse = swReverse
	}); err != nil {
		return err
	}
	newCfg := m.store.Get()

	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil || !conn {
		return nil
	}

	timeout := time.Duration(newCfg.CommandTimeoutMs) * time.Millisecond
	_, err := m.transactLocked(ctx, protocol.BuildSetReverse(newCfg.Reverse), protocol.CmdSetReverse, transactOpts{
		altIdx:     -999,
		timeout:    timeout,
		maxRetries: 1,
	})

	if oldCfg.SoftwareReverse != newCfg.SoftwareReverse && !moving {
		newRaw := toRawPos(curLogical, newCfg)
		if newRaw >= 0 && newRaw <= newCfg.MaxStep {
			m.stateMu.Lock()
			m.suppressPosFrames = 4
			m.rawPosition = newRaw
			m.rawTargetPosition = newRaw
			m.stateMu.Unlock()

			_, _ = m.transactLocked(ctx, protocol.BuildSyncPosition(newRaw), protocol.CmdSyncPosition, transactOpts{
				altIdx: -999,
				matchPred: func(pf protocol.ParsedFrame) bool {
					return pf.Idx == protocol.CmdGetPosition && pf.HasPosition && pf.Position == newRaw
				},
				timeout:       timeout,
				maxRetries:    1,
				optionalReply: true,
			})
			m.flushPositionPipelineLocked(ctx)

			m.stateMu.Lock()
			m.rawPosition = newRaw
			m.rawTargetPosition = newRaw
			m.suppressPosFrames = 0
			m.stateMu.Unlock()
		}
	}
	return err
}

func (m *Manager) SetReverse(ctx context.Context, reverse bool) error {
	return m.SetDirectionMode(ctx, reverse, false)
}

// SetMaxStep updates the driver soft limit MaxStep (and MaxIncrement).
// Crucially, when SoftwareReverse is active (raw = MaxStep - logical) or current logical position
// exceeds the new MaxStep, it automatically syncs the MCU's internal step counter (cmd_id:11)
// without moving the motor so the displayed position stays preserved and valid within [0, newMaxStep].
func (m *Manager) SetMaxStep(ctx context.Context, newMaxStep int) error {
	if newMaxStep < 1000 || newMaxStep > 2000000 {
		return fmt.Errorf("%w: max_step %d outside [1000, 2000000]", ErrInvalidValue, newMaxStep)
	}

	oldCfg := m.store.Get()
	m.stateMu.RLock()
	curLogical := toLogicalPos(m.rawPosition, oldCfg)
	conn := m.connected
	moving := m.isMoving
	m.stateMu.RUnlock()

	newLogical := curLogical
	if newLogical < 0 {
		newLogical = 0
	} else if newLogical > newMaxStep {
		newLogical = newMaxStep
	}

	if err := m.store.Update(func(c *config.Config) {
		c.MaxStep = newMaxStep
		c.MaxIncrement = newMaxStep
	}); err != nil {
		return err
	}
	newCfg := m.store.Get()
	newRaw := toRawPos(newLogical, newCfg)

	m.ioMu.Lock()
	defer m.ioMu.Unlock()

	m.stateMu.RLock()
	curRaw := m.rawPosition
	m.stateMu.RUnlock()

	if m.port == nil || !conn || moving || newRaw == curRaw {
		return nil
	}

	timeout := time.Duration(newCfg.CommandTimeoutMs) * time.Millisecond
	m.stateMu.Lock()
	m.suppressPosFrames = 4
	m.rawPosition = newRaw
	m.rawTargetPosition = newRaw
	m.stateMu.Unlock()

	_, _ = m.transactLocked(ctx, protocol.BuildSyncPosition(newRaw), protocol.CmdSyncPosition, transactOpts{
		altIdx: -999,
		matchPred: func(pf protocol.ParsedFrame) bool {
			return pf.Idx == protocol.CmdGetPosition && pf.HasPosition && pf.Position == newRaw
		},
		timeout:       timeout,
		maxRetries:    1,
		optionalReply: true,
	})
	m.flushPositionPipelineLocked(ctx)

	m.stateMu.Lock()
	m.rawPosition = newRaw
	m.rawTargetPosition = newRaw
	m.suppressPosFrames = 0
	m.hasTempCompRef = false
	m.stateMu.Unlock()
	return nil
}

func (m *Manager) SetSpeed(ctx context.Context, speed int) error {
	if err := m.store.Update(func(c *config.Config) { c.Speed = speed }); err != nil {
		return err
	}
	cfg := m.store.Get()
	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil {
		return nil
	}
	_, err := m.transactLocked(ctx, protocol.BuildSetSpeed(cfg.Speed), protocol.CmdSetSpeed, transactOpts{
		altIdx:     -999,
		timeout:    time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries: 1,
	})
	return err
}

func (m *Manager) SetHoldSettings(ctx context.Context, holdForce bool, ihold, irun, pdnMode int) error {
	if err := m.store.Update(func(c *config.Config) {
		c.HoldForceEnabled = holdForce
		c.HoldCurrentIHold = ihold
		c.HoldCurrentIRun = irun
		c.PdnMode = pdnMode
	}); err != nil {
		return err
	}
	cfg := m.store.Get()

	m.ioMu.Lock()
	defer m.ioMu.Unlock()
	if m.port == nil {
		return nil
	}

	m.stateMu.RLock()
	v := m.voltageV
	has12V := m.has12VPower
	m.stateMu.RUnlock()

	if !has12V {
		m.stateMu.Lock()
		m.appendLogLocked("WARN", fmt.Sprintf("Hold settings saved (requires >11.5V 12V power; current=%.1fV)", v), "")
		m.stateMu.Unlock()
		return nil
	}
	m.applyHoldPolicyLocked(ctx, cfg, v, has12V)
	return nil
}

func (m *Manager) SetTempComp(enabled bool) error {
	if err := m.store.Update(func(c *config.Config) { c.TempCompEnabled = enabled }); err != nil {
		return err
	}
	m.stateMu.Lock()
	m.hasTempCompRef = false
	m.stateMu.Unlock()
	return nil
}

func (m *Manager) ClearLogs() {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.ringLogs = nil
}

func (m *Manager) Snapshot() StateSnapshot {
	cfg := m.store.Get()
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()

	effTemp, effValid := m.rawActiveTempLocked()
	logs := make([]FrameLogEntry, len(m.ringLogs))
	copy(logs, m.ringLogs)

	return StateSnapshot{
		Connected:            m.connected,
		Connecting:           m.connecting,
		Reconnecting:         m.reconnecting,
		ActivePort:           m.activePort,
		LastError:            m.lastError,
		DeviceID:             m.deviceID,
		FirmwareVersion:      m.firmwareVersion,
		BoardVersion:         m.boardVersion,
		Position:             toLogicalPos(m.rawPosition, cfg),
		RawPosition:          m.rawPosition,
		TargetPosition:       toLogicalPos(m.rawTargetPosition, cfg),
		IsMoving:             m.isMoving,
		MaxStep:              cfg.MaxStep,
		MaxIncrement:         cfg.MaxIncrement,
		StepSizeMicrons:      cfg.StepSizeMicrons,
		Reverse:              cfg.Reverse,
		SoftwareReverse:      cfg.SoftwareReverse,
		Speed:                cfg.Speed,
		HoldForceEnabled:     cfg.HoldForceEnabled,
		HoldApplied:          m.holdApplied,
		HoldCurrentIHold:     cfg.HoldCurrentIHold,
		HoldCurrentIRun:      cfg.HoldCurrentIRun,
		PdnMode:              cfg.PdnMode,
		HasTelemetry:         m.hasTelemetry,
		ExternalProbePresent: m.externalProbePresent,
		ExternalTempC:        math.Round(m.externalTempC*100) / 100,
		ChipTempC:            math.Round(m.chipTempC*100) / 100,
		EffectiveTempC:       math.Round(effTemp*100) / 100,
		EffectiveTempValid:   effValid,
		TemperatureSource:    cfg.TemperatureSource,
		VoltageV:             math.Round(m.voltageV*10) / 10,
		VoltageIsRawADC:      m.voltageIsRawADC,
		RawVoltageADC:        m.rawVoltageADC,
		Has12VPower:          m.has12VPower,
		StallGuard:           m.stallGuard,
		TempCompEnabled:      cfg.TempCompEnabled,
		TempCompStepsPerDegC: cfg.TempCompStepsPerDegC,
		TempCompThresholdC:   cfg.TempCompThresholdDegC,
		LastUpdatedUTC:       m.lastUpdatedUTC,
		Stats:                m.stats,
		RecentLogs:           logs,
	}
}

func (m *Manager) appendLogLocked(dir, payload, note string) {
	m.logSeq++
	entry := FrameLogEntry{
		Seq:       m.logSeq,
		Timestamp: time.Now().Format("15:04:05.000"),
		Direction: dir,
		Payload:   payload,
		Note:      note,
	}
	if len(m.ringLogs) >= MaxRingLogEntries {
		copy(m.ringLogs, m.ringLogs[1:])
		m.ringLogs[len(m.ringLogs)-1] = entry
	} else {
		m.ringLogs = append(m.ringLogs, entry)
	}
}

func (m *Manager) supervisorLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.supervisorStep()
		}
	}
}

func (m *Manager) supervisorStep() {
	cfg := m.store.Get()
	m.stateMu.RLock()
	connected := m.connected
	reconnecting := m.reconnecting
	desired := m.desiredConnect
	moving := m.isMoving
	movePoll := m.movePollInterval
	idlePos := m.idlePosInterval
	idleTel := m.idleTelInterval
	reconnWait := m.reconnectInterval
	lastPosPoll := m.lastPositionPoll
	nextTel := m.nextTelemetryAllowed
	holdPending := m.holdPending12V
	m.stateMu.RUnlock()

	if reconnecting && desired && cfg.AutoReconnect {
		if !m.ioMu.TryLock() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		err := m.connectLocked(ctx, true)
		cancel()
		m.ioMu.Unlock()
		if err != nil {
			select {
			case <-m.stopCh:
			case <-time.After(reconnWait):
			}
		}
		return
	}

	if !connected {
		return
	}

	now := time.Now()
	posCadence := idlePos
	if moving {
		posCadence = movePoll
	}
	needTel := !moving && now.After(nextTel)
	needPos := now.Sub(lastPosPoll) >= posCadence
	if !needPos && !needTel {
		return
	}

	if !m.ioMu.TryLock() {
		return
	}
	defer m.ioMu.Unlock()

	if m.port == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Alternate cmd_id:4 (Telemetry) and cmd_id:5 (Position) on separate idle ticks.
	// Note: even if a 3-deep FIFO returns an idx:5 frame in response to cmd_id:4 (absorbed!),
	// telemetry will arrive cleanly 3 position ticks later and be absorbed automatically!
	if needTel && !moving {
		m.stateMu.Lock()
		m.nextTelemetryAllowed = time.Now().Add(idleTel)
		m.stateMu.Unlock()

		// Send telemetry query without pipeline-flushing so idle polling stays quiet (1 packet per tick)
		m.stateMu.Lock()
		m.stats.TxFrames++
		m.appendLogLocked("TX", protocol.BuildGetTelemetry(), "")
		m.stateMu.Unlock()

		if _, werr := m.port.Write([]byte(protocol.BuildGetTelemetry())); werr != nil {
			m.lastIoDoneAt = time.Now()
			if isFatalPortError(werr) {
				m.handlePossibleLinkFaultLocked(werr)
			}
			return
		}
		m.drainIncomingPollFramesLocked(180 * time.Millisecond)
		m.lastIoDoneAt = time.Now()

		m.stateMu.RLock()
		hasTel := m.hasTelemetry
		v := m.voltageV
		has12V := m.has12VPower
		m.stateMu.RUnlock()
		if holdPending && hasTel {
			m.applyHoldPolicyLocked(ctx, cfg, v, has12V)
		}
		m.evaluateTempCompLocked(ctx, cfg)
		return
	}

	// Poll Position (cmd_id: 5)
	_, err := m.transactLocked(ctx, protocol.BuildGetPosition(), protocol.CmdGetPosition, transactOpts{
		altIdx:        -999,
		timeout:       time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries:    0,
		optionalReply: true,
	})
	m.stateMu.Lock()
	m.lastPositionPoll = time.Now()
	rxBefore := m.stats.RxFrames
	m.stateMu.Unlock()
	_ = rxBefore

	if err != nil {
		if isFatalPortError(err) {
			m.handlePossibleLinkFaultLocked(err)
			return
		}
		// Only count a miss if NO valid frame at all (such as an absorbed idx:4 or idx:6) arrived!
		// On a 3-deep FIFO, 1 out of 4 position polls pops the earlier idx:4 telemetry frame — that is HEALTHY, NOT a miss!
		m.stateMu.Lock()
		if time.Since(m.lastUpdatedUTC) > time.Duration(cfg.CommandTimeoutMs)*time.Millisecond {
			m.consecutivePosMisses++
		} else {
			m.consecutivePosMisses = 0
		}
		misses := m.consecutivePosMisses
		m.stateMu.Unlock()
		if misses >= 4 {
			m.handlePossibleLinkFaultLocked(err)
		}
		return
	}

	m.stateMu.Lock()
	m.consecutivePosMisses = 0
	if m.isMoving && time.Since(m.lastMoveProgress) > motionStallTimeout {
		m.isMoving = false
		m.rawTargetPosition = m.rawPosition
		m.appendLogLocked("WARN", "Motion stall timeout; cleared moving flag", "")
	}
	m.stateMu.Unlock()
}

func (m *Manager) drainIncomingPollFramesLocked(wait time.Duration) {
	if m.port == nil {
		return
	}
	deadline := time.Now().Add(wait)
	_ = m.port.SetReadDeadline(deadline)
	var buf [128]byte
	for time.Now().Before(deadline) {
		n, err := m.port.Read(buf[:])
		if n > 0 {
			frames := m.framer.Feed(buf[:n])
			m.syncFramerStats()
			for _, raw := range frames {
				pf, perr := protocol.ParseFrame(raw)
				if perr != nil {
					continue
				}
				if pf.Idx == protocol.CmdGetTelemetry {
					m.applyMatchingFrame(pf)
				} else {
					m.absorbSideEffectFrame(pf, "idle-poll")
				}
			}
			// Extend briefly (25ms) in case a second frame was in the same burst, else finish promptly
			short := time.Now().Add(25 * time.Millisecond)
			if short.Before(deadline) {
				deadline = short
				_ = m.port.SetReadDeadline(deadline)
			}
		}
		if err != nil {
			break
		}
	}
}

func (m *Manager) evaluateTempCompLocked(ctx context.Context, cfg config.Config) {
	if !cfg.TempCompEnabled || cfg.TempCompStepsPerDegC == 0 {
		return
	}
	m.stateMu.Lock()
	if m.isMoving {
		m.stateMu.Unlock()
		return
	}
	curTemp, ok := m.rawActiveTempLocked()
	if !ok {
		m.stateMu.Unlock()
		return
	}
	if !m.hasTempCompRef {
		m.tempCompRefC = curTemp
		m.hasTempCompRef = true
		m.stateMu.Unlock()
		return
	}
	diff := curTemp - m.tempCompRefC
	if math.Abs(diff) < cfg.TempCompThresholdDegC || math.Abs(diff) > 50 {
		m.stateMu.Unlock()
		return
	}
	deltaSteps := int(math.Round(diff * cfg.TempCompStepsPerDegC))
	if deltaSteps == 0 {
		m.stateMu.Unlock()
		return
	}
	curLogical := toLogicalPos(m.rawPosition, cfg)
	logicalTarget := curLogical + deltaSteps
	if logicalTarget < 0 {
		logicalTarget = 0
	} else if logicalTarget > cfg.MaxStep {
		logicalTarget = cfg.MaxStep
	}
	rawTarget := toRawPos(logicalTarget, cfg)
	if rawTarget == m.rawPosition {
		m.tempCompRefC = curTemp
		m.stateMu.Unlock()
		return
	}
	m.stateMu.Unlock()

	if _, err := m.transactLocked(ctx, protocol.BuildAbsoluteMove(rawTarget), protocol.CmdAbsoluteMove, transactOpts{
		altIdx:     -999,
		timeout:    time.Duration(cfg.CommandTimeoutMs) * time.Millisecond,
		maxRetries: 1,
	}); err == nil {
		m.stateMu.Lock()
		m.tempCompRefC = curTemp
		m.rawTargetPosition = rawTarget
		m.isMoving = true
		m.lastMoveProgress = time.Now().UTC()
		m.appendLogLocked("INFO", fmt.Sprintf("TempComp adjustment %+d steps -> %d (ΔT=%.2f°C)", deltaSteps, logicalTarget, diff), "")
		m.stateMu.Unlock()
	}
}

func (m *Manager) handlePossibleLinkFaultLocked(err error) {
	cfg := m.store.Get()
	if m.port != nil {
		_ = m.port.Close()
		m.port = nil
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.isMoving = false
	m.lastError = err.Error()
	if m.desiredConnect && cfg.AutoReconnect {
		m.connected = false
		m.reconnecting = true
		m.appendLogLocked("ERR", fmt.Sprintf("Serial link lost (%v); auto-reconnect armed", err), "")
	} else {
		m.connected = false
		m.reconnecting = false
		m.appendLogLocked("ERR", fmt.Sprintf("Serial link lost (%v)", err), "")
	}
}

func isFatalPortError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, serialport.ErrReadTimeout) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	return true
}
