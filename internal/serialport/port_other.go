//go:build !windows

package serialport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// NativeProvider enumerates POSIX /dev/ttyACM* and /dev/ttyUSB* ports (plus optional SIM port).
type NativeProvider struct {
	sim *SimDevice
}

func NewNativeProvider(sim *SimDevice) *NativeProvider {
	return &NativeProvider{sim: sim}
}

func (np *NativeProvider) ListPorts(targetVID, targetPID string) ([]PortInfo, error) {
	var list []PortInfo
	patterns := []string{"/dev/ttyACM*", "/dev/ttyUSB*"}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, devPath := range matches {
			base := filepath.Base(devPath)
			vid := readSysHex(filepath.Join("/sys/class/tty", base, "device/../idVendor"))
			pid := readSysHex(filepath.Join("/sys/class/tty", base, "device/../idProduct"))
			prod := readSysText(filepath.Join("/sys/class/tty", base, "device/../product"))
			fn := devPath
			if prod != "" {
				fn = fmt.Sprintf("%s (%s)", prod, devPath)
			}
			info := PortInfo{
				Name:         devPath,
				FriendlyName: fn,
				VID:          vid,
				PID:          pid,
				HardwareID:   fmt.Sprintf("USB:%s:%s", vid, pid),
			}
			info.IsQHYCandidate = MatchesQHY(info, targetVID, targetPID)
			list = append(list, info)
		}
	}

	if np.sim != nil {
		simPorts, _ := np.sim.ListPorts(targetVID, targetPID)
		for _, sp := range simPorts {
			sp.Name = "SIM"
			sp.FriendlyName = "Built-in Q-Focuser Simulator (SIM)"
			list = append(list, sp)
		}
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].IsQHYCandidate != list[j].IsQHYCandidate {
			return list[i].IsQHYCandidate
		}
		return list[i].Name < list[j].Name
	})
	return list, nil
}

func readSysText(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readSysHex(p string) string {
	return strings.ToUpper(readSysText(p))
}

func (np *NativeProvider) Open(name string, opts OpenOptions) (Port, error) {
	trimmed := strings.TrimSpace(name)
	if np.sim != nil && strings.EqualFold(trimmed, "SIM") {
		return np.sim.Open("SIM", opts)
	}
	fd, err := syscall.Open(trimmed, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0666)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", trimmed, err)
	}
	if err := configureTermios(fd, opts); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	return &posixPort{fd: fd, name: trimmed}, nil
}

func configureTermios(fd int, opts OpenOptions) error {
	var t syscall.Termios
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), syscall.TCGETS, uintptr(unsafe.Pointer(&t)), 0, 0, 0); errno != 0 {
		return errno
	}
	t.Iflag = syscall.IGNPAR
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag = syscall.CS8 | syscall.CREAD | syscall.CLOCAL | syscall.B9600
	t.Ispeed = syscall.B9600
	t.Ospeed = syscall.B9600
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), syscall.TCSETS, uintptr(unsafe.Pointer(&t)), 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}

type posixPort struct {
	mu       sync.Mutex
	fd       int
	name     string
	closed   bool
	deadline time.Time
}

func (p *posixPort) Name() string { return p.name }

func (p *posixPort) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deadline = t
	return nil
}

func (p *posixPort) PurgeRx() error {
	var tmp [256]byte
	for {
		n, err := syscall.Read(p.fd, tmp[:])
		if n <= 0 || err != nil {
			break
		}
	}
	return nil
}

func (p *posixPort) Read(b []byte) (int, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, ErrPortClosed
		}
		fd := p.fd
		dl := p.deadline
		p.mu.Unlock()

		n, err := syscall.Read(fd, b)
		if n > 0 {
			return n, nil
		}
		if err != nil && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EWOULDBLOCK) {
			return 0, err
		}
		if !dl.IsZero() && time.Now().After(dl) {
			return 0, ErrReadTimeout
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *posixPort) Write(b []byte) (int, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrPortClosed
	}
	fd := p.fd
	p.mu.Unlock()

	total := 0
	deadline := time.Now().Add(2 * time.Second)
	for total < len(b) {
		n, err := syscall.Write(fd, b[total:])
		if n > 0 {
			total += n
			continue
		}
		if err != nil && (errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK)) {
			if time.Now().After(deadline) {
				return total, errors.New("serial write EAGAIN timeout")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (p *posixPort) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	fd := p.fd
	p.mu.Unlock()
	return syscall.Close(fd)
}
