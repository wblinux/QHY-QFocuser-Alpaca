//go:build windows

package serialport

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")
	modadvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modsetupapi = syscall.NewLazyDLL("setupapi.dll")

	procGetCommState                      = modkernel32.NewProc("GetCommState")
	procSetCommState                      = modkernel32.NewProc("SetCommState")
	procSetCommTimeouts                   = modkernel32.NewProc("SetCommTimeouts")
	procSetupComm                         = modkernel32.NewProc("SetupComm")
	procPurgeComm                         = modkernel32.NewProc("PurgeComm")
	procEscapeCommFunction                = modkernel32.NewProc("EscapeCommFunction")
	procRegEnumValueW                     = modadvapi32.NewProc("RegEnumValueW")
	procSetupDiGetClassDevsW              = modsetupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInfo             = modsetupapi.NewProc("SetupDiEnumDeviceInfo")
	procSetupDiGetDeviceRegistryPropertyW = modsetupapi.NewProc("SetupDiGetDeviceRegistryPropertyW")
	procSetupDiOpenDevRegKey              = modsetupapi.NewProc("SetupDiOpenDevRegKey")
	procSetupDiDestroyDeviceInfoList      = modsetupapi.NewProc("SetupDiDestroyDeviceInfoList")
)

const (
	purgeTxAbort = 0x0001
	purgeRxAbort = 0x0002
	purgeTxClear = 0x0004
	purgeRxClear = 0x0008

	clrRTS = 4
	setRTS = 3
	clrDTR = 6
	setDTR = 5

	digcfPresent    = 0x00000002
	digcfAllClasses = 0x00000004

	spdrpHardwareID   = 0x00000001
	spdrpFriendlyName = 0x0000000C

	dicsFlagGlobal = 0x00000001
	diregDev       = 0x00000001
)

type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

type spDevInfoData struct {
	CbSize    uint32
	ClassGuid syscall.GUID
	DevInst   uint32
	Reserved  uintptr
}

var vidPidRe = regexp.MustCompile(`(?i)VID_([0-9A-F]{4}).*PID_([0-9A-F]{4})`)

// NativeProvider accesses real Windows COM ports via Win32 APIs and optionally exposes
// an embedded simulator port ("SIM") when sim != nil.
type NativeProvider struct {
	sim *SimDevice
}

func NewNativeProvider(sim *SimDevice) *NativeProvider {
	return &NativeProvider{sim: sim}
}

