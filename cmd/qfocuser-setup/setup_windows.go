//go:build windows

package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"qfocuser-alpaca/internal/alpaca"
	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/platform"
)

const (
	setupWndClass       = "QHYQFocuserSetupWizardWnd"
	appExeFileName      = "QHY-QFocuser-Desktop.exe"
	uninstallExeName    = "Uninstall.exe"
	shortcutDisplayName = "QHY Q-Focuser 电调控制台.lnk"
	uninstShortcutName  = "卸载 QHY Q-Focuser.lnk"
	startMenuFolderName = "QHY Q-Focuser"

	regAppKeyPath       = `Software\QHYQFocuserAlpaca`
	regUninstallKeyPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\QHYQFocuserAlpaca`
	regRunKeyPath       = `Software\Microsoft\Windows\CurrentVersion\Run`
	regRunValueName     = "QHYQFocuserAlpaca"

	csidlPrograms         = 0x0002
	csidlDesktopDirectory = 0x0010
	clsctxInprocServer    = 0x1
	coinitApartment       = 0x2
	processQueryLimited   = 0x1000
	createNoWindow        = 0x08000000

	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSetFont        = 0x0030
	wmSetIcon        = 0x0080
	wmCommand        = 0x0111
	wmCtlColorStatic = 0x0138
	wmCtlColorBtn    = 0x0135
	wmAppStepStatus  = 0x8000 + 10
	wmAppFinished    = 0x8000 + 11

	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsClipChildren = 0x02000000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsTabStop      = 0x00010000
	wsExClientEdge = 0x00000200
	esAutoHScroll  = 0x0080

	bsPushButton   = 0x00000000
	bsAutoCheckBox = 0x00000003
	bsGroupBox     = 0x00000007
	bmGetCheck     = 0x00F0
	bmSetCheck     = 0x00F1
	bstChecked     = 1

	swShow        = 5
	smCxScreen    = 0
	smCyScreen    = 1
	logPixelsX    = 88
	idcArrow      = 32512
	srcCopy       = 0x00CC0020
	transparentBk = 1
	dtSingleLine  = 0x0020
	dtVCenter     = 0x0004
	dtEndEllipsis = 0x8000

	idEdInstallDir = 301
	idChkDesktop   = 302
	idChkStartMenu = 303
	idChkAutostart = 304
	idChkLaunchNow = 305
	idChkKeepCfg   = 306
	idBtnPrimary   = 310
	idBtnCancel    = 311
	idBtnSetupLang = 312
)

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modOle32    = syscall.NewLazyDLL("ole32.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = modUser32.NewProc("SetProcessDPIAware")
	procRegisterClassExW              = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW               = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW                = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow                 = modUser32.NewProc("DestroyWindow")
	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procUpdateWindow                  = modUser32.NewProc("UpdateWindow")
	procGetMessageW                   = modUser32.NewProc("GetMessageW")
	procIsDialogMessageW              = modUser32.NewProc("IsDialogMessageW")
	procTranslateMessage              = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW              = modUser32.NewProc("DispatchMessageW")
	procPostMessageW                  = modUser32.NewProc("PostMessageW")
	procSendMessageW                  = modUser32.NewProc("SendMessageW")
	procPostQuitMessage               = modUser32.NewProc("PostQuitMessage")
	procSetWindowTextW                = modUser32.NewProc("SetWindowTextW")
	procGetWindowTextW                = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW          = modUser32.NewProc("GetWindowTextLengthW")
	procEnableWindow                  = modUser32.NewProc("EnableWindow")
	procBeginPaint                    = modUser32.NewProc("BeginPaint")
	procEndPaint                      = modUser32.NewProc("EndPaint")
	procInvalidateRect                = modUser32.NewProc("InvalidateRect")
	procGetClientRect                 = modUser32.NewProc("GetClientRect")
	procAdjustWindowRectEx            = modUser32.NewProc("AdjustWindowRectEx")
	procGetSystemMetrics              = modUser32.NewProc("GetSystemMetrics")
	procFillRect                      = modUser32.NewProc("FillRect")
	procDrawTextW                     = modUser32.NewProc("DrawTextW")
	procLoadCursorW                   = modUser32.NewProc("LoadCursorW")
	procLoadIconW                     = modUser32.NewProc("LoadIconW")
	procSetForegroundWindow           = modUser32.NewProc("SetForegroundWindow")
	procGetDC                         = modUser32.NewProc("GetDC")
	procReleaseDC                     = modUser32.NewProc("ReleaseDC")

	procCreateFontW            = modGdi32.NewProc("CreateFontW")
	procCreateSolidBrush       = modGdi32.NewProc("CreateSolidBrush")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procSetBkMode              = modGdi32.NewProc("SetBkMode")
	procSetBkColor             = modGdi32.NewProc("SetBkColor")
	procSetTextColor           = modGdi32.NewProc("SetTextColor")
	procGetDeviceCaps          = modGdi32.NewProc("GetDeviceCaps")
	procCreateDIBSection       = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap           = modGdi32.NewProc("CreateBitmap")
	procCreateIconIndirect     = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon            = modUser32.NewProc("DestroyIcon")

	procSHGetFolderPathW          = modShell32.NewProc("SHGetFolderPathW")
	procCoInitializeEx            = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize            = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance          = modOle32.NewProc("CoCreateInstance")
	procRegCreateKeyExW           = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW            = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW           = modAdvapi32.NewProc("RegDeleteValueW")
	procRegDeleteKeyW             = modAdvapi32.NewProc("RegDeleteKeyW")
	procQueryFullProcessImageName = modKernel32.NewProc("QueryFullProcessImageNameW")
	procDwmSetWindowAttribute     = modDwmapi.NewProc("DwmSetWindowAttribute")

	clsidShellLink = syscall.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW = syscall.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile = syscall.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// COM IShellLinkW & IPersistFile typed vtables (frozen Win64 ABI, zero unsafe uintptr->Pointer casts)
type shellLinkObj struct {
	vtbl *shellLinkVtbl
}

type shellLinkVtbl struct {
	QueryInterface       uintptr
	AddRef               uintptr
	Release              uintptr
	GetPath              uintptr
	GetIDList            uintptr
	SetIDList            uintptr
	GetDescription       uintptr
	SetDescription       uintptr
	GetWorkingDirectory  uintptr
	SetWorkingDirectory  uintptr
	GetArguments         uintptr
	SetArguments         uintptr
	GetHotkey            uintptr
	SetHotkey            uintptr
	GetShowCmd           uintptr
	SetShowCmd           uintptr
	GetIconLocation      uintptr
	SetIconLocation      uintptr
	SetRelativePath      uintptr
	Resolve              uintptr
	SetPath              uintptr
}

type persistFileObj struct {
	vtbl *persistFileVtbl
}

type persistFileVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	GetClassID     uintptr
	IsDirty        uintptr
	Load           uintptr
	Save           uintptr
	SaveCompleted  uintptr
	GetCurFile     uintptr
}

type existingInstallInfo struct {
	Installed        bool
	InstallDir       string
	InstalledVersion string
	AutostartEnabled bool
	LegacyConfigPath string
}

type installOptions struct {
	InstallDir            string
	CreateDesktopShortcut bool
	CreateStartMenu       bool
	EnableAutostart       bool
	LaunchAfterInstall    bool
	LegacyConfigPath      string
	Lang                  string
	LangExplicit          bool
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

type paintStruct struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

var (
	uiMu   sync.Mutex
	uiInst *setupUI
)

type setupUI struct {
	flags        setupFlags
	existing     existingInstallInfo
	lang         string
	langExplicit bool
	hwnd         uintptr
	scale        float64

	iconTeal      uintptr
	fontUI        uintptr
	fontBold      uintptr
	fontTitle     uintptr
	fontMono      uintptr
	brushBg       uintptr
	brushHeaderBg uintptr

	grpBox       uintptr
	lblDir       uintptr
	edInstallDir uintptr
	chkDesktop   uintptr
	chkStartMenu uintptr
	chkAutostart uintptr
	chkLaunchNow uintptr
	chkKeepCfg   uintptr
	lblHint      uintptr
	btnLang      uintptr
	btnPrimary   uintptr
	btnCancel    uintptr
	lblStatus    uintptr

	statusMu   sync.Mutex
	statusText string
}

func strByLang(lang, zh, en string) string {
	if lang == "en" {
		return en
	}
	return zh
}

func (u *setupUI) tr(zh, en string) string {
	return strByLang(u.lang, zh, en)
}

func runSetupPlatform(flags setupFlags) error {
	existing := detectExistingInstall(flags.TargetDir)
	lang := config.EffectiveLanguage(flags.Lang)

	if flags.Silent {
		if flags.Uninstall {
			return performUninstall(existing.InstallDir, true, lang, nil)
		}
		return performInstall(installOptions{
			InstallDir:            existing.InstallDir,
			CreateDesktopShortcut: true,
			CreateStartMenu:       true,
			EnableAutostart:       existing.AutostartEnabled || !existing.Installed,
			LaunchAfterInstall:    true,
			LegacyConfigPath:      existing.LegacyConfigPath,
			Lang:                  lang,
			LangExplicit:          flags.Lang != "",
		}, nil)
	}

	return runWizardGUI(flags, existing, lang)
}

func detectExistingInstall(overrideDir string) existingInstallInfo {
	var info existingInstallInfo

	if dir := readHKCUString(regAppKeyPath, "InstallDir"); dir != "" {
		info.InstallDir = dir
		info.Installed = true
	}
	info.InstalledVersion = readHKCUString(regAppKeyPath, "Version")

	runCmd := readHKCUString(regRunKeyPath, regRunValueName)
	if runCmd != "" {
		info.AutostartEnabled = true
		if exePath := extractQuotedPath(runCmd); exePath != "" {
			cand := filepath.Join(filepath.Dir(exePath), "qfocuser-alpaca.json")
			if fileExists(cand) {
				info.LegacyConfigPath = cand
			}
		}
	}

	// Also inspect any currently running QHY-QFocuser-Desktop.exe process for its config file
	if info.LegacyConfigPath == "" {
		if procExe := findRunningFocuserExePath(); procExe != "" {
			cand := filepath.Join(filepath.Dir(procExe), "qfocuser-alpaca.json")
			if fileExists(cand) {
				info.LegacyConfigPath = cand
			}
		}
	}

	if overrideDir != "" {
		info.InstallDir = overrideDir
	} else if info.InstallDir == "" {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			if home, err := os.UserHomeDir(); err == nil {
				localAppData = filepath.Join(home, "AppData", "Local")
			}
		}
		if localAppData != "" {
			info.InstallDir = filepath.Join(localAppData, "Programs", "QHY-QFocuser")
		} else {
			info.InstallDir = `C:\QHY-QFocuser`
		}
	}

	if fileExists(filepath.Join(info.InstallDir, appExeFileName)) {
		info.Installed = true
	}
	return info
}

func performInstall(opts installOptions, onStatus func(string)) error {
	L := func(zh, en string) string { return strByLang(opts.Lang, zh, en) }
	report := func(s string) {
		if onStatus != nil {
			onStatus(s)
		}
	}

	gzData, err := embeddedPayload.ReadFile("payload/app.exe.gz")
	if err != nil || len(gzData) == 0 {
		return errors.New(L("安装包内置程序载荷缺失 (payload/app.exe.gz)", "Installer embedded payload missing (payload/app.exe.gz)"))
	}
	readmeData, _ := embeddedPayload.ReadFile("payload/README.md")

	installDir := strings.TrimSpace(opts.InstallDir)
	if installDir == "" {
		return errors.New(L("安装目录不能为空", "Installation directory cannot be empty"))
	}

	// 1. Migrate legacy portable config into %APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json if not present yet
	appDataCfg := config.AppDataConfigPath()
	if appDataCfg != "" && !fileExists(appDataCfg) {
		candidates := []string{
			opts.LegacyConfigPath,
			filepath.Join(installDir, "qfocuser-alpaca.json"),
		}
		for _, cand := range candidates {
			if cand != "" && fileExists(cand) {
				report(L("正在无损迁移现有电调参数与 N.I.N.A. 设备配置...", "Migrating existing focuser & N.I.N.A. configuration..."))
				if raw, rerr := os.ReadFile(cand); rerr == nil && len(raw) > 2 {
					_ = os.MkdirAll(filepath.Dir(appDataCfg), 0o755)
					_ = os.WriteFile(appDataCfg, raw, 0o644)
					break
				}
			}
		}
	}
	if opts.LangExplicit && appDataCfg != "" {
		if st, lerr := config.LoadOrCreate(appDataCfg); lerr == nil {
			_ = st.Update(func(c *config.Config) { c.Language = opts.Lang })
		}
	}

	// 2. Stop any running QHY-QFocuser process so EXE & COM port unlock cleanly
	report(L("正在检测并平滑停止运行中的旧版电调进程...", "Stopping running QHY Q-Focuser process..."))
	if killed := stopRunningFocuserProcesses(); killed > 0 {
		time.Sleep(450 * time.Millisecond)
	}

	// 3. Extract QHY-QFocuser-Desktop.exe, README.md, .installed-mode, and Uninstall.exe
	report(L("正在解压并写入主程序文件...", "Extracting application files..."))
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return fmt.Errorf(L("创建安装目录失败: %w", "Failed to create install directory: %w"), err)
	}

	zr, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		return fmt.Errorf(L("解析安装包压缩流失败: %w", "Failed to read compressed payload: %w"), err)
	}
	exeBytes, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		return fmt.Errorf(L("读取主程序数据失败: %w", "Failed to extract payload: %w"), err)
	}

	targetExe := filepath.Join(installDir, appExeFileName)
	var writeErr error
	for attempt := 0; attempt < 8; attempt++ {
		writeErr = os.WriteFile(targetExe, exeBytes, 0o755)
		if writeErr == nil {
			break
		}
		_ = stopRunningFocuserProcesses()
		time.Sleep(300 * time.Millisecond)
	}
	if writeErr != nil {
		return fmt.Errorf(L("写入 %s 失败（请确认旧程序未锁定文件）: %w", "Failed to write %s: %w"), targetExe, writeErr)
	}

	if len(readmeData) > 0 {
		_ = os.WriteFile(filepath.Join(installDir, "README.md"), readmeData, 0o644)
	}
	_ = os.WriteFile(filepath.Join(installDir, config.InstalledModeMarkerFile), []byte("installed\n"), 0o644)

	targetUninst := filepath.Join(installDir, uninstallExeName)
	if selfExe, serr := os.Executable(); serr == nil && !strings.EqualFold(filepath.Clean(selfExe), filepath.Clean(targetUninst)) {
		if selfBytes, rerr := os.ReadFile(selfExe); rerr == nil {
			_ = os.WriteFile(targetUninst, selfBytes, 0o755)
		}
	}

	// 4. Create Windows Desktop & Start Menu .lnk shortcuts via COM IShellLinkW
	report(L("正在创建桌面与开始菜单快捷方式...", "Creating Desktop & Start Menu shortcuts..."))
	mainLnkName := L(shortcutDisplayName, "QHY Q-Focuser Console.lnk")
	uninstLnkName := L(uninstShortcutName, "Uninstall QHY Q-Focuser.lnk")
	lnkDesc := L("QHY Q-Focuser (高精度版) ASCOM Alpaca 电调服务与控制台", "QHY Q-Focuser (High-Precision) ASCOM Alpaca & Desktop Console")
	if opts.CreateDesktopShortcut {
		if desktopDir := getKnownFolder(csidlDesktopDirectory); desktopDir != "" {
			// Remove alternate-language shortcut if upgrading across languages
			_ = os.Remove(filepath.Join(desktopDir, shortcutDisplayName))
			_ = os.Remove(filepath.Join(desktopDir, "QHY Q-Focuser Console.lnk"))
			_ = createShortcutLink(
				filepath.Join(desktopDir, mainLnkName),
				targetExe,
				"",
				installDir,
				lnkDesc,
				targetExe,
			)
		}
	}
	if opts.CreateStartMenu {
		if programsDir := getKnownFolder(csidlPrograms); programsDir != "" {
			menuDir := filepath.Join(programsDir, startMenuFolderName)
			_ = os.RemoveAll(menuDir)
			_ = os.MkdirAll(menuDir, 0o755)
			_ = createShortcutLink(
				filepath.Join(menuDir, mainLnkName),
				targetExe,
				"",
				installDir,
				lnkDesc,
				targetExe,
			)
			_ = createShortcutLink(
				filepath.Join(menuDir, uninstLnkName),
				targetUninst,
				"--uninstall",
				installDir,
				L("卸载 QHY Q-Focuser 电调控制台", "Uninstall QHY Q-Focuser Console"),
				targetExe,
			)
		}
	}

	// 5. Register HKCU App & Windows "Installed Apps" Uninstall metadata
	report(L("正在注册 Windows 应用与一键更新信息...", "Registering Windows Installed Apps metadata..."))
	_ = writeHKCUString(regAppKeyPath, "InstallDir", installDir)
	_ = writeHKCUString(regAppKeyPath, "Version", alpaca.DriverVersion)

	_ = writeHKCUString(regUninstallKeyPath, "DisplayName", L(
		"QHY Q-Focuser (高精度版) ASCOM Alpaca 电调控制台",
		"QHY Q-Focuser (High-Precision) ASCOM Alpaca Console",
	))
	_ = writeHKCUString(regUninstallKeyPath, "DisplayVersion", alpaca.DriverVersion)
	_ = writeHKCUString(regUninstallKeyPath, "Publisher", "QHY Q-Focuser Independent Astro Drivers")
	_ = writeHKCUString(regUninstallKeyPath, "DisplayIcon", targetExe+",0")
	_ = writeHKCUString(regUninstallKeyPath, "InstallLocation", installDir)
	_ = writeHKCUString(regUninstallKeyPath, "UninstallString", fmt.Sprintf(`"%s" --uninstall`, targetUninst))
	_ = writeHKCUString(regUninstallKeyPath, "QuietUninstallString", fmt.Sprintf(`"%s" --uninstall --silent`, targetUninst))
	_ = writeHKCUDword(regUninstallKeyPath, "NoModify", 1)
	_ = writeHKCUDword(regUninstallKeyPath, "NoRepair", 1)
	_ = writeHKCUDword(regUninstallKeyPath, "EstimatedSize", uint32(len(exeBytes)/1024+4096))

	// 6. Update HKCU Run autostart to point to the installed binary
	if opts.EnableAutostart {
		_ = writeHKCUString(regRunKeyPath, regRunValueName, fmt.Sprintf(`"%s" --autostart-launch`, targetExe))
	} else {
		_ = deleteHKCUValue(regRunKeyPath, regRunValueName)
	}

	// 7. Launch installed application if requested
	if opts.LaunchAfterInstall {
		report(L("安装完成，正在启动 QHY Q-Focuser 桌面控制台...", "Done! Launching QHY Q-Focuser Desktop Console..."))
		var cmd *exec.Cmd
		if opts.LangExplicit {
			cmd = exec.Command(targetExe, "--lang", opts.Lang)
		} else {
			cmd = exec.Command(targetExe)
		}
		cmd.Dir = installDir
		_ = cmd.Start()
	} else {
		report(L("安装完成！", "Installation completed!"))
	}
	return nil
}

func performUninstall(installDir string, keepUserConfig bool, lang string, onStatus func(string)) error {
	L := func(zh, en string) string { return strByLang(lang, zh, en) }
	report := func(s string) {
		if onStatus != nil {
			onStatus(s)
		}
	}

	report(L("正在停止运行中的 QHY Q-Focuser 服务...", "Stopping running QHY Q-Focuser service..."))
	if killed := stopRunningFocuserProcesses(); killed > 0 {
		time.Sleep(450 * time.Millisecond)
	}

	report(L("正在清理快捷方式与注册表项...", "Removing shortcuts & registry entries..."))
	if desktopDir := getKnownFolder(csidlDesktopDirectory); desktopDir != "" {
		_ = os.Remove(filepath.Join(desktopDir, shortcutDisplayName))
		_ = os.Remove(filepath.Join(desktopDir, "QHY Q-Focuser Console.lnk"))
	}
	if programsDir := getKnownFolder(csidlPrograms); programsDir != "" {
		_ = os.RemoveAll(filepath.Join(programsDir, startMenuFolderName))
	}

	_ = deleteHKCUValue(regRunKeyPath, regRunValueName)
	_ = deleteHKCUKey(regUninstallKeyPath)
	_ = deleteHKCUKey(regAppKeyPath)

	if !keepUserConfig {
		if appCfg := config.AppDataConfigPath(); appCfg != "" {
			_ = os.RemoveAll(filepath.Dir(appCfg))
		}
	}

	if installDir != "" {
		report(L("正在移除程序文件...", "Removing application files..."))
		_ = os.Remove(filepath.Join(installDir, appExeFileName))
		_ = os.Remove(filepath.Join(installDir, "README.md"))
		_ = os.Remove(filepath.Join(installDir, config.InstalledModeMarkerFile))

		// Schedule silent background cleanup of Uninstall.exe and empty installDir after process exits
		uninstPath := filepath.Join(installDir, uninstallExeName)
		cleanCmd := fmt.Sprintf(`ping 127.0.0.1 -n 2 > nul & del /f /q "%s" > nul 2>&1 & rmdir "%s" > nul 2>&1`, uninstPath, installDir)
		cmd := exec.Command("cmd.exe", "/C", cleanCmd)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		_ = cmd.Start()
	}

	report(L("卸载已完成！", "Uninstallation completed!"))
	return nil
}

// --- Native Win32 Setup / Uninstall Wizard GUI ---

func runWizardGUI(flags setupFlags, existing existingInstallInfo, initLang string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if r, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3)); r == 0 {
		_, _, _ = procSetProcessDPIAware.Call()
	}
	platform.EnableVisualStyles()

	scale := queryDPIScale()
	sc := func(px int) int32 { return int32(math.Round(float64(px) * scale)) }

	ui := &setupUI{
		flags:         flags,
		existing:      existing,
		lang:          initLang,
		langExplicit:  flags.Lang != "",
		scale:         scale,
		iconTeal:      createSetupIcon(0xFF1FA89B),
		fontTitle:     makeFont(sc(18), 700, "Microsoft YaHei UI"),
		fontBold:      makeFont(sc(13), 600, "Microsoft YaHei UI"),
		fontUI:        makeFont(sc(13), 400, "Microsoft YaHei UI"),
		fontMono:      makeFont(sc(12), 400, "Consolas"),
		brushBg:       mustBrush(0xF4, 0xF6, 0xF9),
		brushHeaderBg: mustBrush(0x0E, 0x15, 0x1D),
	}
	defer ui.cleanup()

	uiMu.Lock()
	uiInst = ui
	uiMu.Unlock()
	defer func() {
		uiMu.Lock()
		uiInst = nil
		uiMu.Unlock()
	}()

	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	clsName, _ := syscall.UTF16PtrFromString(setupWndClass)
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(setupWndProc),
		HIcon:         ui.iconTeal,
		HCursor:       cursor,
		HbrBackground: ui.brushBg,
		LpszClassName: clsName,
		HIconSm:       ui.iconTeal,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren)
	clientW := sc(560)
	clientH := sc(386)
	if flags.Uninstall {
		clientH = sc(270)
	}
	rc := winRect{Right: clientW, Bottom: clientH}
	_, _, _ = procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), uintptr(style), 0, 0)
	winW := rc.Right - rc.Left
	winH := rc.Bottom - rc.Top

	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	posX := (int32(scrW) - winW) / 2
	posY := (int32(scrH) - winH) / 2

	winTitle, _ := syscall.UTF16PtrFromString(ui.windowTitleText())
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winTitle)),
		uintptr(style),
		uintptr(posX), uintptr(posY),
		uintptr(winW), uintptr(winH),
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %v", err)
	}
	ui.hwnd = hwnd

	var darkOne int32 = 1
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&darkOne)), 4)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, 19, uintptr(unsafe.Pointer(&darkOne)), 4)
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 1, ui.iconTeal)
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 0, ui.iconTeal)

	ui.buildWizardControls()
	ui.applyWizardLanguage()

	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procUpdateWindow.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		isDlg, _, _ := procIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&msg)))
		if isDlg == 0 {
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	return nil
}

func (u *setupUI) windowTitleText() string {
	if u.flags.Uninstall {
		return u.tr("卸载 QHY Q-Focuser (高精度版)", "Uninstall QHY Q-Focuser (High-Precision)")
	}
	return fmt.Sprintf(u.tr("QHY Q-Focuser (高精度版) 安装与更新程序  v%s", "QHY Q-Focuser (High-Precision) Setup & Updater  v%s"), alpaca.DriverVersion)
}

func (u *setupUI) sc(px int) int32 {
	return int32(math.Round(float64(px) * u.scale))
}

func (u *setupUI) addCtrl(exStyle uint32, cls, text string, style uint32, x, y, w, h int, id uintptr, font uintptr) uintptr {
	clsPtr, _ := syscall.UTF16PtrFromString(cls)
	txtPtr, _ := syscall.UTF16PtrFromString(text)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(txtPtr)),
		uintptr(wsChild|wsVisible|style),
		uintptr(u.sc(x)), uintptr(u.sc(y)),
		uintptr(u.sc(w)), uintptr(u.sc(h)),
		u.hwnd, id, 0, 0,
	)
	if hwnd != 0 && font != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetFont, font, 1)
	}
	return hwnd
}

func (u *setupUI) buildWizardControls() {
	if u.flags.Uninstall {
		u.grpBox = u.addCtrl(0, "BUTTON", "", bsGroupBox, 18, 92, 524, 102, 0, u.fontBold)
		u.lblDir = u.addCtrl(0, "STATIC", "", 0, 32, 118, 496, 20, 0, u.fontUI)
		u.chkKeepCfg = u.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 32, 148, 496, 22, idChkKeepCfg, u.fontUI)
		setCheck(u.chkKeepCfg, true)

		u.lblStatus = u.addCtrl(0, "STATIC", "", 0, 20, 204, 520, 20, 0, u.fontUI)
		u.btnLang = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 20, 230, 88, 30, idBtnSetupLang, u.fontUI)
		u.btnPrimary = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 296, 230, 128, 30, idBtnPrimary, u.fontBold)
		u.btnCancel = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 434, 230, 108, 30, idBtnCancel, u.fontUI)
		return
	}

	u.grpBox = u.addCtrl(0, "BUTTON", "", bsGroupBox, 18, 92, 524, 214, 0, u.fontBold)

	u.lblDir = u.addCtrl(0, "STATIC", "", 0, 32, 124, 70, 20, 0, u.fontUI)
	u.edInstallDir = u.addCtrl(wsExClientEdge, "EDIT", u.existing.InstallDir, esAutoHScroll|wsTabStop, 104, 120, 422, 26, idEdInstallDir, u.fontMono)

	u.chkDesktop = u.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 32, 160, 490, 22, idChkDesktop, u.fontUI)
	u.chkStartMenu = u.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 32, 188, 490, 22, idChkStartMenu, u.fontUI)
	u.chkAutostart = u.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 32, 216, 490, 22, idChkAutostart, u.fontUI)
	u.chkLaunchNow = u.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 32, 244, 490, 22, idChkLaunchNow, u.fontBold)

	setCheck(u.chkDesktop, true)
	setCheck(u.chkStartMenu, true)
	setCheck(u.chkAutostart, u.existing.AutostartEnabled || !u.existing.Installed)
	setCheck(u.chkLaunchNow, true)

	u.lblHint = u.addCtrl(0, "STATIC", "", 0, 32, 274, 494, 20, 0, u.fontUI)
	u.lblStatus = u.addCtrl(0, "STATIC", "", 0, 20, 316, 520, 20, 0, u.fontUI)
	u.btnLang = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 20, 344, 88, 32, idBtnSetupLang, u.fontUI)
	u.btnPrimary = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 266, 344, 158, 32, idBtnPrimary, u.fontBold)
	u.btnCancel = u.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 434, 344, 108, 32, idBtnCancel, u.fontUI)
}

func (u *setupUI) applyWizardLanguage() {
	setCtrlText(u.hwnd, u.windowTitleText())
	setCtrlText(u.btnLang, u.tr("English", "中文"))
	setCtrlText(u.btnCancel, u.tr("取消", "Cancel"))

	if u.flags.Uninstall {
		setCtrlText(u.grpBox, u.tr("卸载选项", "Uninstall Options"))
		setCtrlText(u.lblDir, u.tr("安装位置: ", "Location: ")+u.existing.InstallDir)
		setCtrlText(u.chkKeepCfg, u.tr(
			"保留个人电调参数配置 (%APPDATA%\\QHYQFocuserAlpaca，推荐勾选)",
			"Keep user focuser settings in %APPDATA%\\QHYQFocuserAlpaca (Recommended)",
		))
		setCtrlText(u.lblStatus, u.tr(
			"准备就绪：点击「立即卸载」将停止后台服务并移除快捷方式与程序文件。",
			"Ready: Click 'Uninstall' to stop the service and remove shortcuts & files.",
		))
		setCtrlText(u.btnPrimary, u.tr("立即卸载", "Uninstall"))
	} else {
		setCtrlText(u.grpBox, u.tr(
			"安装路径与快捷方式选项（无需管理员权限，自动保留已有电调配置）",
			"Install Path & Shortcuts (No Admin needed; preserves existing settings)",
		))
		setCtrlText(u.lblDir, u.tr("安装目录:", "Folder:"))
		setCtrlText(u.chkDesktop, u.tr(
			"创建桌面快捷方式 (QHY Q-Focuser 电调控制台)",
			"Create Desktop shortcut (QHY Q-Focuser Console)",
		))
		setCtrlText(u.chkStartMenu, u.tr(
			"创建开始菜单程序组与卸载入口 (支持 Windows 已安装应用管理)",
			"Create Start Menu shortcuts & Windows Installed Apps entry",
		))
		setCtrlText(u.chkAutostart, u.tr(
			"随 Windows 当前用户登录自动后台启动 (驻留右下角托盘)",
			"Start automatically in System Tray when logging into Windows",
		))
		setCtrlText(u.chkLaunchNow, u.tr(
			"安装 / 覆盖更新完成后立即打开 QHY Q-Focuser 控制台",
			"Launch QHY Q-Focuser Console immediately after setup",
		))
		setCtrlText(u.lblHint, u.tr(
			"后续有新版本时，直接双击新版 Setup 安装包即可一键无损覆盖更新。",
			"For future updates, simply run the new Setup.exe to upgrade in place.",
		))

		primaryLabel := fmt.Sprintf(u.tr("立即安装 v%s", "Install v%s"), alpaca.DriverVersion)
		note := u.tr(
			"就绪：默认仅监听本机 127.0.0.1（局域网访问需在控制台手动勾选开启）；升级自动保留配置。",
			"Ready: Listens on 127.0.0.1 by default (LAN access requires manual opt-in); settings preserved.",
		)
		if u.existing.Installed || u.existing.LegacyConfigPath != "" {
			primaryLabel = fmt.Sprintf(u.tr("一键覆盖更新 v%s", "Upgrade to v%s"), alpaca.DriverVersion)
			if u.existing.InstalledVersion != "" {
				note = fmt.Sprintf(u.tr(
					"检测到已安装 v%s：点击「%s」将自动停止旧进程并无损升级。",
					"Detected installed v%s: Click '%s' to stop old service & upgrade.",
				), u.existing.InstalledVersion, primaryLabel)
			} else {
				note = u.tr(
					"检测到已有电调配置：升级时将自动迁移原有步数、方向、软限位与 N.I.N.A. 设备配置。",
					"Existing portable config detected: Settings & N.I.N.A. ID will be migrated.",
				)
			}
		}
		setCtrlText(u.lblStatus, note)
		setCtrlText(u.btnPrimary, primaryLabel)
	}
	_, _, _ = procInvalidateRect.Call(u.hwnd, 0, 1)
}

func (u *setupUI) paintHeader(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var rc winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	headerH := u.sc(78)

	lower := winRect{Left: 0, Top: headerH, Right: rc.Right, Bottom: rc.Bottom}
	_, _, _ = procFillRect.Call(hdc, uintptr(unsafe.Pointer(&lower)), u.brushBg)

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)
	memBmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(rc.Right), uintptr(headerH))
	if memBmp == 0 {
		return
	}
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)
	defer func() {
		_, _, _ = procSelectObject.Call(memDC, oldBmp)
		_, _, _ = procDeleteObject.Call(memBmp)
	}()

	top := winRect{Left: 0, Top: 0, Right: rc.Right, Bottom: headerH}
	_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&top)), u.brushHeaderBg)
	_, _, _ = procSetBkMode.Call(memDC, transparentBk)

	headline := fmt.Sprintf(u.tr("QHY Q-Focuser (高精度版) 安装与升级向导  v%s", "QHY Q-Focuser (High-Precision) Setup Wizard  v%s"), alpaca.DriverVersion)
	sub := u.tr("Windows x64 原生桌面控制台 · ASCOM Alpaca 电调驱动服务", "Native Windows x64 Desktop Console · ASCOM Alpaca Focuser Service")
	subColor := rgb(0x52, 0xDF, 0xD0)
	if u.flags.Uninstall {
		headline = u.tr("卸载 QHY Q-Focuser (高精度版)", "Uninstall QHY Q-Focuser (High-Precision)")
		sub = u.tr("移除桌面端与后台 ASCOM Alpaca 服务", "Remove Desktop Console & background ASCOM Alpaca service")
		subColor = rgb(0xFF, 0xCC, 0x70)
	} else if u.existing.Installed || u.existing.LegacyConfigPath != "" {
		sub = u.tr(
			"● 已检测到现有环境 — 支持一键自动停服、保留配置无损覆盖升级",
			"● Existing installation detected — One-click seamless upgrade preserving settings",
		)
	}

	drawWizardText(memDC, u.fontTitle, rgb(0xFF, 0xFF, 0xFF), u.sc(22), u.sc(14), u.sc(516), u.sc(28), headline)
	drawWizardText(memDC, u.fontUI, subColor, u.sc(22), u.sc(45), u.sc(516), u.sc(20), sub)

	_, _, _ = procBitBlt.Call(hdc, 0, 0, uintptr(rc.Right), uintptr(headerH), memDC, 0, 0, srcCopy)
}

func (u *setupUI) postStatus(s string) {
	u.statusMu.Lock()
	u.statusText = s
	u.statusMu.Unlock()
	if u.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(u.hwnd, wmAppStepStatus, 0, 0)
	}
}

func (u *setupUI) startAction() {
	enableCtrl(u.btnPrimary, false)
	enableCtrl(u.btnCancel, false)
	enableCtrl(u.btnLang, false)

	if u.flags.Uninstall {
		keep := getCheck(u.chkKeepCfg)
		dir := u.existing.InstallDir
		lang := u.lang
		go func() {
			err := performUninstall(dir, keep, lang, u.postStatus)
			if err != nil {
				u.postStatus(u.tr("卸载出错: ", "Uninstall error: ") + err.Error())
				_, _, _ = procPostMessageW.Call(u.hwnd, wmAppFinished, 1, 0)
				return
			}
			time.Sleep(500 * time.Millisecond)
			_, _, _ = procPostMessageW.Call(u.hwnd, wmAppFinished, 0, 0)
		}()
		return
	}

	opts := installOptions{
		InstallDir:            getCtrlText(u.edInstallDir),
		CreateDesktopShortcut: getCheck(u.chkDesktop),
		CreateStartMenu:       getCheck(u.chkStartMenu),
		EnableAutostart:       getCheck(u.chkAutostart),
		LaunchAfterInstall:    getCheck(u.chkLaunchNow),
		LegacyConfigPath:      u.existing.LegacyConfigPath,
		Lang:                  u.lang,
		LangExplicit:          u.langExplicit,
	}
	enableCtrl(u.edInstallDir, false)

	go func() {
		err := performInstall(opts, u.postStatus)
		if err != nil {
			u.postStatus(u.tr("安装失败: ", "Installation failed: ") + err.Error())
			_, _, _ = procPostMessageW.Call(u.hwnd, wmAppFinished, 1, 0)
			return
		}
		time.Sleep(550 * time.Millisecond)
		_, _, _ = procPostMessageW.Call(u.hwnd, wmAppFinished, 0, 0)
	}()
}

func setupWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	uiMu.Lock()
	u := uiInst
	uiMu.Unlock()

	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		if u != nil {
			u.paintHeader(hwnd)
			return 0
		}
	case wmCtlColorStatic, wmCtlColorBtn:
		if u != nil {
			_, _, _ = procSetTextColor.Call(wParam, rgb(0x1B, 0x24, 0x30))
			_, _, _ = procSetBkColor.Call(wParam, rgb(0xF4, 0xF6, 0xF9))
			return u.brushBg
		}
	case wmCommand:
		if u != nil {
			id := int(wParam & 0xFFFF)
			switch id {
			case idBtnSetupLang:
				if u.lang == "en" {
					u.lang = "zh"
				} else {
					u.lang = "en"
				}
				u.langExplicit = true
				u.applyWizardLanguage()
				return 0
			case idBtnPrimary, 1: // Primary button or Enter
				u.startAction()
				return 0
			case idBtnCancel, 2: // Cancel or Esc
				_, _, _ = procDestroyWindow.Call(hwnd)
				return 0
			}
		}
	case wmAppStepStatus:
		if u != nil {
			u.statusMu.Lock()
			t := u.statusText
			u.statusMu.Unlock()
			setCtrlText(u.lblStatus, t)
			return 0
		}
	case wmAppFinished:
		if wParam == 0 {
			_, _, _ = procDestroyWindow.Call(hwnd)
		} else if u != nil {
			enableCtrl(u.btnPrimary, true)
			enableCtrl(u.btnCancel, true)
			enableCtrl(u.btnLang, true)
			if u.edInstallDir != 0 {
				enableCtrl(u.edInstallDir, true)
			}
		}
		return 0
	case wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (u *setupUI) cleanup() {
	if u.iconTeal != 0 {
		_, _, _ = procDestroyIcon.Call(u.iconTeal)
	}
	for _, obj := range []uintptr{u.fontUI, u.fontBold, u.fontTitle, u.fontMono, u.brushBg, u.brushHeaderBg} {
		if obj != 0 {
			_, _, _ = procDeleteObject.Call(obj)
		}
	}
}

// --- Win32 COM Shortcut (.lnk), Process & Registry Helpers ---

func createShortcutLink(lnkPath, targetPath, args, workDir, desc, iconPath string) error {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartment)
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	var sl *shellLinkObj
	r, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&sl)),
	)
	if r != 0 || sl == nil || sl.vtbl == nil {
		return fmt.Errorf("CoCreateInstance IShellLinkW failed: 0x%x", r)
	}
	defer syscall.SyscallN(sl.vtbl.Release, uintptr(unsafe.Pointer(sl)))

	if p, err := syscall.UTF16PtrFromString(targetPath); err == nil {
		_, _, _ = syscall.SyscallN(sl.vtbl.SetPath, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(p)))
	}
	if args != "" {
		if p, err := syscall.UTF16PtrFromString(args); err == nil {
			_, _, _ = syscall.SyscallN(sl.vtbl.SetArguments, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(p)))
		}
	}
	if workDir != "" {
		if p, err := syscall.UTF16PtrFromString(workDir); err == nil {
			_, _, _ = syscall.SyscallN(sl.vtbl.SetWorkingDirectory, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(p)))
		}
	}
	if desc != "" {
		if p, err := syscall.UTF16PtrFromString(desc); err == nil {
			_, _, _ = syscall.SyscallN(sl.vtbl.SetDescription, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(p)))
		}
	}
	if iconPath != "" {
		if p, err := syscall.UTF16PtrFromString(iconPath); err == nil {
			_, _, _ = syscall.SyscallN(sl.vtbl.SetIconLocation, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(p)), 0)
		}
	}

	var pf *persistFileObj
	r2, _, _ := syscall.SyscallN(
		sl.vtbl.QueryInterface,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&iidIPersistFile)),
		uintptr(unsafe.Pointer(&pf)),
	)
	if r2 != 0 || pf == nil || pf.vtbl == nil {
		return fmt.Errorf("QueryInterface IPersistFile failed: 0x%x", r2)
	}
	defer syscall.SyscallN(pf.vtbl.Release, uintptr(unsafe.Pointer(pf)))

	lnkUTF16, err := syscall.UTF16PtrFromString(lnkPath)
	if err != nil {
		return err
	}
	r3, _, _ := syscall.SyscallN(pf.vtbl.Save, uintptr(unsafe.Pointer(pf)), uintptr(unsafe.Pointer(lnkUTF16)), 1)
	if r3 != 0 {
		return fmt.Errorf("IPersistFile.Save failed: 0x%x", r3)
	}
	return nil
}

func getKnownFolder(csidl int) string {
	var buf [260]uint16
	r, _, _ := procSHGetFolderPathW.Call(0, uintptr(csidl), 0, 0, uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

func findRunningFocuserExePath() string {
	selfPID := uint32(os.Getpid())
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(snap)

	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return ""
	}
	for {
		pid := pe.ProcessID
		name := strings.ToLower(syscall.UTF16ToString(pe.ExeFile[:]))
		if pid != selfPID && (strings.HasPrefix(name, "qhy-qfocuser-desktop") || strings.HasPrefix(name, "qhy-qfocuser-alpaca")) {
			if h, oerr := syscall.OpenProcess(processQueryLimited, false, pid); oerr == nil {
				var buf [1024]uint16
				size := uint32(len(buf))
				r, _, _ := procQueryFullProcessImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
				_ = syscall.CloseHandle(h)
				if r != 0 && size > 0 {
					return syscall.UTF16ToString(buf[:size])
				}
			}
		}
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return ""
}

func stopRunningFocuserProcesses() int {
	return platform.TerminateLegacyProcesses()
}

func readHKCUString(subKeyPath, valueName string) string {
	subKey, err := syscall.UTF16PtrFromString(subKeyPath)
	if err != nil {
		return ""
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subKey, 0, syscall.KEY_READ, &hKey); err != nil {
		return ""
	}
	defer syscall.RegCloseKey(hKey)

	valPtr, _ := syscall.UTF16PtrFromString(valueName)
	var typ uint32
	var bufLen uint32
	if err := syscall.RegQueryValueEx(hKey, valPtr, nil, &typ, nil, &bufLen); err != nil || bufLen < 2 {
		return ""
	}
	buf := make([]uint16, bufLen/2+1)
	if err := syscall.RegQueryValueEx(hKey, valPtr, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &bufLen); err != nil {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

func writeHKCUString(subKeyPath, valueName, val string) error {
	subKey, err := syscall.UTF16PtrFromString(subKeyPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	var disp uint32
	r, _, e1 := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(subKey)),
		0, 0, 0, 0x20006|syscall.KEY_READ, 0,
		uintptr(unsafe.Pointer(&hKey)),
		uintptr(unsafe.Pointer(&disp)),
	)
	if r != 0 {
		return fmt.Errorf("RegCreateKeyExW: %v", e1)
	}
	defer syscall.RegCloseKey(hKey)

	valName, _ := syscall.UTF16PtrFromString(valueName)
	u16, err := syscall.UTF16FromString(val)
	if err != nil {
		return err
	}
	r2, _, e2 := procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valName)),
		0,
		syscall.REG_SZ,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)*2),
	)
	if r2 != 0 {
		return fmt.Errorf("RegSetValueExW: %v", e2)
	}
	return nil
}

func writeHKCUDword(subKeyPath, valueName string, val uint32) error {
	subKey, err := syscall.UTF16PtrFromString(subKeyPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	var disp uint32
	r, _, e1 := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(subKey)),
		0, 0, 0, 0x20006|syscall.KEY_READ, 0,
		uintptr(unsafe.Pointer(&hKey)),
		uintptr(unsafe.Pointer(&disp)),
	)
	if r != 0 {
		return fmt.Errorf("RegCreateKeyExW: %v", e1)
	}
	defer syscall.RegCloseKey(hKey)

	valName, _ := syscall.UTF16PtrFromString(valueName)
	v := val
	r2, _, e2 := procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valName)),
		0,
		syscall.REG_DWORD,
		uintptr(unsafe.Pointer(&v)),
		4,
	)
	if r2 != 0 {
		return fmt.Errorf("RegSetValueExW DWORD: %v", e2)
	}
	return nil
}

func deleteHKCUValue(subKeyPath, valueName string) error {
	subKey, err := syscall.UTF16PtrFromString(subKeyPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subKey, 0, 0x20006, &hKey); err != nil {
		return nil
	}
	defer syscall.RegCloseKey(hKey)
	valName, _ := syscall.UTF16PtrFromString(valueName)
	_, _, _ = procRegDeleteValueW.Call(uintptr(hKey), uintptr(unsafe.Pointer(valName)))
	return nil
}

func deleteHKCUKey(subKeyPath string) error {
	subKey, err := syscall.UTF16PtrFromString(subKeyPath)
	if err != nil {
		return err
	}
	_, _, _ = procRegDeleteKeyW.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(subKey)))
	return nil
}

func extractQuotedPath(cmd string) string {
	s := strings.TrimSpace(cmd)
	if strings.HasPrefix(s, `"`) {
		if idx := strings.Index(s[1:], `"`); idx > 0 {
			return s[1 : idx+1]
		}
	}
	if fields := strings.Fields(s); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func rgb(r, g, b byte) uintptr {
	return uintptr(uint32(r) | (uint32(g) << 8) | (uint32(b) << 16))
}

