//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")

	procAttachConsole    = modKernel32.NewProc("AttachConsole")
	procCreateMutexW     = modKernel32.NewProc("CreateMutexW")
	procCreateActCtxW    = modKernel32.NewProc("CreateActCtxW")
	procActivateActCtx   = modKernel32.NewProc("ActivateActCtx")
	procGetSystemDirW    = modKernel32.NewProc("GetSystemDirectoryW")
	procRegCreateKeyExW  = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = modAdvapi32.NewProc("RegDeleteValueW")
)

const (
	attachParentProcess = ^uintptr(0) // (DWORD)-1
	errorAlreadyExists  = syscall.Errno(183)
	keyWrite            = 0x20006
	autostartRegPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValueName  = "QHYQFocuserAlpaca"

	actctxFlagProcessorArchValid = 0x001
	actctxFlagAssemblyDirValid   = 0x004
	actctxFlagResourceNameValid  = 0x008
	actctxFlagSetProcessDefault  = 0x010
	processorArchitectureAMD64   = 9
)

type actCtxW struct {
	CbSize                 uint32
	DwFlags                uint32
	LpSource               *uint16
	WProcessorArchitecture uint16
	WLangID                uint16
	LpAssemblyDirectory    *uint16
	LpResourceName         uintptr
	LpApplicationName      *uint16
	HModule                uintptr
}

// EnableVisualStyles activates Microsoft.Windows.Common-Controls v6 via shell32.dll resource #124
// so native Win32 buttons, comboboxes, checkboxes, and inputs render with modern Windows 10/11 styling.
func EnableVisualStyles() {
	sysDirBuf := make([]uint16, 260)
	n, _, _ := procGetSystemDirW.Call(uintptr(unsafe.Pointer(&sysDirBuf[0])), uintptr(len(sysDirBuf)))
	if n == 0 {
		return
	}
	src, _ := syscall.UTF16PtrFromString("shell32.dll")
	ctx := actCtxW{
		CbSize:                 uint32(unsafe.Sizeof(actCtxW{})),
		DwFlags:                actctxFlagProcessorArchValid | actctxFlagAssemblyDirValid | actctxFlagResourceNameValid | actctxFlagSetProcessDefault,
		LpSource:               src,
		WProcessorArchitecture: processorArchitectureAMD64,
		LpAssemblyDirectory:    &sysDirBuf[0],
		LpResourceName:         uintptr(124),
	}
	hActCtx, _, _ := procCreateActCtxW.Call(uintptr(unsafe.Pointer(&ctx)))
	if hActCtx != 0 && hActCtx != ^uintptr(0) {
		var cookie uintptr
		_, _, _ = procActivateActCtx.Call(hActCtx, uintptr(unsafe.Pointer(&cookie)))
	}
}

// AttachParentConsole attaches stdout/stderr when a -H=windowsgui binary is run from cmd/PowerShell.
func AttachParentConsole() {
	r, _, _ := procAttachConsole.Call(attachParentProcess)
	if r == 0 {
		return
	}
	if conOut, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = conOut
		os.Stderr = conOut
	}
}

// AcquireSingleInstance acquires a named Win32 mutex for the given HTTP port.
// Returns (releaseFunc, alreadyRunning).
func AcquireSingleInstance(port int) (func(), bool) {
	name, err := syscall.UTF16PtrFromString(fmt.Sprintf(`Local\QHYQFocuserAlpaca_Port_%d`, port))
	if err != nil {
		return func() {}, false
	}
	h, _, lastErr := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return func() {}, false
	}
	if errors.Is(lastErr, errorAlreadyExists) {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return func() {}, true
	}
	return func() {
		_ = syscall.CloseHandle(syscall.Handle(h))
	}, false
}

// FocusExistingWindow finds a running QHY Q-Focuser main window and asks it to restore & come to foreground.
func FocusExistingWindow() bool {
	cls, err := syscall.UTF16PtrFromString(mainWindowClassName)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	if hwnd == 0 {
		return false
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmAppShowWindow, 0, 0)
	return true
}

// TerminateLegacyProcesses terminates any older background QHY-QFocuser-Alpaca.exe tray process
// (excluding the current process) so the new Native Windows Desktop client can cleanly bind COM & HTTP ports.
func TerminateLegacyProcesses() int {
	selfPID := uint32(os.Getpid())
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(snap)

	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return 0
	}

	killed := 0
	for {
		pid := pe.ProcessID
		exeName := strings.ToLower(syscall.UTF16ToString(pe.ExeFile[:]))
		if pid != selfPID && (exeName == "qhy-qfocuser-alpaca.exe" || strings.HasPrefix(exeName, "qhy-qfocuser-desktop")) {
			if hProc, oerr := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, pid); oerr == nil {
				if terr := syscall.TerminateProcess(hProc, 0); terr == nil {
					killed++
				}
				_ = syscall.CloseHandle(hProc)
			}
		}
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return killed
}

// WindowsAutostart manages current-user logon autostart (HKCU\...\Run, zero admin privileges).
type WindowsAutostart struct {
	ExtraArgs []string
}

func NewAutostartController(extraArgs ...string) *WindowsAutostart {
	return &WindowsAutostart{ExtraArgs: extraArgs}
}

func (a *WindowsAutostart) Supported() bool { return true }

func (a *WindowsAutostart) IsEnabled() bool {
	subKey, _ := syscall.UTF16PtrFromString(autostartRegPath)
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subKey, 0, syscall.KEY_READ, &hKey); err != nil {
		return false
	}
	defer syscall.RegCloseKey(hKey)

	valName, _ := syscall.UTF16PtrFromString(autostartValueName)
	var valType uint32
	var bufLen uint32
	err := syscall.RegQueryValueEx(hKey, valName, nil, &valType, nil, &bufLen)
	return err == nil && bufLen > 2
}

func (a *WindowsAutostart) SetEnabled(enable bool) error {
	subKey, err := syscall.UTF16PtrFromString(autostartRegPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	var disp uint32
	ret, _, e1 := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(subKey)),
		0,
		0,
		0,
		keyWrite|syscall.KEY_READ,
		0,
		uintptr(unsafe.Pointer(&hKey)),
		uintptr(unsafe.Pointer(&disp)),
	)
	if ret != 0 {
		return fmt.Errorf("RegCreateKeyExW failed: %v", e1)
	}
	defer syscall.RegCloseKey(hKey)

	valName, _ := syscall.UTF16PtrFromString(autostartValueName)
	if !enable {
		r, _, _ := procRegDeleteValueW.Call(uintptr(hKey), uintptr(unsafe.Pointer(valName)))
		if r != 0 && r != 2 {
			return fmt.Errorf("RegDeleteValueW returned %d", r)
		}
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmdParts := []string{fmt.Sprintf(`"%s"`, exe), "--autostart-launch"}
	cmdParts = append(cmdParts, a.ExtraArgs...)
	cmdLine := strings.Join(cmdParts, " ")
	utf16Val, err := syscall.UTF16FromString(cmdLine)
	if err != nil {
		return err
	}

	r, _, e2 := procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valName)),
		0,
		syscall.REG_SZ,
		uintptr(unsafe.Pointer(&utf16Val[0])),
		uintptr(len(utf16Val)*2),
	)
	if r != 0 {
		return fmt.Errorf("RegSetValueExW failed (%d): %v", r, e2)
	}
	return nil
}
