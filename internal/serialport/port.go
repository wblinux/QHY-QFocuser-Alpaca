package serialport

import (
	"errors"
	"io"
	"strings"
	"time"
)

var (
	ErrPortClosed  = errors.New("serial port closed")
	ErrReadTimeout = errors.New("serial read timeout")
)

// PortInfo describes an enumerated serial port on the host.
type PortInfo struct {
	Name          string `json:"name"`           // e.g. "COM16" or "/dev/ttyACM0"
	FriendlyName  string `json:"friendly_name"`  // e.g. "GD32 Virtual COM Port (COM16)"
	VID           string `json:"vid"`            // uppercase 4-hex e.g. "28E9"
	PID           string `json:"pid"`            // uppercase 4-hex e.g. "018A"
	HardwareID    string `json:"hardware_id"`    // raw USB\VID_28E9&PID_018A...
	IsQHYCandidate bool  `json:"is_qhy_candidate"`
	IsSimulated   bool   `json:"is_simulated"`
}

// OpenOptions configures low-level serial line parameters without triggering unwanted MCU resets.
type OpenOptions struct {
	BaudRate int
	DTR      bool
	RTS      bool
}

// Port abstracts a serial byte stream with deadline-bounded reads and RX buffer purge.
type Port interface {
	io.ReadWriteCloser
	Name() string
	SetReadDeadline(t time.Time) error
	PurgeRx() error
}

// Provider enumerates and opens serial ports (production OS implementation or test mock).
type Provider interface {
	ListPorts(targetVID, targetPID string) ([]PortInfo, error)
	Open(name string, opts OpenOptions) (Port, error)
}

// MatchesQHY checks whether a port's VID/PID or description matches QHY Q-Focuser (GD32 CDC-ACM).
func MatchesQHY(p PortInfo, targetVID, targetPID string) bool {
	vid := strings.ToUpper(strings.TrimSpace(p.VID))
	pid := strings.ToUpper(strings.TrimSpace(p.PID))
	tv := strings.ToUpper(strings.TrimSpace(targetVID))
	tp := strings.ToUpper(strings.TrimSpace(targetPID))
	if tv != "" && tp != "" && vid == tv && pid == tp {
		return true
	}
	fn := strings.ToUpper(p.FriendlyName + " " + p.HardwareID)
	if strings.Contains(fn, "QFOCUSER") || strings.Contains(fn, "Q-FOCUSER") || strings.Contains(fn, "GD32 VIRTUAL COM") {
		return true
	}
	return false
}