func mustBrush(r, g, b byte) uintptr {
	h, _, _ := procCreateSolidBrush.Call(rgb(r, g, b))
	return h
}

func makeFont(heightPx int32, weight int32, face string) uintptr {
	facePtr, _ := syscall.UTF16PtrFromString(face)
	h, _, _ := procCreateFontW.Call(
		uintptr(-heightPx), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(facePtr)),
	)
	return h
}

func queryDPIScale() float64 {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 1.0
	}
	defer procReleaseDC.Call(0, hdc)
	dpi, _, _ := procGetDeviceCaps.Call(hdc, logPixelsX)
	if dpi >= 96 && dpi <= 480 {
		return float64(dpi) / 96.0
	}
	return 1.0
}

func drawWizardText(hdc, font, color uintptr, x, y, w, h int32, text string) {
	if font != 0 {
		_, _, _ = procSelectObject.Call(hdc, font)
	}
	_, _, _ = procSetTextColor.Call(hdc, color)
	rc := winRect{Left: x, Top: y, Right: x + w, Bottom: y + h}
	u16, _ := syscall.UTF16FromString(text)
	if len(u16) <= 1 {
		return
	}
	_, _, _ = procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&rc)), dtSingleLine|dtVCenter|dtEndEllipsis)
}

func setCheck(hwnd uintptr, checked bool) {
	var st uintptr
	if checked {
		st = bstChecked
	}
	_, _, _ = procSendMessageW.Call(hwnd, bmSetCheck, st, 0)
}