func (np *NativeProvider) ListPorts(targetVID, targetPID string) ([]PortInfo, error) {
	byName := map[string]PortInfo{}

	// 1. Enumerate HKLM\HARDWARE\DEVICEMAP\SERIALCOMM for all live COM ports
	for _, portName := range enumSerialCommRegistry() {
		upper := strings.ToUpper(strings.TrimSpace(portName))
		if upper == "" {
			continue
		}
		byName[upper] = PortInfo{
			Name:         upper,
			FriendlyName: upper,
		}
	}

	// 2. Enrich with SetupAPI FriendlyName + USB VID/PID HardwareID
	enrichWithSetupAPI(byName)

	var list []PortInfo
	for _, info := range byName {
		info.IsQHYCandidate = MatchesQHY(info, targetVID, targetPID)
		list = append(list, info)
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

func (np *NativeProvider) Open(name string, opts OpenOptions) (Port, error) {
	trimmed := strings.TrimSpace(name)
	if np.sim != nil && strings.EqualFold(trimmed, "SIM") {
		return np.sim.Open("SIM", opts)
	}
	if trimmed == "" {
		return nil, errors.New("empty COM port name")
	}

	winPath := trimmed
	if !strings.HasPrefix(winPath, `\\.\`) {
		winPath = `\\.\` + strings.ToUpper(trimmed)
	}
	pathPtr, err := syscall.UTF16PtrFromString(winPath)
	if err != nil {
		return nil, err
	}

	h, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", trimmed, err)
	}

	_, _, _ = procSetupComm.Call(uintptr(h), 4096, 4096)

	var state dcb
	state.DCBlength = uint32(unsafe.Sizeof(state))
	r1, _, e1 := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&state)))
	if r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("GetCommState %s: %v", trimmed, e1)
	}

	baud := opts.BaudRate
	if baud <= 0 {
		baud = 9600
	}
	state.BaudRate = uint32(baud)
	state.ByteSize = 8
	state.Parity = 0   // NOPARITY
	state.StopBits = 0 // ONESTOPBIT

	// Configure DCB Flags cleanly: fBinary=1, NO CTS/DSR/XON/XOFF flow control,
	// explicit DTR/RTS control BEFORE SetCommState so MCU never suffers DTR glitch reset!
	var flags uint32 = 0x0001 // fBinary = 1
	if opts.DTR {
		flags |= (1 << 4) // DTR_CONTROL_ENABLE
	}
	if opts.RTS {
		flags |= (1 << 12) // RTS_CONTROL_ENABLE
	}
	state.Flags = flags

	r1, _, e1 = procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&state)))
	if r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("SetCommState %s: %v", trimmed, e1)
	}

	if opts.DTR {
		_, _, _ = procEscapeCommFunction.Call(uintptr(h), setDTR)
	} else {
		_, _, _ = procEscapeCommFunction.Call(uintptr(h), clrDTR)
	}
	if opts.RTS {
		_, _, _ = procEscapeCommFunction.Call(uintptr(h), setRTS)
	} else {
		_, _, _ = procEscapeCommFunction.Call(uintptr(h), clrRTS)
	}

	// Short slice read timeout (25ms) so Go-side SetReadDeadline controls total deadline accurately
	timeouts := commTimeouts{
		ReadIntervalTimeout:         15,
		ReadTotalTimeoutMultiplier:  0,
		ReadTotalTimeoutConstant:    25,
		WriteTotalTimeoutMultiplier: 10,
		WriteTotalTimeoutConstant:   500,
	}
	r1, _, e1 = procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&timeouts)))
	if r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("SetCommTimeouts %s: %v", trimmed, e1)
	}

	_, _, _ = procPurgeComm.Call(uintptr(h), purgeRxClear|purgeRxAbort|purgeTxClear|purgeTxAbort)

	return &winPort{
		handle: h,
		name:   strings.ToUpper(trimmed),
	}, nil
}

type winPort struct {
	mu       sync.Mutex
	handle   syscall.Handle
	name     string
	closed   bool
	deadline time.Time
}

func (p *winPort) Name() string { return p.name }

func (p *winPort) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deadline = t
	return nil
}

func (p *winPort) PurgeRx() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrPortClosed
	}
	h := p.handle
	p.mu.Unlock()
	_, _, _ = procPurgeComm.Call(uintptr(h), purgeRxClear|purgeRxAbort)
	return nil
}

func (p *winPort) Read(b []byte) (int, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, ErrPortClosed
		}
		h := p.handle
		dl := p.deadline
		p.mu.Unlock()

		if !dl.IsZero() && time.Now().After(dl) {
			return 0, ErrReadTimeout
		}

		var done uint32
		err := syscall.ReadFile(h, b, &done, nil)
		if err != nil {
			return 0, err
		}
		if done > 0 {
			return int(done), nil
		}
		if !dl.IsZero() && time.Now().After(dl) {
			return 0, ErrReadTimeout
		}
	}
}

func (p *winPort) Write(b []byte) (int, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrPortClosed
	}
	h := p.handle
	p.mu.Unlock()

	total := 0
	for total < len(b) {
		var written uint32
		if err := syscall.WriteFile(h, b[total:], &written, nil); err != nil {
			return total, err
		}
		if written == 0 {
			return total, errors.New("serial write stalled (0 bytes written)")
		}
		total += int(written)
	}
	return total, nil
}

func (p *winPort) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	h := p.handle
	p.mu.Unlock()
	return syscall.CloseHandle(h)
}

func enumSerialCommRegistry() []string {
	subKey, err := syscall.UTF16PtrFromString(`HARDWARE\DEVICEMAP\SERIALCOMM`)
	if err != nil {
		return nil
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, subKey, 0, syscall.KEY_READ, &hKey); err != nil {
		return nil
	}
	defer syscall.RegCloseKey(hKey)

	var ports []string
	nameBuf := make([]uint16, 256)
	dataBuf := make([]uint16, 256)
	for idx := uint32(0); idx < 512; idx++ {
		nameLen := uint32(len(nameBuf))
		dataBytes := uint32(len(dataBuf) * 2)
		var valType uint32
		ret, _, _ := procRegEnumValueW.Call(
			uintptr(hKey),
			uintptr(idx),
			uintptr(unsafe.Pointer(&nameBuf[0])),
			uintptr(unsafe.Pointer(&nameLen)),
			0,
			uintptr(unsafe.Pointer(&valType)),
			uintptr(unsafe.Pointer(&dataBuf[0])),
			uintptr(unsafe.Pointer(&dataBytes)),
		)
		if ret != 0 {
			break
		}
		if valType == syscall.REG_SZ && dataBytes >= 2 {
			ports = append(ports, syscall.UTF16ToString(dataBuf[:dataBytes/2]))
		}
	}
	return ports
}

func enrichWithSetupAPI(byName map[string]PortInfo) {
	hDevInfo, _, _ := procSetupDiGetClassDevsW.Call(0, 0, 0, digcfPresent|digcfAllClasses)
	if hDevInfo == 0 || hDevInfo == ^uintptr(0) {
		return
	}
	defer procSetupDiDestroyDeviceInfoList.Call(hDevInfo)

	var devInfo spDevInfoData
	devInfo.CbSize = uint32(unsafe.Sizeof(devInfo))

	for i := uint32(0); i < 4096; i++ {
		r, _, _ := procSetupDiEnumDeviceInfo.Call(hDevInfo, uintptr(i), uintptr(unsafe.Pointer(&devInfo)))
		if r == 0 {
			break
		}
		portName := queryDevPortName(hDevInfo, &devInfo)
		if portName == "" || !strings.HasPrefix(strings.ToUpper(portName), "COM") {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(portName))
		friendly := queryDevPropertyString(hDevInfo, &devInfo, spdrpFriendlyName)
		hwid := queryDevPropertyString(hDevInfo, &devInfo, spdrpHardwareID)
		vid, pid := extractVIDPID(hwid)

		info := byName[upper]
		info.Name = upper
		if friendly != "" {
			info.FriendlyName = friendly
		} else if info.FriendlyName == "" {
			info.FriendlyName = upper
		}
		if hwid != "" {
			info.HardwareID = hwid
		}
		if vid != "" {
			info.VID = vid
			info.PID = pid
		}
		byName[upper] = info
	}
}

func queryDevPortName(hDevInfo uintptr, devInfo *spDevInfoData) string {
	hKey, _, _ := procSetupDiOpenDevRegKey.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devInfo)),
		dicsFlagGlobal,
		0,
		diregDev,
		syscall.KEY_READ,
	)
	if hKey == 0 || hKey == ^uintptr(0) {
		return ""
	}
	defer syscall.RegCloseKey(syscall.Handle(hKey))

	valName, _ := syscall.UTF16PtrFromString("PortName")
	buf := make([]uint16, 128)
	bufBytes := uint32(len(buf) * 2)
	var valType uint32
	if err := syscall.RegQueryValueEx(syscall.Handle(hKey), valName, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &bufBytes); err != nil {
		return ""
	}
	if bufBytes < 2 {
		return ""
	}
	return syscall.UTF16ToString(buf[:bufBytes/2])
}

func queryDevPropertyString(hDevInfo uintptr, devInfo *spDevInfoData, prop uint32) string {
	buf := make([]uint16, 512)
	var regType uint32
	var reqSize uint32
	r, _, _ := procSetupDiGetDeviceRegistryPropertyW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devInfo)),
		uintptr(prop),
		uintptr(unsafe.Pointer(&regType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&reqSize)),
	)
	if r == 0 || reqSize < 2 {
		return ""
	}
	n := int(reqSize / 2)
	if n > len(buf) {
		n = len(buf)
	}
	// REG_MULTI_SZ (HardwareID) contains NUL-separated strings; join non-empty entries
	var parts []string
	start := 0
	for i := 0; i < n; i++ {
		if buf[i] == 0 {
			if i > start {
				parts = append(parts, syscall.UTF16ToString(buf[start:i]))
			}
			start = i + 1
		}
	}
	if start < n {
		parts = append(parts, syscall.UTF16ToString(buf[start:n]))
	}
	return strings.Join(parts, "; ")
}

func extractVIDPID(s string) (string, string) {
	m := vidPidRe.FindStringSubmatch(s)
	if len(m) == 3 {
		return strings.ToUpper(m[1]), strings.ToUpper(m[2])
	}
	return "", ""
}