func getCheck(hwnd uintptr) bool {
	r, _, _ := procSendMessageW.Call(hwnd, bmGetCheck, 0, 0)
	return r == bstChecked
}

func enableCtrl(hwnd uintptr, enable bool) {
	var v uintptr
	if enable {
		v = 1
	}
	_, _, _ = procEnableWindow.Call(hwnd, v)
}

func setCtrlText(hwnd uintptr, text string) {
	if hwnd == 0 {
		return
	}
	u16, _ := syscall.UTF16PtrFromString(text)
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(u16)))
}

func getCtrlText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	buf := make([]uint16, n+2)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func createSetupIcon(argbColor uint32) uintptr {
	const size = 32
	hdr := bitmapInfoHeader{
		BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:    size,
		BiHeight:   -size,
		BiPlanes:   1,
		BiBitCount: 32,
	}
	var bitsPtr *uint32
	hbmColor, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmColor == 0 || bitsPtr == nil {
		fb, _, _ := procLoadIconW.Call(0, 32512)
		return fb
	}
	defer procDeleteObject.Call(hbmColor)

	pixels := unsafe.Slice(bitsPtr, size*size)
	bg := uint32(0xEB10161C)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - 15.5
			dy := float64(y) - 15.5
			d2 := dx*dx + dy*dy
			switch {
			case d2 <= 210 && d2 >= 132:
				pixels[y*size+x] = argbColor
			case d2 < 132 && d2 > 16:
				if (x >= 15 && x <= 16 && (y <= 9 || y >= 22)) || (y >= 15 && y <= 16 && (x <= 9 || x >= 22)) {
					pixels[y*size+x] = argbColor
				} else {
					pixels[y*size+x] = bg
				}
			case d2 <= 16:
				pixels[y*size+x] = argbColor
			default:
				pixels[y*size+x] = 0
			}
		}
	}
	maskBytes := make([]byte, (size*size)/8)
	hbmMask, _, _ := procCreateBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&maskBytes[0])))
	if hbmMask != 0 {
		defer procDeleteObject.Call(hbmMask)
	}
	ii := iconInfo{FIcon: 1, HbmMask: hbmMask, HbmColor: hbmColor}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if hIcon == 0 {
		fb, _, _ := procLoadIconW.Call(0, 32512)
		return fb
	}
	return hIcon
}
