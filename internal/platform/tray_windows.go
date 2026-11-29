//go:build windows

package platform

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
	"qfocuser-alpaca/internal/serialport"
)

const mainWindowClassName = "QHYQFocuserAlpacaMainWnd_v1_5_1"

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modComctl32 = syscall.NewLazyDLL("comctl32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = modUser32.NewProc("SetProcessDPIAware")
	procGetDpiForWindow               = modUser32.NewProc("GetDpiForWindow")
	procRegisterClassExW              = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW               = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW                = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow                 = modUser32.NewProc("DestroyWindow")
	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procUpdateWindow                  = modUser32.NewProc("UpdateWindow")
	procIsIconic                      = modUser32.NewProc("IsIconic")
	procFindWindowW                   = modUser32.NewProc("FindWindowW")
	procGetMessageW                   = modUser32.NewProc("GetMessageW")
	procIsDialogMessageW              = modUser32.NewProc("IsDialogMessageW")
	procTranslateMessage              = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW              = modUser32.NewProc("DispatchMessageW")
	procPostMessageW                  = modUser32.NewProc("PostMessageW")
	procSendMessageW                  = modUser32.NewProc("SendMessageW")
	procPostQuitMessage               = modUser32.NewProc("PostQuitMessage")
	procSetTimer                      = modUser32.NewProc("SetTimer")
	procKillTimer                     = modUser32.NewProc("KillTimer")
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
	procCreateIconIndirect            = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon                   = modUser32.NewProc("DestroyIcon")
	procCreatePopupMenu               = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW                   = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu                = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu                   = modUser32.NewProc("DestroyMenu")
	procGetCursorPos                  = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow           = modUser32.NewProc("SetForegroundWindow")
	procGetFocus                      = modUser32.NewProc("GetFocus")

	procShellNotifyIconW = modShell32.NewProc("Shell_NotifyIconW")

	procInitCommonControlsEx = modComctl32.NewProc("InitCommonControlsEx")
	procDwmSetWindowAttribute = modDwmapi.NewProc("DwmSetWindowAttribute")

	procCreateFontW            = modGdi32.NewProc("CreateFontW")
	procCreateSolidBrush       = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen              = modGdi32.NewProc("CreatePen")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procSetBkMode              = modGdi32.NewProc("SetBkMode")
	procSetBkColor             = modGdi32.NewProc("SetBkColor")
	procSetTextColor           = modGdi32.NewProc("SetTextColor")
	procRoundRect              = modGdi32.NewProc("RoundRect")
	procCreateDIBSection       = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap           = modGdi32.NewProc("CreateBitmap")
	procGetDC                  = modUser32.NewProc("GetDC")
	procReleaseDC              = modUser32.NewProc("ReleaseDC")
	procGetDeviceCaps          = modGdi32.NewProc("GetDeviceCaps")
)

const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSetFont        = 0x0030
	wmSetIcon        = 0x0080
	wmKeyDown        = 0x0100
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorEdit   = 0x0133
	wmCtlColorBtn    = 0x0135
	wmCtlColorStatic = 0x0138
	wmUserTray       = 0x0400 + 42
	wmAppQuit        = 0x8000 + 1
	wmAppShowWindow  = 0x8000 + 2
	wmAppStatusToast = 0x8000 + 3
	wmAppSyncInputs  = 0x8000 + 4

	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	vkEscape = 0x1B

	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsClipChildren = 0x02000000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsTabStop      = 0x00010000
	wsVScroll      = 0x00200000
	wsBorder       = 0x00800000

	wsExClientEdge = 0x00000200

	bsPushButton   = 0x00000000
	bsAutoCheckBox = 0x00000003
	bsGroupBox     = 0x00000007

	cbsDropdownList = 0x0003
	cbAddString     = 0x0143
	cbResetContent  = 0x014B
	cbGetCurSel     = 0x0147
	cbSetCurSel     = 0x014E
	cbnSelChange    = 1

	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800
	emSetSel      = 0x00B1
	emScrollCaret = 0x00B7
	enKillFocus   = 0x0200

	bmGetCheck = 0x00F0
	bmSetCheck = 0x00F1
	bstChecked = 1

	swHide    = 0
	swShow    = 5
	swRestore = 9

	smCxScreen = 0
	smCyScreen = 1
	logPixelsX = 88

	idcArrow       = 32512
	idiApplication = 32512
	srcCopy        = 0x00CC0020
	transparentBk  = 1

	dtSingleLine = 0x0020
	dtVCenter    = 0x0004
	dtEndEllipsis = 0x8000

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfChecked   = 0x00000008
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	timerRefreshID = 1

	// Control IDs
	idOkEnter          = 1
	idCancelEsc        = 2
	idCbPortMode       = 201
	idBtnScanPorts     = 202
	idCbDetectedPorts  = 203
	idEdManualPort     = 204
	idChkAutoReconnect = 205
	idChkAutoConnect   = 206
	idChkAutostart     = 207
	idBtnConnect       = 208
	idBtnDisconnect    = 209
	idLblConnStatus    = 210
	idChkAllowLAN      = 211
	idBtnLangToggle    = 212

	idBtnJogBase = 220 // 220..227
	idBtnHalt    = 230
	idEdTarget   = 231
	idBtnMoveAbs = 232
	idEdSync     = 233
	idBtnSyncPos = 234
	idBtnHideWin = 235
	idBtnExitApp = 236
	idBtnSyncMid = 237

	idCbHoldForce   = 240
	idCbPdnMode     = 241
	idEdIHold       = 242
	idEdIRun        = 243
	idCbReverse     = 244
	idCbSpeed       = 245
	idEdMaxStep     = 246
	idEdStepSize    = 247
	idCbTempSource  = 248
	idChkTempComp   = 249
	idEdTempCoeff    = 250
	idEdTempDead     = 251
	idBtnSaveApply   = 252
	idBtnApplyLimit  = 253

	idLblDiagStats = 260
	idChkPauseLog  = 261
	idBtnClearLog  = 262
	idEdLog        = 263

	// Tray menu IDs
	menuShowWindow    = 1001
	menuToggleConn    = 1002
	menuHalt          = 1003
	menuAutostart     = 1004
	menuOpenFolder    = 1005
	menuExit          = 1006
	menuAllowLAN      = 1007
	menuToggleLang    = 1008
)

var jogSteps = [8]int{-1000, -200, -50, -10, 10, 50, 200, 1000}

// DesktopAppConfig wires the native Windows desktop window & system tray directly to the focuser engine.
type DesktopAppConfig struct {
	Store           *config.Store
	Manager         *focuser.Manager
	Autostart       *WindowsAutostart
	ConfigPath      string
	HTTPPort        int
	StartMinimized  bool
	DiscoveryHitsFn func() uint64
	OnRebind        func(bindAddr string) error
	OnRequestExit   func()
}

type initCommonControlsEx struct {
	DwSize uint32
	DwICC  uint32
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

type point struct {
	X int32
	Y int32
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
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         syscall.GUID
	HBalloonIcon     uintptr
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
	activeAppMu sync.Mutex
	activeApp   *desktopAppInstance
)

// RequestShowMainWindow restores & focuses the native Windows desktop window from any goroutine
// (e.g. when N.I.N.A. clicks the Focuser Setup Gear button).
func RequestShowMainWindow() bool {
	activeAppMu.Lock()
	inst := activeApp
	activeAppMu.Unlock()
	if inst == nil || inst.hwnd == 0 {
		return false
	}
	_, _, _ = procPostMessageW.Call(inst.hwnd, wmAppShowWindow, 0, 0)
	return true
}

type desktopAppInstance struct {
	cfg   DesktopAppConfig
	hwnd  uintptr
	scale float64

	// Icons & GDI resources
	iconGreen      uintptr
	iconAmber      uintptr
	iconSlate      uintptr
	fontUI         uintptr
	fontUIBold     uintptr
	fontMono       uintptr
	fontBannerPos  uintptr
	fontBannerVal  uintptr
	fontBannerSub  uintptr
	brushPanelBg   uintptr
	brushLogBg     uintptr
	brushBannerBg  uintptr
	brushCardBg    uintptr
	brushTrackBg   uintptr
	brushTeal      uintptr
	penCardBorder  uintptr
	nid            notifyIconDataW

	// Child control handles
	grpConn          uintptr
	lblPortMode      uintptr
	cbPortMode       uintptr
	btnScanPorts     uintptr
	btnLangToggle    uintptr
	lblDetected      uintptr
	cbDetectedPorts  uintptr
	lblManual        uintptr
	edManualPort     uintptr
	chkAutoReconnect uintptr
	chkAutoConnect   uintptr
	chkAutostart     uintptr
	chkAllowLAN      uintptr
	btnConnect       uintptr
	btnDisconnect    uintptr
	lblConnStatus    uintptr

	grpMotion   uintptr
	lblJog      uintptr
	btnHalt     uintptr
	lblGoTo     uintptr
	edTarget    uintptr
	btnMoveAbs  uintptr
	lblSync     uintptr
	edSync      uintptr
	btnSyncPos  uintptr
	btnSyncMid  uintptr
	lblSyncNote uintptr
	btnHideWin  uintptr
	btnExitApp  uintptr

	grpMotor      uintptr
	lblHoldForce  uintptr
	cbHoldForce   uintptr
	cbPdnMode     uintptr
	lblIHold      uintptr
	edIHold       uintptr
	lblIRun       uintptr
	edIRun        uintptr
	lblReverse    uintptr
	cbReverse     uintptr
	lblSpeed      uintptr
	cbSpeed       uintptr
	lblMaxStep    uintptr
	edMaxStep     uintptr
	btnApplyLimit uintptr
	lblStepSize   uintptr
	edStepSize    uintptr
	lblTempSource uintptr
	cbTempSource  uintptr
	chkTempComp   uintptr
	lblTempCoeff  uintptr
	edTempCoeff   uintptr
	lblTempDead   uintptr
	edTempDead    uintptr
	btnSaveApply  uintptr

	grpDiag      uintptr
	lblDiagStats uintptr
	chkPauseLog  uintptr
	btnClearLog  uintptr
	edLog        uintptr

	portsCache    []serialport.PortInfo
	lastLogSeq    uint64
	lastBannerSig string
	lastWinTitle  string
	lastLang      string
	wasConnected  bool

	toastMu   sync.Mutex
	toastText string
}

func rgb(r, g, b byte) uintptr {
	return uintptr(uint32(r) | (uint32(g) << 8) | (uint32(b) << 16))
}

func (a *desktopAppInstance) sc(px int) int32 {
	return int32(math.Round(float64(px) * a.scale))
}

// RunDesktopApp launches the native Windows GUI application + System Tray on a locked OS thread.
func RunDesktopApp(ctx context.Context, cfg DesktopAppConfig) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Enable Per-Monitor v2 High-DPI + Windows 10/11 Common Controls v6 Visual Styles
	if r, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3)); r == 0 {
		_, _, _ = procSetProcessDPIAware.Call()
	}
	EnableVisualStyles()
	icex := initCommonControlsEx{DwSize: uint32(unsafe.Sizeof(initCommonControlsEx{})), DwICC: 0x00004FFF}
	_, _, _ = procInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icex)))

	inst := &desktopAppInstance{
		cfg:           cfg,
		scale:         querySystemDPIScale(),
		iconGreen:     createReticleIcon(0xFF1FA89B),
		iconAmber:     createReticleIcon(0xFFD99026),
		iconSlate:     createReticleIcon(0xFF6E7F91),
		brushPanelBg:  mustBrush(0xF4, 0xF6, 0xF9),
		brushLogBg:    mustBrush(0x0D, 0x12, 0x18),
		brushBannerBg: mustBrush(0x0E, 0x15, 0x1D),
		brushCardBg:   mustBrush(0x15, 0x1F, 0x2A),
		brushTrackBg:  mustBrush(0x1E, 0x2B, 0x38),
		brushTeal:     mustBrush(0x1F, 0xA8, 0x9B),
	}
	pen, _, _ := procCreatePen.Call(0, 1, rgb(0x28, 0x38, 0x48))
	inst.penCardBorder = pen
	inst.createFonts()
	defer inst.cleanupGDI()

	activeAppMu.Lock()
	activeApp = inst
	activeAppMu.Unlock()
	defer func() {
		activeAppMu.Lock()
		activeApp = nil
		activeAppMu.Unlock()
	}()

	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	className, _ := syscall.UTF16PtrFromString(mainWindowClassName)
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(mainWndProc),
		HIcon:         inst.iconGreen,
		HCursor:       cursor,
		HbrBackground: inst.brushPanelBg,
		LpszClassName: className,
		HIconSm:       inst.iconGreen,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren)
	clientW := inst.sc(960)
	clientH := inst.sc(668)
	rc := winRect{Left: 0, Top: 0, Right: clientW, Bottom: clientH}
	_, _, _ = procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), uintptr(style), 0, 0)
	winW := rc.Right - rc.Left
	winH := rc.Bottom - rc.Top

	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	posX := (int32(scrW) - winW) / 2
	posY := (int32(scrH) - winH) / 2
	if posX < 20 {
		posX = 20
	}
	if posY < 20 {
		posY = 20
	}

	initCfg := cfg.Store.Get()
	initLang := config.EffectiveLanguage(initCfg.Language)
	titleStr := formatWindowTitle(initLang, initCfg.BindAddress, cfg.HTTPPort)
	inst.lastWinTitle = titleStr
	inst.lastLang = initLang
	winTitle, _ := syscall.UTF16PtrFromString(titleStr)
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		uintptr(style),
		uintptr(posX), uintptr(posY),
		uintptr(winW), uintptr(winH),
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %v", err)
	}
	inst.hwnd = hwnd

	// Apply Windows 10/11 dark titlebar & crisp window/taskbar icons
	var darkOne int32 = 1
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&darkOne)), 4)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, 19, uintptr(unsafe.Pointer(&darkOne)), 4)
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 1, inst.iconGreen)
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 0, inst.iconGreen)

	// Re-check per-window DPI in case primary display differs
	if wDpi, _, _ := procGetDpiForWindow.Call(hwnd); wDpi >= 96 && wDpi <= 480 {
		newScale := float64(wDpi) / 96.0
		if math.Abs(newScale-inst.scale) > 0.01 {
			inst.scale = newScale
			inst.recreateFonts()
		}
	}

	inst.buildControls()
	inst.populateInitialForm()
	inst.applyLanguageUI()

	// Register System Tray icon on the same HWND
	inst.nid = notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:             hwnd,
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: wmUserTray,
		HIcon:            inst.iconSlate,
	}
	setUTF16Fixed(inst.nid.SzTip[:], "QHY Q-Focuser Alpaca 服务运行中")
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&inst.nid)))
	defer procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&inst.nid)))

	_, _, _ = procSetTimer.Call(hwnd, timerRefreshID, 250, 0)
	defer procKillTimer.Call(hwnd, timerRefreshID)

	if !cfg.StartMinimized {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
		_, _, _ = procUpdateWindow.Call(hwnd)
		_, _, _ = procSetForegroundWindow.Call(hwnd)
	}
	inst.refreshUI()

	// Watch context cancellation
	stopDone := make(chan struct{})
	defer close(stopDone)
	go func() {
		select {
		case <-stopDone:
		case <-ctx.Done():
			_, _, _ = procPostMessageW.Call(hwnd, wmAppQuit, 0, 0)
		}
	}()

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		if msg.Message == wmKeyDown && msg.WParam == vkEscape {
			inst.triggerHaltAsync()
			continue
		}
		isDlg, _, _ := procIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&msg)))
		if isDlg == 0 {
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	return nil
}

func querySystemDPIScale() float64 {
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

func mustBrush(r, g, b byte) uintptr {
	h, _, _ := procCreateSolidBrush.Call(rgb(r, g, b))
	return h
}

func makeFont(heightPx int32, weight int32, face string) uintptr {
	facePtr, _ := syscall.UTF16PtrFromString(face)
	h, _, _ := procCreateFontW.Call(
		uintptr(-heightPx),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		1, // DEFAULT_CHARSET
		0, 0,
		5, // CLEARTYPE_QUALITY
		0,
		uintptr(unsafe.Pointer(facePtr)),
	)
	return h
}

func (a *desktopAppInstance) createFonts() {
	a.fontUI = makeFont(a.sc(13), 400, "Microsoft YaHei UI")
	a.fontUIBold = makeFont(a.sc(13), 600, "Microsoft YaHei UI")
	a.fontMono = makeFont(a.sc(12), 400, "Consolas")
	a.fontBannerPos = makeFont(a.sc(34), 700, "Consolas")
	a.fontBannerVal = makeFont(a.sc(17), 700, "Consolas")
	a.fontBannerSub = makeFont(a.sc(12), 400, "Microsoft YaHei UI")
}

func (a *desktopAppInstance) recreateFonts() {
	for _, f := range []uintptr{a.fontUI, a.fontUIBold, a.fontMono, a.fontBannerPos, a.fontBannerVal, a.fontBannerSub} {
		if f != 0 {
			_, _, _ = procDeleteObject.Call(f)
		}
	}
	a.createFonts()
}

func (a *desktopAppInstance) cleanupGDI() {
	for _, ic := range []uintptr{a.iconGreen, a.iconAmber, a.iconSlate} {
		if ic != 0 {
			_, _, _ = procDestroyIcon.Call(ic)
		}
	}
	for _, obj := range []uintptr{
		a.fontUI, a.fontUIBold, a.fontMono, a.fontBannerPos, a.fontBannerVal, a.fontBannerSub,
		a.brushPanelBg, a.brushLogBg, a.brushBannerBg, a.brushCardBg, a.brushTrackBg, a.brushTeal, a.penCardBorder,
	} {
		if obj != 0 {
			_, _, _ = procDeleteObject.Call(obj)
		}
	}
}

func (a *desktopAppInstance) addCtrl(exStyle uint32, cls, text string, style uint32, x, y, w, h int, id uintptr, font uintptr) uintptr {
	clsPtr, _ := syscall.UTF16PtrFromString(cls)
	txtPtr, _ := syscall.UTF16PtrFromString(text)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(txtPtr)),
		uintptr(wsChild|wsVisible|style),
		uintptr(a.sc(x)), uintptr(a.sc(y)),
		uintptr(a.sc(w)), uintptr(a.sc(h)),
		a.hwnd,
		id,
		0, 0,
	)
	if hwnd != 0 && font != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetFont, font, 1)
	}
	return hwnd
}

func (a *desktopAppInstance) lang() string {
	return config.EffectiveLanguage(a.cfg.Store.Get().Language)
}

func (a *desktopAppInstance) tr(zh, en string) string {
	if a.lang() == "en" {
		return en
	}
	return zh
}

func formatWindowTitle(lang, bindAddr string, port int) string {
	if lang == "en" {
		if config.IsLoopbackBind(bindAddr) {
			return fmt.Sprintf("QHY Q-Focuser (High-Precision) v1.5.1 — ASCOM Alpaca & Desktop Console  [Default Local 127.0.0.1:%d]", port)
		}
		return fmt.Sprintf("QHY Q-Focuser (High-Precision) v1.5.1 — ASCOM Alpaca & Desktop Console  [LAN Open %s:%d]", bindAddr, port)
	}
	if config.IsLoopbackBind(bindAddr) {
		return fmt.Sprintf("QHY Q-Focuser (高精度版) v1.5.1 — ASCOM Alpaca 电调服务与控制台  [默认仅本机 127.0.0.1:%d]", port)
	}
	return fmt.Sprintf("QHY Q-Focuser (高精度版) v1.5.1 — ASCOM Alpaca 电调服务与控制台  [局域网开放 %s:%d]", bindAddr, port)
}

func (a *desktopAppInstance) buildControls() {
	// === Left Column: Group 1 - Serial Connection & Network Security ===
	a.grpConn = a.addCtrl(0, "BUTTON", "", bsGroupBox, 16, 134, 452, 220, 0, a.fontUIBold)

	a.lblPortMode = a.addCtrl(0, "STATIC", "", 0, 30, 161, 68, 20, 0, a.fontUI)
	a.cbPortMode = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 100, 157, 210, 180, idCbPortMode, a.fontUI)
	comboAdd(a.cbPortMode, "自动识别 QHY (28E9:018A)", "手动锁定指定 COM 口", "内置硬件模拟器 (SIM)")
	a.btnScanPorts = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 316, 156, 68, 26, idBtnScanPorts, a.fontUI)
	a.btnLangToggle = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 390, 156, 64, 26, idBtnLangToggle, a.fontUIBold)

	a.lblDetected = a.addCtrl(0, "STATIC", "", 0, 30, 193, 68, 20, 0, a.fontUI)
	a.cbDetectedPorts = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 100, 189, 224, 220, idCbDetectedPorts, a.fontMono)
	a.lblManual = a.addCtrl(0, "STATIC", "", 0, 330, 193, 50, 20, 0, a.fontUI)
	a.edManualPort = a.addCtrl(wsExClientEdge, "EDIT", "COM16", esAutoHScroll|wsTabStop, 382, 189, 72, 24, idEdManualPort, a.fontMono)

	a.chkAutoReconnect = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 30, 219, 214, 20, idChkAutoReconnect, a.fontUI)
	a.chkAutoConnect = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 250, 219, 204, 20, idChkAutoConnect, a.fontUI)
	a.chkAutostart = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 30, 242, 424, 20, idChkAutostart, a.fontUI)
	a.chkAllowLAN = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 30, 265, 424, 20, idChkAllowLAN, a.fontUIBold)

	a.btnConnect = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 30, 292, 206, 30, idBtnConnect, a.fontUIBold)
	a.btnDisconnect = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 248, 292, 206, 30, idBtnDisconnect, a.fontUI)
	a.lblConnStatus = a.addCtrl(0, "STATIC", "", 0, 30, 328, 424, 20, idLblConnStatus, a.fontUI)

	// === Left Column: Group 2 - Motion, Halt & Sync ===
	a.grpMotion = a.addCtrl(0, "BUTTON", "", bsGroupBox, 16, 362, 452, 292, 0, a.fontUIBold)

	a.lblJog = a.addCtrl(0, "STATIC", "", 0, 30, 388, 280, 18, 0, a.fontUI)
	jogLabels := [8]string{"-1000", "-200", "-50", "-10", "+10", "+50", "+200", "+1000"}
	for i, lbl := range jogLabels {
		x := 30 + i*53
		w := 50
		if i == 7 {
			w = 53
		}
		a.addCtrl(0, "BUTTON", lbl, bsPushButton|wsTabStop, x, 410, w, 30, uintptr(idBtnJogBase+i), a.fontMono)
	}

	a.btnHalt = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 30, 450, 424, 34, idBtnHalt, a.fontUIBold)

	a.lblGoTo = a.addCtrl(0, "STATIC", "", 0, 30, 500, 208, 20, 0, a.fontUI)
	a.edTarget = a.addCtrl(wsExClientEdge, "EDIT", "5000", esAutoHScroll|wsTabStop, 242, 496, 108, 26, idEdTarget, a.fontMono)
	a.btnMoveAbs = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 358, 495, 96, 28, idBtnMoveAbs, a.fontUIBold)

	a.lblSync = a.addCtrl(0, "STATIC", "", 0, 30, 538, 176, 20, 0, a.fontUI)
	a.edSync = a.addCtrl(wsExClientEdge, "EDIT", "5000", esAutoHScroll|wsTabStop, 208, 534, 88, 26, idEdSync, a.fontMono)
	a.btnSyncPos = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 302, 533, 76, 28, idBtnSyncPos, a.fontUIBold)
	a.btnSyncMid = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 384, 533, 70, 28, idBtnSyncMid, a.fontUI)

	a.lblSyncNote = a.addCtrl(0, "STATIC", "", 0, 30, 570, 424, 36, 0, a.fontUI)

	a.btnHideWin = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 30, 614, 206, 28, idBtnHideWin, a.fontUI)
	a.btnExitApp = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 248, 614, 206, 28, idBtnExitApp, a.fontUI)

	// === Right Column: Group 3 - High-Precision Direct-Drive Motor & TempComp ===
	a.grpMotor = a.addCtrl(0, "BUTTON", "", bsGroupBox, 482, 134, 462, 272, 0, a.fontUIBold)

	a.lblHoldForce = a.addCtrl(0, "STATIC", "", 0, 496, 163, 88, 20, 0, a.fontUI)
	a.cbHoldForce = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 586, 159, 218, 160, idCbHoldForce, a.fontUI)
	comboAdd(a.cbHoldForce, "开启锁紧 (12V 防天顶溜焦)", "断电释放 (允许手拧调焦轮)")
	a.addCtrl(0, "STATIC", "PDN:", 0, 810, 163, 34, 20, 0, a.fontUI)
	a.cbPdnMode = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 846, 159, 86, 140, idCbPdnMode, a.fontMono)
	comboAdd(a.cbPdnMode, "PDN=1", "PDN=0")

	a.lblIHold = a.addCtrl(0, "STATIC", "", 0, 496, 198, 88, 20, 0, a.fontUI)
	a.edIHold = a.addCtrl(wsExClientEdge, "EDIT", "4", esAutoHScroll|wsTabStop, 586, 194, 54, 24, idEdIHold, a.fontMono)
	a.lblIRun = a.addCtrl(0, "STATIC", "", 0, 648, 198, 126, 20, 0, a.fontUI)
	a.edIRun = a.addCtrl(wsExClientEdge, "EDIT", "8", esAutoHScroll|wsTabStop, 776, 194, 54, 24, idEdIRun, a.fontMono)
	a.addCtrl(0, "STATIC", "(1-30)", 0, 836, 198, 56, 20, 0, a.fontUI)

	a.lblReverse = a.addCtrl(0, "STATIC", "", 0, 496, 232, 80, 20, 0, a.fontUI)
	a.cbReverse = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 578, 228, 182, 160, idCbReverse, a.fontUI)
	comboAdd(a.cbReverse, "标准方向 (Normal)", "硬件反向 (cmd_id:7)", "驱动坐标反向 (强制反向)")
	a.lblSpeed = a.addCtrl(0, "STATIC", "", 0, 768, 232, 38, 20, 0, a.fontUI)
	a.cbSpeed = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 808, 228, 124, 240, idCbSpeed, a.fontMono)
	comboAdd(a.cbSpeed, "1 (最快·推荐)", "2", "3", "4 (中速)", "5", "6", "7", "8 (最慢·重载)")

	a.lblMaxStep = a.addCtrl(0, "STATIC", "", 0, 496, 266, 80, 20, 0, a.fontUI)
	a.edMaxStep = a.addCtrl(wsExClientEdge, "EDIT", "100000", esAutoHScroll|wsTabStop, 578, 262, 84, 24, idEdMaxStep, a.fontMono)
	a.btnApplyLimit = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 666, 261, 72, 26, idBtnApplyLimit, a.fontUIBold)
	a.lblStepSize = a.addCtrl(0, "STATIC", "", 0, 746, 266, 68, 20, 0, a.fontUI)
	a.edStepSize = a.addCtrl(wsExClientEdge, "EDIT", "1.0", esAutoHScroll|wsTabStop, 816, 262, 116, 24, idEdStepSize, a.fontMono)

	a.lblTempSource = a.addCtrl(0, "STATIC", "", 0, 496, 300, 80, 20, 0, a.fontUI)
	a.cbTempSource = a.addCtrl(0, "COMBOBOX", "", cbsDropdownList|wsTabStop, 578, 296, 354, 160, idCbTempSource, a.fontUI)
	comboAdd(a.cbTempSource, "自动 (优先外置探头，未插探头回退芯片温度)", "仅外置温度探头 (未接报未实现)", "仅板载芯片温度")

	a.chkTempComp = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 496, 333, 136, 22, idChkTempComp, a.fontUI)
	a.lblTempCoeff = a.addCtrl(0, "STATIC", "", 0, 638, 335, 76, 20, 0, a.fontUI)
	a.edTempCoeff = a.addCtrl(wsExClientEdge, "EDIT", "0", esAutoHScroll|wsTabStop, 716, 331, 64, 24, idEdTempCoeff, a.fontMono)
	a.lblTempDead = a.addCtrl(0, "STATIC", "", 0, 788, 335, 58, 20, 0, a.fontUI)
	a.edTempDead = a.addCtrl(wsExClientEdge, "EDIT", "0.5", esAutoHScroll|wsTabStop, 848, 331, 84, 24, idEdTempDead, a.fontMono)

	a.btnSaveApply = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 496, 366, 436, 30, idBtnSaveApply, a.fontUIBold)

	// === Right Column: Group 4 - Serial JSON Diagnostics & Absorbed Frames ===
	a.grpDiag = a.addCtrl(0, "BUTTON", "", bsGroupBox, 482, 416, 462, 238, 0, a.fontUIBold)

	a.lblDiagStats = a.addCtrl(0, "STATIC", "", 0, 496, 441, 436, 20, idLblDiagStats, a.fontMono)
	a.chkPauseLog = a.addCtrl(0, "BUTTON", "", bsAutoCheckBox|wsTabStop, 496, 464, 150, 22, idChkPauseLog, a.fontUI)
	a.btnClearLog = a.addCtrl(0, "BUTTON", "", bsPushButton|wsTabStop, 840, 463, 92, 24, idBtnClearLog, a.fontUI)

	a.edLog = a.addCtrl(wsExClientEdge, "EDIT", "", esMultiline|esAutoVScroll|esReadOnly|wsVScroll, 496, 492, 436, 150, idEdLog, a.fontMono)
}

func (a *desktopAppInstance) applyLanguageUI() {
	isEn := a.lang() == "en"

	setCtrlText(a.grpConn, a.tr(
		"串口连接、端口锁定与网络监听安全 (VID 28E9:018A · 9600 8N1)",
		"Serial Link, Port Lock & Network Security (28E9:018A · 9600 8N1)",
	))
	setCtrlText(a.lblPortMode, a.tr("端口策略:", "Port Mode:"))
	if isEn {
		comboReplaceItems(a.cbPortMode, "Auto Detect QHY (28E9:018A)", "Manual Lock COM Port", "Built-in Simulator (SIM)")
	} else {
		comboReplaceItems(a.cbPortMode, "自动识别 QHY (28E9:018A)", "手动锁定指定 COM 口", "内置硬件模拟器 (SIM)")
	}
	setCtrlText(a.btnScanPorts, a.tr("刷新串口", "Rescan"))
	setCtrlText(a.btnLangToggle, a.tr("English", "中文"))
	setCtrlText(a.lblDetected, a.tr("发现端口:", "Detected:"))
	setCtrlText(a.lblManual, a.tr("指定口:", "Port:"))

	setCtrlText(a.chkAutoReconnect, a.tr("USB 瞬断后台自动静默重连", "Auto-reconnect on USB drop"))
	setCtrlText(a.chkAutoConnect, a.tr("程序启动时自动连接电调", "Auto-connect on startup"))
	setCtrlText(a.chkAutostart, a.tr("随 Windows 当前用户登录自动启动 (驻留托盘，无需管理员权限)", "Start automatically at Windows login (System Tray, no Admin)"))
	setCtrlText(a.chkAllowLAN, a.tr("允许局域网访问 (开放 0.0.0.0；默认关闭仅监听 127.0.0.1)", "Allow LAN Access (Bind 0.0.0.0; default OFF: 127.0.0.1 only)"))

	setCtrlText(a.btnConnect, a.tr("连接电调", "Connect"))
	setCtrlText(a.btnDisconnect, a.tr("断开连接", "Disconnect"))
	setCtrlText(a.lblConnStatus, a.tr(
		"就绪：可直接点击「连接电调」，或在 N.I.N.A. 3.2 中选择 ASCOM Alpaca 连接",
		"Ready: Click 'Connect' or connect via ASCOM Alpaca inside N.I.N.A. 3.2",
	))

	setCtrlText(a.grpMotion, a.tr(
		"步进微调、绝对定位与手拧位置校准 (IFocuserV3)",
		"Relative Jog, Absolute GoTo & Position Sync (IFocuserV3)",
	))
	setCtrlText(a.lblJog, a.tr("相对步进微调 (Relative Jog):", "Relative Step Jog:"))
	setCtrlText(a.btnHalt, a.tr(
		"■  紧急停止电机 HALT  (cmd_id:3 / 快捷键 Esc)",
		"■  EMERGENCY HALT MOTOR  (cmd_id:3 / Esc)",
	))
	setCtrlText(a.lblGoTo, a.tr("绝对目标步数 (GoTo):", "Target Position (GoTo):"))
	setCtrlText(a.btnMoveAbs, a.tr("移动到位", "Move To"))
	setCtrlText(a.lblSync, a.tr("重设当前位置为 (电机不动):", "Set Current Pos (No Move):"))
	setCtrlText(a.btnSyncPos, a.tr("重设位置", "Set Pos"))
	setCtrlText(a.btnSyncMid, a.tr("设为中点", "Midpoint"))
	setCtrlText(a.lblSyncNote, a.tr(
		"说明：「重设位置」直接将电调当前步数改写为指定值（cmd_id:11，电机完全不转）；点击「设为中点」可一键设为 MaxStep/2 (默认 50000)。",
		"Note: 'Set Pos' overwrites the internal step counter without moving the motor (cmd_id:11). 'Midpoint' sets position to MaxStep/2.",
	))
	setCtrlText(a.btnHideWin, a.tr("隐藏窗口到右下角托盘", "Hide Window to Tray"))
	setCtrlText(a.btnExitApp, a.tr("完全退出 Alpaca 服务", "Quit Alpaca Service"))

	setCtrlText(a.grpMotor, a.tr(
		"高精度版直驱电机 · 12V 天顶防溜焦与温补设置",
		"High-Precision Direct Drive · 12V Hold Torque & TempComp",
	))
	setCtrlText(a.lblHoldForce, a.tr("静止保持力矩:", "Hold Torque:"))
	if isEn {
		comboReplaceItems(a.cbHoldForce, "Enabled (12V Anti-Slip Lock)", "Released (Allow Manual Knob)")
	} else {
		comboReplaceItems(a.cbHoldForce, "开启锁紧 (12V 防天顶溜焦)", "断电释放 (允许手拧调焦轮)")
	}
	setCtrlText(a.lblIHold, a.tr("保持 IHOLD:", "Hold IHOLD:"))
	setCtrlText(a.lblIRun, a.tr("(0-16)  运行 IRUN:", "(0-16)  Run IRUN:"))
	setCtrlText(a.lblReverse, a.tr("电机正反转:", "Direction:"))
	if isEn {
		comboReplaceItems(a.cbReverse, "Normal Direction", "Hardware Reverse (cmd:7)", "Software Invert (Force Rev)")
		comboReplaceItems(a.cbSpeed, "1 (Fast·Rec)", "2", "3", "4 (Medium)", "5", "6", "7", "8 (Slow·Heavy)")
	} else {
		comboReplaceItems(a.cbReverse, "标准方向 (Normal)", "硬件反向 (cmd_id:7)", "驱动坐标反向 (强制反向)")
		comboReplaceItems(a.cbSpeed, "1 (最快·推荐)", "2", "3", "4 (中速)", "5", "6", "7", "8 (最慢·重载)")
	}
	setCtrlText(a.lblSpeed, a.tr("速度:", "Spd:"))
	setCtrlText(a.lblMaxStep, a.tr("软限位Max:", "MaxStep:"))
	setCtrlText(a.btnApplyLimit, a.tr("应用限位", "Set Max"))
	setCtrlText(a.lblStepSize, a.tr("步长(µm):", "Step(µm):"))
	setCtrlText(a.lblTempSource, a.tr("温度来源:", "Temp Src:"))
	if isEn {
		comboReplaceItems(a.cbTempSource,
			"Auto (External Probe first, fallback to Chip Temp)",
			"External Probe Only (error if unplugged)",
			"On-board Chip Sensor Only",
		)
	} else {
		comboReplaceItems(a.cbTempSource,
			"自动 (优先外置探头，未插探头回退芯片温度)",
			"仅外置温度探头 (未接报未实现)",
			"仅板载芯片温度",
		)
	}
	setCtrlText(a.chkTempComp, a.tr("开启驱动自动温补", "Auto TempComp"))
	setCtrlText(a.lblTempCoeff, a.tr("系数(步/°C):", "Steps/°C:"))
	setCtrlText(a.lblTempDead, a.tr("死区(°C):", "Dead(°C):"))
	setCtrlText(a.btnSaveApply, a.tr("保存并立即下发电机 / 软限位 / 温度参数", "Save & Apply Motor / Soft Limit / TempComp Settings"))

	setCtrlText(a.grpDiag, a.tr(
		"串口 JSON 收发环形日志与错位帧自动吸收诊断",
		"Serial JSON Ring Log & Out-of-Order Frame Diagnostics",
	))
	setCtrlText(a.chkPauseLog, a.tr("暂停滚动刷新", "Pause Auto-Scroll"))
	setCtrlText(a.btnClearLog, a.tr("清空日志", "Clear Log"))

	a.scanPortsUI()
	a.lastLogSeq = ^uint64(0)
	a.lastBannerSig = ""
	a.lastWinTitle = ""
	_, _, _ = procInvalidateRect.Call(a.hwnd, 0, 1)
}

func (a *desktopAppInstance) populateInitialForm() {
	cfg := a.cfg.Store.Get()

	switch cfg.PortMode {
	case "manual":
		comboSetSel(a.cbPortMode, 1)
	case "sim":
		comboSetSel(a.cbPortMode, 2)
	default:
		comboSetSel(a.cbPortMode, 0)
	}
	setCtrlText(a.edManualPort, cfg.ManualPort)
	a.scanPortsUI()

	setCheck(a.chkAutoReconnect, cfg.AutoReconnect)
	setCheck(a.chkAutoConnect, cfg.AutoConnectOnStart)
	setCheck(a.chkAllowLAN, cfg.AllowLANAccess)
	if a.cfg.Autostart != nil && a.cfg.Autostart.Supported() {
		setCheck(a.chkAutostart, a.cfg.Autostart.IsEnabled())
	}

	if cfg.HoldForceEnabled {
		comboSetSel(a.cbHoldForce, 0)
	} else {
		comboSetSel(a.cbHoldForce, 1)
	}
	if cfg.PdnMode == 0 {
		comboSetSel(a.cbPdnMode, 1)
	} else {
		comboSetSel(a.cbPdnMode, 0)
	}
	setCtrlText(a.edIHold, strconv.Itoa(cfg.HoldCurrentIHold))
	setCtrlText(a.edIRun, strconv.Itoa(cfg.HoldCurrentIRun))

	if cfg.SoftwareReverse {
		comboSetSel(a.cbReverse, 2)
	} else if cfg.Reverse {
		comboSetSel(a.cbReverse, 1)
	} else {
		comboSetSel(a.cbReverse, 0)
	}
	spIdx := cfg.Speed - 1
	if spIdx < 0 || spIdx > 7 {
		spIdx = 0
	}
	comboSetSel(a.cbSpeed, spIdx)

	setCtrlText(a.edMaxStep, strconv.Itoa(cfg.MaxStep))
	setCtrlText(a.edStepSize, strconv.FormatFloat(cfg.StepSizeMicrons, 'f', -1, 64))

	switch cfg.TemperatureSource {
	case "external":
		comboSetSel(a.cbTempSource, 1)
	case "chip":
		comboSetSel(a.cbTempSource, 2)
	default:
		comboSetSel(a.cbTempSource, 0)
	}
	setCheck(a.chkTempComp, cfg.TempCompEnabled)
	setCtrlText(a.edTempCoeff, strconv.FormatFloat(cfg.TempCompStepsPerDegC, 'f', -1, 64))
	setCtrlText(a.edTempDead, strconv.FormatFloat(cfg.TempCompThresholdDegC, 'f', -1, 64))
}

func (a *desktopAppInstance) scanPortsUI() {
	_, _, _ = procSendMessageW.Call(a.cbDetectedPorts, cbResetContent, 0, 0)
	ports, _ := a.cfg.Manager.ListPorts()
	a.portsCache = ports
	manual := strings.TrimSpace(getCtrlText(a.edManualPort))
	if len(ports) == 0 {
		comboAdd(a.cbDetectedPorts, a.tr("(未检测到串口，可在右侧手动输入)", "(No COM port detected; enter manually)"))
		comboSetSel(a.cbDetectedPorts, 0)
		return
	}
	selIdx := 0
	for i, p := range ports {
		mark := ""
		if p.IsQHYCandidate {
			mark = " ★QHY"
		}
		comboAdd(a.cbDetectedPorts, fmt.Sprintf("%s%s (%s)", p.Name, mark, p.FriendlyName))
		if strings.EqualFold(p.Name, manual) {
			selIdx = i
		}
	}
	comboSetSel(a.cbDetectedPorts, selIdx)
}

func (a *desktopAppInstance) postToast(msg string) {
	a.toastMu.Lock()
	a.toastText = msg
	a.toastMu.Unlock()
	if a.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppStatusToast, 0, 0)
	}
}

func (a *desktopAppInstance) refreshUI() {
	st := a.cfg.Manager.Snapshot()
	var discHits uint64
	if a.cfg.DiscoveryHitsFn != nil {
		discHits = a.cfg.DiscoveryHitsFn()
	}

	// Enable/disable connect & disconnect buttons
	enableCtrl(a.btnConnect, !st.Connected && !st.Connecting)
	enableCtrl(a.btnDisconnect, st.Connected || st.Reconnecting)

	// Sync target & calibration step inputs whenever link transitions into Connected
	if st.Connected && !a.wasConnected {
		posStr := strconv.Itoa(st.Position)
		setCtrlText(a.edTarget, posStr)
		setCtrlText(a.edSync, posStr)
	}
	a.wasConnected = st.Connected

	curCfg := a.cfg.Store.Get()
	curLang := config.EffectiveLanguage(curCfg.Language)
	if curLang != a.lastLang {
		a.lastLang = curLang
		a.applyLanguageUI()
	}

	// Update diagnostics line
	var diagLine string
	if curLang == "en" {
		diagLine = fmt.Sprintf("TX: %d | RX: %d | Absorbed: %d | Retry: %d | Healed: %d",
			st.Stats.TxFrames, st.Stats.RxFrames, st.Stats.AbsorbedFrames, st.Stats.RetriedCommands, st.Stats.ReconnectCount)
	} else {
		diagLine = fmt.Sprintf("TX: %d | RX: %d | 吸收: %d | 重发: %d | 自愈: %d",
			st.Stats.TxFrames, st.Stats.RxFrames, st.Stats.AbsorbedFrames, st.Stats.RetriedCommands, st.Stats.ReconnectCount)
	}
	setCtrlText(a.lblDiagStats, diagLine)

	// Update ring log if unpaused and new entries arrived
	if !getCheck(a.chkPauseLog) {
		var newest uint64
		if len(st.RecentLogs) > 0 {
			newest = st.RecentLogs[len(st.RecentLogs)-1].Seq
		}
		if newest != a.lastLogSeq {
			a.lastLogSeq = newest
			var sb strings.Builder
			if len(st.RecentLogs) == 0 {
				sb.WriteString(a.tr("等待串口通信帧...\r\n", "Waiting for serial JSON frames...\r\n"))
			} else {
				for _, item := range st.RecentLogs {
					sb.WriteString(item.Timestamp)
					sb.WriteString(" [")
					sb.WriteString(item.Direction)
					sb.WriteString("] ")
					sb.WriteString(item.Payload)
					if item.Note != "" {
						sb.WriteString("  (")
						sb.WriteString(item.Note)
						sb.WriteString(")")
					}
					sb.WriteString("\r\n")
				}
			}
			txt := sb.String()
			setCtrlText(a.edLog, txt)
			endIdx := uintptr(len(txt))
			_, _, _ = procSendMessageW.Call(a.edLog, emSetSel, endIdx, endIdx)
			_, _, _ = procSendMessageW.Call(a.edLog, emScrollCaret, 0, 0)
		}
	}

	// Keep window title & LAN opt-in checkbox synchronized with active bind address & language
	wantTitle := formatWindowTitle(curLang, curCfg.BindAddress, a.cfg.HTTPPort)
	if wantTitle != a.lastWinTitle {
		a.lastWinTitle = wantTitle
		setCtrlText(a.hwnd, wantTitle)
		setCheck(a.chkAllowLAN, curCfg.AllowLANAccess)
	}

	// Invalidate top instrument banner ONLY when visual readout values changed
	sig := fmt.Sprintf("%s|%v|%v|%v|%v|%v|%s|%s|%s|%s|%d|%d|%d|%.2f|%v|%.2f|%.2f|%.1f|%d",
		curLang, st.Connected, st.IsMoving, st.Reconnecting, st.Reverse, st.SoftwareReverse, curCfg.BindAddress,
		st.ActivePort, st.FirmwareVersion, st.BoardVersion,
		st.Position, st.TargetPosition, st.MaxStep, st.StepSizeMicrons,
		st.ExternalProbePresent, st.ExternalTempC, st.ChipTempC, st.VoltageV, discHits)
	if sig != a.lastBannerSig {
		a.lastBannerSig = sig
		bannerRc := winRect{Left: 0, Top: 0, Right: a.sc(960), Bottom: a.sc(124)}
		_, _, _ = procInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&bannerRc)), 0)
	}

	// Update System Tray icon & tooltip
	icon := a.iconSlate
	tip := fmt.Sprintf(a.tr("QHY Q-Focuser · 未连接 (Alpaca :%d)", "QHY Q-Focuser · Disconnected (Alpaca :%d)"), a.cfg.HTTPPort)
	if st.Connected {
		if st.IsMoving {
			icon = a.iconAmber
			tip = fmt.Sprintf(a.tr("QHY Q-Focuser · %s 移动中 (Pos %d)", "QHY Q-Focuser · %s Moving (Pos %d)"), st.ActivePort, st.Position)
		} else {
			icon = a.iconGreen
			tip = fmt.Sprintf(a.tr("QHY Q-Focuser · %s 已连接 (Pos %d)", "QHY Q-Focuser · %s Connected (Pos %d)"), st.ActivePort, st.Position)
		}
	} else if st.Reconnecting {
		icon = a.iconAmber
		tip = a.tr("QHY Q-Focuser · USB 静默重连中...", "QHY Q-Focuser · USB Reconnecting...")
	}
	if a.nid.HIcon != icon {
		a.nid.HIcon = icon
	}
	setUTF16Fixed(a.nid.SzTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&a.nid)))
}

func (a *desktopAppInstance) paintWindow(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var clientRc winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&clientRc)))
	bannerH := a.sc(124)

	// Fill lower control workbench background cleanly
	lowerRc := winRect{Left: 0, Top: bannerH, Right: clientRc.Right, Bottom: clientRc.Bottom}
	_, _, _ = procFillRect.Call(hdc, uintptr(unsafe.Pointer(&lowerRc)), a.brushPanelBg)

	// Double-buffer top dark instrument readout banner (zero flicker!)
	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	bmpW := clientRc.Right
	if bmpW <= 0 {
		bmpW = a.sc(960)
	}
	memBmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(bmpW), uintptr(bannerH))
	if memBmp == 0 {
		return
	}
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)
	defer func() {
		_, _, _ = procSelectObject.Call(memDC, oldBmp)
		_, _, _ = procDeleteObject.Call(memBmp)
	}()

	topRc := winRect{Left: 0, Top: 0, Right: bmpW, Bottom: bannerH}
	_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&topRc)), a.brushBannerBg)
	_, _, _ = procSetBkMode.Call(memDC, transparentBk)

	st := a.cfg.Manager.Snapshot()
	var discHits uint64
	if a.cfg.DiscoveryHitsFn != nil {
		discHits = a.cfg.DiscoveryHitsFn()
	}

	// Draw 3 rounded dark instrument cards across the header banner
	_, _, _ = procSelectObject.Call(memDC, a.brushCardBg)
	_, _, _ = procSelectObject.Call(memDC, a.penCardBorder)

	drawCard := func(x, y, w, h int) {
		_, _, _ = procRoundRect.Call(memDC, uintptr(a.sc(x)), uintptr(a.sc(y)), uintptr(a.sc(x+w)), uintptr(a.sc(y+h)), uintptr(a.sc(8)), uintptr(a.sc(8)))
	}

	// Card 1: Position & Travel Bar (x=16..340)
	drawCard(16, 12, 324, 100)
	posTitle := a.tr("当前步数 POSITION", "POSITION (STEPS)")
	if st.SoftwareReverse {
		posTitle = a.tr("当前步数 POSITION [坐标反向]", "POSITION [SW-INVERT]")
	} else if st.Reverse {
		posTitle = a.tr("当前步数 POSITION [硬件反向]", "POSITION [HW-REVERSE]")
	}
	drawText(memDC, a.fontBannerSub, rgb(0x8E, 0xA2, 0xB6), a.sc(28), a.sc(18), a.sc(216), a.sc(18), posTitle)

	if st.IsMoving {
		drawText(memDC, a.fontUIBold, rgb(0xFF, 0xCC, 0x70), a.sc(242), a.sc(18), a.sc(88), a.sc(18), a.tr("● 移动中", "● MOVING"))
	} else if st.Connected {
		drawText(memDC, a.fontUIBold, rgb(0x52, 0xDF, 0xD0), a.sc(254), a.sc(18), a.sc(76), a.sc(18), a.tr("● 静止", "● IDLE"))
	}

	posText := "---"
	if st.Connected {
		posText = strconv.Itoa(st.Position)
	}
	drawText(memDC, a.fontBannerPos, rgb(0xFF, 0xFF, 0xFF), a.sc(28), a.sc(36), a.sc(296), a.sc(40), posText)

	tgtStr := "---"
	if st.Connected {
		tgtStr = strconv.Itoa(st.TargetPosition)
	}
	subPos := fmt.Sprintf(a.tr("目标: %s   |   当量: %.2f µm   |   限位: %d", "Target: %s  |  Step: %.2f µm  |  Max: %d"),
		tgtStr, st.StepSizeMicrons, st.MaxStep)
	drawText(memDC, a.fontBannerSub, rgb(0x95, 0xA8, 0xBC), a.sc(28), a.sc(78), a.sc(300), a.sc(18), subPos)

	// Progress track
	trackRc := winRect{Left: a.sc(28), Top: a.sc(99), Right: a.sc(328), Bottom: a.sc(105)}
	_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&trackRc)), a.brushTrackBg)
	if st.Connected && st.MaxStep > 0 {
		pct := float64(st.Position) / float64(st.MaxStep)
		if pct < 0 {
			pct = 0
		} else if pct > 1 {
			pct = 1
		}
		fillW := int32(math.Round(float64(trackRc.Right-trackRc.Left) * pct))
		if fillW > 0 {
			fillRc := winRect{Left: trackRc.Left, Top: trackRc.Top, Right: trackRc.Left + fillW, Bottom: trackRc.Bottom}
			_, _, _ = procFillRect.Call(memDC, uintptr(unsafe.Pointer(&fillRc)), a.brushTeal)
		}
	}

	// Card 2: Connection & Alpaca Server Status (x=352..640)
	drawCard(352, 12, 288, 100)
	connHeadline := a.tr("○  未连接电调", "○  Disconnected")
	connColor := rgb(0x95, 0xA8, 0xBC)
	if st.Connected {
		connHeadline = fmt.Sprintf(a.tr("●  已连接 · %s", "●  Connected · %s"), st.ActivePort)
		connColor = rgb(0x52, 0xDF, 0xD0)
	} else if st.Reconnecting || st.Connecting {
		connHeadline = a.tr("●  USB 静默重连 / 握手中...", "●  Reconnecting / Handshaking...")
		connColor = rgb(0xFF, 0xCC, 0x70)
	}
	drawText(memDC, a.fontUIBold, connColor, a.sc(366), a.sc(19), a.sc(262), a.sc(22), connHeadline)

	fwInfo := fmt.Sprintf(a.tr("固件: %s   板卡: %s   MCU: %s", "FW: %s   Board: %s   MCU: %s"),
		dashIfEmpty(st.FirmwareVersion), dashIfEmpty(st.BoardVersion), dashIfEmpty(st.DeviceID))
	drawText(memDC, a.fontBannerSub, rgb(0xD0, 0xDC, 0xE8), a.sc(366), a.sc(46), a.sc(262), a.sc(18), fwInfo)

	bindAddr := a.cfg.Store.Get().BindAddress
	alpacaInfo := fmt.Sprintf(a.tr("Alpaca %s:%d (局域网已手动开启) | 发现 %d 次", "Alpaca %s:%d (LAN Enabled) | Disc: %d"),
		bindAddr, a.cfg.HTTPPort, discHits)
	alpacaColor := rgb(0xFF, 0xCC, 0x70)
	if config.IsLoopbackBind(bindAddr) {
		alpacaInfo = fmt.Sprintf(a.tr("Alpaca 127.0.0.1:%d (默认仅本机) | 发现 %d 次", "Alpaca 127.0.0.1:%d (Default Local) | Disc: %d"),
			a.cfg.HTTPPort, discHits)
		alpacaColor = rgb(0x52, 0xDF, 0xD0)
	}
	drawText(memDC, a.fontBannerSub, alpacaColor, a.sc(366), a.sc(68), a.sc(262), a.sc(18), alpacaInfo)
	drawText(memDC, a.fontBannerSub, rgb(0x63, 0x8A, 0x9E), a.sc(366), a.sc(88), a.sc(262), a.sc(18),
		a.tr("N.I.N.A. 3.2 → 电调 → ASCOM Alpaca 秒连", "N.I.N.A. 3.2 → Focuser → ASCOM Alpaca Ready"))

	// Card 3..5: Sensor Telemetry Tiles (x=652..944)
	extVal := "--"
	chipVal := "--"
	voltVal := "--"
	voltSub := a.tr("供电待检测", "Waiting")
	voltSubColor := rgb(0x8E, 0xA2, 0xB6)
	if st.Connected && st.HasTelemetry {
		if st.ExternalProbePresent {
			extVal = fmt.Sprintf("%.1f °C", st.ExternalTempC)
		} else {
			extVal = a.tr("未接探头", "No Probe")
		}
		chipVal = fmt.Sprintf("%.1f °C", st.ChipTempC)
		if st.VoltageIsRawADC {
			voltVal = a.tr("12V在线", "12V OK")
			voltSub = fmt.Sprintf(a.tr("ADC %d · 保持就绪", "ADC %d · Hold OK"), st.RawVoltageADC)
			voltSubColor = rgb(0x52, 0xDF, 0xD0)
		} else {
			voltVal = fmt.Sprintf("%.1f V", st.VoltageV)
			if st.Has12VPower {
				voltSub = a.tr("12V 保持力矩就绪", "12V Hold Ready")
				voltSubColor = rgb(0x52, 0xDF, 0xD0)
			} else {
				voltSub = a.tr("仅USB (需>11.5V)", "USB Only (<11.5V)")
				voltSubColor = rgb(0xFF, 0xCC, 0x70)
			}
		}
	}

	drawCard(652, 12, 92, 100)
	drawText(memDC, a.fontBannerSub, rgb(0x8E, 0xA2, 0xB6), a.sc(661), a.sc(20), a.sc(76), a.sc(18), a.tr("外置探头", "Ext Probe"))
	drawText(memDC, a.fontBannerVal, rgb(0xFF, 0xFF, 0xFF), a.sc(661), a.sc(48), a.sc(78), a.sc(26), extVal)
	drawText(memDC, a.fontBannerSub, rgb(0x6E, 0x82, 0x96), a.sc(661), a.sc(82), a.sc(76), a.sc(18), a.tr("o_t 传感器", "o_t Sensor"))

	drawCard(750, 12, 92, 100)
	drawText(memDC, a.fontBannerSub, rgb(0x8E, 0xA2, 0xB6), a.sc(759), a.sc(20), a.sc(76), a.sc(18), a.tr("芯片温度", "Chip Temp"))
	drawText(memDC, a.fontBannerVal, rgb(0xFF, 0xFF, 0xFF), a.sc(759), a.sc(48), a.sc(78), a.sc(26), chipVal)
	drawText(memDC, a.fontBannerSub, rgb(0x6E, 0x82, 0x96), a.sc(759), a.sc(82), a.sc(76), a.sc(18), a.tr("c_t 板载", "c_t Die"))

	drawCard(848, 12, 96, 100)
	drawText(memDC, a.fontBannerSub, rgb(0x8E, 0xA2, 0xB6), a.sc(857), a.sc(20), a.sc(80), a.sc(18), a.tr("供电电压", "12V Supply"))
	drawText(memDC, a.fontBannerVal, rgb(0xFF, 0xFF, 0xFF), a.sc(857), a.sc(48), a.sc(82), a.sc(26), voltVal)
	drawText(memDC, a.fontBannerSub, voltSubColor, a.sc(855), a.sc(82), a.sc(86), a.sc(18), voltSub)

	_, _, _ = procBitBlt.Call(hdc, 0, 0, uintptr(bmpW), uintptr(bannerH), memDC, 0, 0, srcCopy)
}

func drawText(hdc, font, color uintptr, x, y, w, h int32, text string) {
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

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func (a *desktopAppInstance) restoreAndFocusWindow() {
	if a.hwnd == 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(a.hwnd)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(a.hwnd, swRestore)
	} else {
		_, _, _ = procShowWindow.Call(a.hwnd, swShow)
	}
	_, _, _ = procSetForegroundWindow.Call(a.hwnd)
}

func (a *desktopAppInstance) triggerConnectAsync() {
	modeIdx := comboGetSel(a.cbPortMode)
	mode := "auto"
	if modeIdx == 1 {
		mode = "manual"
	} else if modeIdx == 2 {
		mode = "sim"
	}
	manualPort := strings.TrimSpace(getCtrlText(a.edManualPort))
	autoReconn := getCheck(a.chkAutoReconnect)
	autoStartConn := getCheck(a.chkAutoConnect)

	_ = a.cfg.Store.Update(func(c *config.Config) {
		c.PortMode = mode
		if manualPort != "" {
			c.ManualPort = manualPort
		}
		c.AutoReconnect = autoReconn
		c.AutoConnectOnStart = autoStartConn
	})
	setCtrlText(a.lblConnStatus, a.tr("正在打开串口并进行 Q-Focuser 版本握手...", "Opening serial port & performing Q-Focuser handshake..."))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := a.cfg.Manager.Connect(ctx); err != nil {
			a.postToast(a.tr("连接失败: ", "Connection failed: ") + err.Error())
			return
		}
		st := a.cfg.Manager.Snapshot()
		a.postToast(fmt.Sprintf(a.tr("已连接 %s (固件 %s, 当前步数 %d)", "Connected on %s (FW %s, Position %d)"),
			st.ActivePort, st.FirmwareVersion, st.Position))
	}()
}

func (a *desktopAppInstance) triggerDisconnectAsync() {
	setCtrlText(a.lblConnStatus, a.tr("正在断开电调连接...", "Disconnecting focuser..."))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.cfg.Manager.Disconnect(ctx)
		a.postToast(a.tr("已断开电调串口连接", "Disconnected from focuser"))
	}()
}

func (a *desktopAppInstance) applyBindModeAsync(allowLAN bool) {
	prevCfg := a.cfg.Store.Get()
	prevAllow := prevCfg.AllowLANAccess
	prevBind := prevCfg.BindAddress
	targetBind := "127.0.0.1"
	if allowLAN {
		targetBind = "0.0.0.0"
	}
	_ = a.cfg.Store.Update(func(c *config.Config) {
		c.AllowLANAccess = allowLAN
		c.BindAddress = targetBind
	})
	setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("正在热切换网络监听地址为 %s:%d...", "Switching network listener to %s:%d..."),
		targetBind, a.cfg.HTTPPort))

	go func() {
		if a.cfg.OnRebind != nil {
			if err := a.cfg.OnRebind(targetBind); err != nil {
				_ = a.cfg.Store.Update(func(c *config.Config) {
					c.AllowLANAccess = prevAllow
					c.BindAddress = prevBind
				})
				a.lastWinTitle = ""
				a.postToast(a.tr("切换监听地址失败: ", "Failed to rebind address: ") + err.Error())
				return
			}
		}
		if allowLAN {
			a.postToast(fmt.Sprintf(a.tr(
				"已手动开启局域网访问：正在开放监听 0.0.0.0:%d（外部主机可通过局域网连接）",
				"LAN access manually enabled: listening on 0.0.0.0:%d",
			), a.cfg.HTTPPort))
		} else {
			a.postToast(fmt.Sprintf(a.tr(
				"已恢复默认安全模式：仅监听本机 127.0.0.1:%d（局域网访问已关闭）",
				"Restored default mode: listening on 127.0.0.1:%d only (LAN access closed)",
			), a.cfg.HTTPPort))
		}
	}()
}

func (a *desktopAppInstance) triggerHaltAsync() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.cfg.Manager.Halt(ctx); err != nil {
			a.postToast(a.tr("急停提示: ", "Halt notice: ") + err.Error())
			return
		}
		a.postToast(a.tr("已发送紧急停止指令 (HALT)", "Emergency HALT sent"))
	}()
}

func (a *desktopAppInstance) directionModeFromIndex(idx int) (hwRev bool, swRev bool, label string) {
	switch idx {
	case 1:
		return true, false, a.tr("硬件反向 (cmd_id:7)", "Hardware Reverse (cmd:7)")
	case 2:
		return false, true, a.tr("驱动坐标反向 (强制反向)", "Software Invert (Force Rev)")
	default:
		return false, false, a.tr("标准方向 (Normal)", "Normal Direction")
	}
}

func (a *desktopAppInstance) handleSaveApplyMotor() {
	holdForce := comboGetSel(a.cbHoldForce) == 0
	pdnMode := 1
	if comboGetSel(a.cbPdnMode) == 1 {
		pdnMode = 0
	}
	ihold, err1 := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edIHold)))
	irun, err2 := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edIRun)))
	if err1 != nil || err2 != nil {
		setCtrlText(a.lblConnStatus, a.tr(
			"参数错误：保持电流 IHOLD (0-16) 与运行电流 IRUN (1-30) 需为整数",
			"Invalid input: IHOLD (0-16) and IRUN (1-30) must be integers",
		))
		return
	}
	hwRev, swRev, dirLabel := a.directionModeFromIndex(comboGetSel(a.cbReverse))
	speed := comboGetSel(a.cbSpeed) + 1
	if speed < 1 || speed > 8 {
		speed = 1
	}
	maxStep, err3 := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edMaxStep)))
	stepSize, err4 := strconv.ParseFloat(strings.TrimSpace(getCtrlText(a.edStepSize)), 64)
	if err3 != nil || maxStep < 1000 || err4 != nil || stepSize <= 0 {
		setCtrlText(a.lblConnStatus, a.tr(
			"参数错误：请检查 MaxStep (>=1000) 与 StepSize (>0)",
			"Invalid input: MaxStep must be >=1000 and StepSize >0",
		))
		return
	}

	tempSrc := "auto"
	switch comboGetSel(a.cbTempSource) {
	case 1:
		tempSrc = "external"
	case 2:
		tempSrc = "chip"
	}
	tempComp := getCheck(a.chkTempComp)
	tempCoeff, _ := strconv.ParseFloat(strings.TrimSpace(getCtrlText(a.edTempCoeff)), 64)
	tempDead, err5 := strconv.ParseFloat(strings.TrimSpace(getCtrlText(a.edTempDead)), 64)
	if err5 != nil || tempDead <= 0 {
		tempDead = 0.5
	}

	_ = a.cfg.Store.Update(func(c *config.Config) {
		c.StepSizeMicrons = stepSize
		c.TemperatureSource = tempSrc
		c.TempCompEnabled = tempComp
		c.TempCompStepsPerDegC = tempCoeff
		c.TempCompThresholdDegC = tempDead
	})
	_ = a.cfg.Manager.SetTempComp(tempComp)

	setCtrlText(a.lblConnStatus, a.tr(
		"正在保存并向电调下发电机、方向、软限位、保持力矩与温补参数...",
		"Saving & applying motor, direction, MaxStep, hold torque & TempComp...",
	))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := a.cfg.Manager.SetDirectionMode(ctx, hwRev, swRev); err != nil {
			a.postToast(a.tr("正反转设置失败: ", "Direction update failed: ") + err.Error())
			return
		}
		if err := a.cfg.Manager.SetMaxStep(ctx, maxStep); err != nil {
			a.postToast(a.tr("软限位设置失败: ", "MaxStep update failed: ") + err.Error())
			return
		}
		if err := a.cfg.Manager.SetSpeed(ctx, speed); err != nil {
			a.postToast(a.tr("速度设置失败: ", "Speed update failed: ") + err.Error())
			return
		}
		if err := a.cfg.Manager.SetHoldSettings(ctx, holdForce, ihold, irun, pdnMode); err != nil {
			a.postToast(a.tr("保持力矩设置失败: ", "Hold torque update failed: ") + err.Error())
			return
		}
		st := a.cfg.Manager.Snapshot()
		a.postToast(fmt.Sprintf(a.tr(
			"参数已生效：限位 %d、当前步数 %d、方向「%s」、速度 %d 档",
			"Settings applied: MaxStep %d, Pos %d, Dir '%s', Speed %d",
		), st.MaxStep, st.Position, dirLabel, speed))
	}()
}

func (a *desktopAppInstance) applyLimitAndStepSize(explicitClick bool) {
	maxStep, err1 := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edMaxStep)))
	stepSize, err2 := strconv.ParseFloat(strings.TrimSpace(getCtrlText(a.edStepSize)), 64)
	if err1 != nil || maxStep < 1000 || maxStep > 2000000 || err2 != nil || stepSize <= 0 {
		if explicitClick {
			setCtrlText(a.lblConnStatus, a.tr(
				"参数错误：软限位 MaxStep 需在 1000 ~ 2000000 之间，步长需 > 0",
				"Invalid input: MaxStep must be 1000..2000000 and Step(µm) > 0",
			))
		}
		return
	}
	cur := a.cfg.Store.Get()
	if !explicitClick && maxStep == cur.MaxStep && math.Abs(stepSize-cur.StepSizeMicrons) < 1e-6 {
		return
	}

	_ = a.cfg.Store.Update(func(c *config.Config) {
		c.StepSizeMicrons = stepSize
	})
	setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("正在应用软限位 MaxStep = %d...", "Applying MaxStep = %d..."), maxStep))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.cfg.Manager.SetMaxStep(ctx, maxStep); err != nil {
			a.postToast(a.tr("设置软限位失败: ", "Failed to set MaxStep: ") + err.Error())
			return
		}
		st := a.cfg.Manager.Snapshot()
		a.postToast(fmt.Sprintf(a.tr(
			"软限位已生效：上限 %d 步，当量 %.2f µm（当前步数保持 %d）",
			"Soft limit applied: MaxStep %d, Step %.2f µm (Position preserved at %d)",
		), st.MaxStep, st.StepSizeMicrons, st.Position))
	}()
}

func (a *desktopAppInstance) toggleLanguage() {
	next := "en"
	if a.lang() == "en" {
		next = "zh"
	}
	_ = a.cfg.Store.Update(func(c *config.Config) {
		c.Language = next
	})
	a.lastLang = next
	a.applyLanguageUI()
	a.refreshUI()
	setCtrlText(a.lblConnStatus, a.tr("已切换界面语言为：简体中文", "Switched UI language to: English"))
}

func (a *desktopAppInstance) handleControlCommand(id int, notifyCode int) {
	switch {
	case id == idOkEnter:
		focused, _, _ := procGetFocus.Call()
		switch focused {
		case a.edTarget:
			a.handleControlCommand(idBtnMoveAbs, 0)
		case a.edSync:
			a.handleControlCommand(idBtnSyncPos, 0)
		case a.edMaxStep, a.edStepSize:
			a.applyLimitAndStepSize(true)
		default:
			a.handleSaveApplyMotor()
		}

	case id == idBtnApplyLimit:
		a.applyLimitAndStepSize(true)

	case (id == idEdMaxStep || id == idEdStepSize) && notifyCode == enKillFocus:
		a.applyLimitAndStepSize(false)
	case id == idCbPortMode && notifyCode == cbnSelChange:
		modeIdx := comboGetSel(a.cbPortMode)
		mode := "auto"
		if modeIdx == 1 {
			mode = "manual"
		} else if modeIdx == 2 {
			mode = "sim"
		}
		manualPort := strings.TrimSpace(getCtrlText(a.edManualPort))
		_ = a.cfg.Store.Update(func(c *config.Config) {
			c.PortMode = mode
			if manualPort != "" {
				c.ManualPort = manualPort
			}
		})

	case id == idCbDetectedPorts && notifyCode == cbnSelChange:
		idx := comboGetSel(a.cbDetectedPorts)
		if idx >= 0 && idx < len(a.portsCache) {
			portName := a.portsCache[idx].Name
			setCtrlText(a.edManualPort, portName)
			_ = a.cfg.Store.Update(func(c *config.Config) {
				c.ManualPort = portName
			})
		}

	case id == idBtnLangToggle || id == menuToggleLang:
		a.toggleLanguage()

	case id == idCbReverse && notifyCode == cbnSelChange:
		hwRev, swRev, dirLabel := a.directionModeFromIndex(comboGetSel(a.cbReverse))
		setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("正在切换电机方向为「%s」...", "Switching motor direction to '%s'..."), dirLabel))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := a.cfg.Manager.SetDirectionMode(ctx, hwRev, swRev); err != nil {
				a.postToast(a.tr("切换电机方向失败: ", "Direction change failed: ") + err.Error())
				return
			}
			st := a.cfg.Manager.Snapshot()
			a.postToast(fmt.Sprintf(a.tr(
				"电机方向已立即切换为「%s」（当前步数 %d）",
				"Direction switched to '%s' (Position %d)",
			), dirLabel, st.Position))
		}()

	case id == idCbSpeed && notifyCode == cbnSelChange:
		speed := comboGetSel(a.cbSpeed) + 1
		if speed < 1 || speed > 8 {
			speed = 1
		}
		setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("正在切换电机速度为 %d 档...", "Switching motor speed to level %d..."), speed))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := a.cfg.Manager.SetSpeed(ctx, speed); err != nil {
				a.postToast(a.tr("切换速度档位失败: ", "Speed change failed: ") + err.Error())
				return
			}
			a.postToast(fmt.Sprintf(a.tr("电机速度档位已立即切换为 %d 档", "Motor speed switched to level %d"), speed))
		}()

	case (id == idCbHoldForce || id == idCbPdnMode) && notifyCode == cbnSelChange:
		holdForce := comboGetSel(a.cbHoldForce) == 0
		pdnMode := 1
		if comboGetSel(a.cbPdnMode) == 1 {
			pdnMode = 0
		}
		cfgCur := a.cfg.Store.Get()
		ihold := cfgCur.HoldCurrentIHold
		if v, err := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edIHold))); err == nil {
			ihold = v
		}
		irun := cfgCur.HoldCurrentIRun
		if v, err := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edIRun))); err == nil {
			irun = v
		}
		setCtrlText(a.lblConnStatus, a.tr("正在更新 12V 静止保持力矩 / PDN 设置...", "Updating 12V hold torque / PDN settings..."))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := a.cfg.Manager.SetHoldSettings(ctx, holdForce, ihold, irun, pdnMode); err != nil {
				a.postToast(a.tr("更新保持力矩失败: ", "Hold torque update failed: ") + err.Error())
				return
			}
			if holdForce {
				a.postToast(fmt.Sprintf(a.tr("静止保持力矩已开启锁紧 (PDN=%d)", "Hold torque locked (PDN=%d)"), pdnMode))
			} else {
				a.postToast(a.tr("静止保持力矩已释放，现在可手拧调焦轮粗调", "Hold torque released for manual coarse focus"))
			}
		}()

	case id == idCbTempSource && notifyCode == cbnSelChange:
		tempSrc := "auto"
		switch comboGetSel(a.cbTempSource) {
		case 1:
			tempSrc = "external"
		case 2:
			tempSrc = "chip"
		}
		_ = a.cfg.Store.Update(func(c *config.Config) {
			c.TemperatureSource = tempSrc
		})
		setCtrlText(a.lblConnStatus, a.tr("ASCOM 温度来源策略已更新", "ASCOM temperature source updated"))

	case id == idChkTempComp:
		want := getCheck(a.chkTempComp)
		_ = a.cfg.Manager.SetTempComp(want)
		if want {
			setCtrlText(a.lblConnStatus, a.tr("已开启驱动自动温度补偿", "Driver automatic TempComp enabled"))
		} else {
			setCtrlText(a.lblConnStatus, a.tr("已关闭驱动自动温度补偿", "Driver automatic TempComp disabled"))
		}

	case id == idBtnScanPorts:
		a.scanPortsUI()
		setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("串口列表已刷新，发现 %d 个候选端口", "Serial port list refreshed (%d port(s) found)"), len(a.portsCache)))

	case id == idChkAutoReconnect || id == idChkAutoConnect:
		ar := getCheck(a.chkAutoReconnect)
		ac := getCheck(a.chkAutoConnect)
		_ = a.cfg.Store.Update(func(c *config.Config) {
			c.AutoReconnect = ar
			c.AutoConnectOnStart = ac
		})

	case id == idChkAutostart:
		if a.cfg.Autostart != nil && a.cfg.Autostart.Supported() {
			want := getCheck(a.chkAutostart)
			if err := a.cfg.Autostart.SetEnabled(want); err != nil {
				setCheck(a.chkAutostart, a.cfg.Autostart.IsEnabled())
				setCtrlText(a.lblConnStatus, a.tr("设置开机启动失败: ", "Failed to update Windows startup: ")+err.Error())
			} else if want {
				setCtrlText(a.lblConnStatus, a.tr("已开启当前用户 Windows 登录自动启动", "Enabled automatic launch at Windows login"))
			} else {
				setCtrlText(a.lblConnStatus, a.tr("已关闭 Windows 登录自动启动", "Disabled automatic launch at Windows login"))
			}
		}

	case id == idChkAllowLAN:
		want := getCheck(a.chkAllowLAN)
		a.applyBindModeAsync(want)

	case id == idBtnConnect:
		a.triggerConnectAsync()

	case id == idBtnDisconnect:
		a.triggerDisconnectAsync()

	case id >= idBtnJogBase && id < idBtnJogBase+len(jogSteps):
		delta := jogSteps[id-idBtnJogBase]
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			if err := a.cfg.Manager.MoveRelative(ctx, delta); err != nil {
				a.postToast(a.tr("步进移动失败: ", "Relative jog failed: ") + err.Error())
				return
			}
			st := a.cfg.Manager.Snapshot()
			a.postToast(fmt.Sprintf(a.tr("相对步进 %+d -> 目标步数 %d", "Relative jog %+d -> Target %d"), delta, st.TargetPosition))
		}()

	case id == idBtnHalt || id == idCancelEsc:
		a.triggerHaltAsync()

	case id == idBtnMoveAbs:
		target, err := strconv.Atoi(strings.TrimSpace(getCtrlText(a.edTarget)))
		if err != nil {
			setCtrlText(a.lblConnStatus, a.tr("请输入有效的整数目标步数", "Please enter a valid integer target position"))
			return
		}
		st := a.cfg.Manager.Snapshot()
		if st.Connected && !st.IsMoving && target == st.Position {
			setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr(
				"当前电调已在步数 %d，请修改目标步数后再点击「移动到位」",
				"Focuser is already at position %d; change Target before clicking 'Move To'",
			), target))
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			if err := a.cfg.Manager.Move(ctx, target); err != nil {
				a.postToast(a.tr("绝对移动失败: ", "Absolute move failed: ") + err.Error())
				return
			}
			a.postToast(fmt.Sprintf(a.tr("开始移动到目标步数 %d", "Moving to target position %d"), target))
		}()

	case id == idBtnSyncPos || id == idBtnSyncMid:
		var pos int
		if id == idBtnSyncMid {
			pos = a.cfg.Store.Get().MaxStep / 2
			setCtrlText(a.edSync, strconv.Itoa(pos))
		} else {
			var err error
			pos, err = strconv.Atoi(strings.TrimSpace(getCtrlText(a.edSync)))
			if err != nil {
				setCtrlText(a.lblConnStatus, a.tr("请输入有效的整数指定步数（例如 50000 或 0）", "Please enter a valid integer position (e.g. 50000 or 0)"))
				return
			}
		}
		setCtrlText(a.lblConnStatus, fmt.Sprintf(a.tr("正在将电调当前位置重设为 %d（电机不转动）...", "Setting current focuser position to %d (no motor movement)..."), pos))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := a.cfg.Manager.SyncPosition(ctx, pos); err != nil {
				a.postToast(a.tr("重设当前位置失败: ", "Set current position failed: ") + err.Error())
				return
			}
			if a.hwnd != 0 {
				_, _, _ = procPostMessageW.Call(a.hwnd, wmAppSyncInputs, uintptr(pos), 0)
			}
			a.postToast(fmt.Sprintf(a.tr("已将当前位置重设为 %d（cmd_id:11，电机未移动）", "Current position set to %d (cmd_id:11, motor did not move)"), pos))
		}()

	case id == idBtnSaveApply:
		a.handleSaveApplyMotor()

	case id == idBtnClearLog:
		a.cfg.Manager.ClearLogs()
		a.lastLogSeq = ^uint64(0)
		a.refreshUI()

	case id == idBtnHideWin:
		_, _, _ = procShowWindow.Call(a.hwnd, swHide)

	case id == idBtnExitApp || id == menuExit:
		if a.cfg.OnRequestExit != nil {
			go a.cfg.OnRequestExit()
		}
		_, _, _ = procDestroyWindow.Call(a.hwnd)

	case id == menuShowWindow:
		a.restoreAndFocusWindow()

	case id == menuToggleConn:
		st := a.cfg.Manager.Snapshot()
		if st.Connected || st.Reconnecting {
			a.triggerDisconnectAsync()
		} else {
			a.triggerConnectAsync()
		}

	case id == menuHalt:
		a.triggerHaltAsync()

	case id == menuAutostart:
		if a.cfg.Autostart != nil {
			next := !a.cfg.Autostart.IsEnabled()
			_ = a.cfg.Autostart.SetEnabled(next)
			setCheck(a.chkAutostart, a.cfg.Autostart.IsEnabled())
		}

	case id == menuAllowLAN:
		next := !a.cfg.Store.Get().AllowLANAccess
		setCheck(a.chkAllowLAN, next)
		a.applyBindModeAsync(next)

	case id == menuOpenFolder:
		_ = OpenFolder(a.cfg.ConfigPath)
	}
}

func (a *desktopAppInstance) showTrayContextMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	st := a.cfg.Manager.Snapshot()
	statusLine := fmt.Sprintf(a.tr("QHY Q-Focuser [未连接 · Alpaca :%d]", "QHY Q-Focuser [Disconnected · Alpaca :%d]"), a.cfg.HTTPPort)
	connLabel := a.tr("立即连接电调", "Connect Focuser")
	if st.Connected {
		statusLine = fmt.Sprintf(a.tr("QHY Q-Focuser [%s · 步数 %d]", "QHY Q-Focuser [%s · Pos %d]"), st.ActivePort, st.Position)
		connLabel = a.tr("断开电调连接", "Disconnect Focuser")
	} else if st.Reconnecting {
		statusLine = a.tr("QHY Q-Focuser [USB 自动重连中...]", "QHY Q-Focuser [USB Auto-Reconnecting...]")
		connLabel = a.tr("停止重连并断开", "Stop Reconnecting & Disconnect")
	}

	appendMenuItem(hMenu, mfString|mfGrayed, 0, statusLine)
	appendMenuItem(hMenu, mfSeparator, 0, "")
	appendMenuItem(hMenu, mfString, menuShowWindow, a.tr("打开主控制窗口", "Show Control Window"))
	appendMenuItem(hMenu, mfString, menuToggleConn, connLabel)
	if st.Connected {
		appendMenuItem(hMenu, mfString, menuHalt, a.tr("紧急停止电机 (Halt)", "Emergency Halt Motor"))
	}
	appendMenuItem(hMenu, mfSeparator, 0, "")
	lanFlags := uint32(mfString)
	if a.cfg.Store.Get().AllowLANAccess {
		lanFlags |= mfChecked
	}
	appendMenuItem(hMenu, lanFlags, menuAllowLAN, a.tr("允许局域网访问 (开放 0.0.0.0；默认仅 127.0.0.1)", "Allow LAN Access (Bind 0.0.0.0; default 127.0.0.1)"))
	if a.cfg.Autostart != nil && a.cfg.Autostart.Supported() {
		flags := uint32(mfString)
		if a.cfg.Autostart.IsEnabled() {
			flags |= mfChecked
		}
		appendMenuItem(hMenu, flags, menuAutostart, a.tr("开机自动启动 (当前用户)", "Start Automatically at Windows Login"))
	}
	appendMenuItem(hMenu, mfString, menuToggleLang, a.tr("Switch Language to English", "切换界面语言为中文"))
	appendMenuItem(hMenu, mfString, menuOpenFolder, a.tr("打开配置文件所在目录", "Open Configuration Folder"))
	appendMenuItem(hMenu, mfSeparator, 0, "")
	appendMenuItem(hMenu, mfString, menuExit, a.tr("退出 Q-Focuser Alpaca 服务", "Quit Q-Focuser Alpaca Service"))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(a.hwnd)
	_, _, _ = procTrackPopupMenu.Call(hMenu, tpmRightButton|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
}

func mainWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeAppMu.Lock()
	inst := activeApp
	activeAppMu.Unlock()

	switch msg {
	case wmEraseBkgnd:
		return 1

	case wmPaint:
		if inst != nil {
			inst.paintWindow(hwnd)
			return 0
		}

	case wmCtlColorStatic, wmCtlColorBtn:
		if inst != nil {
			hdc := wParam
			if lParam != 0 && lParam == inst.edLog {
				_, _, _ = procSetTextColor.Call(hdc, rgb(0x8E, 0xF0, 0xE5))
				_, _, _ = procSetBkColor.Call(hdc, rgb(0x0D, 0x12, 0x18))
				return inst.brushLogBg
			}
			_, _, _ = procSetTextColor.Call(hdc, rgb(0x1B, 0x24, 0x30))
			_, _, _ = procSetBkColor.Call(hdc, rgb(0xF4, 0xF6, 0xF9))
			return inst.brushPanelBg
		}

	case wmCtlColorEdit:
		if inst != nil && lParam != 0 && lParam == inst.edLog {
			hdc := wParam
			_, _, _ = procSetTextColor.Call(hdc, rgb(0x8E, 0xF0, 0xE5))
			_, _, _ = procSetBkColor.Call(hdc, rgb(0x0D, 0x12, 0x18))
			return inst.brushLogBg
		}

	case wmTimer:
		if inst != nil && wParam == timerRefreshID {
			inst.refreshUI()
			return 0
		}

	case wmCommand:
		if inst != nil {
			id := int(wParam & 0xFFFF)
			notify := int((wParam >> 16) & 0xFFFF)
			inst.handleControlCommand(id, notify)
			return 0
		}

	case wmUserTray:
		if inst != nil {
			ev := uint32(lParam & 0xFFFF)
			switch ev {
			case wmLButtonDblClk, wmLButtonUp:
				inst.restoreAndFocusWindow()
				return 0
			case wmRButtonUp, wmContextMenu:
				inst.showTrayContextMenu()
				return 0
			}
		}

	case wmAppShowWindow:
		if inst != nil {
			inst.restoreAndFocusWindow()
			return 0
		}

	case wmAppStatusToast:
		if inst != nil {
			inst.toastMu.Lock()
			t := inst.toastText
			inst.toastMu.Unlock()
			setCtrlText(inst.lblConnStatus, t)
			inst.refreshUI()
			return 0
		}

	case wmAppSyncInputs:
		if inst != nil {
			posStr := strconv.Itoa(int(wParam))
			setCtrlText(inst.edTarget, posStr)
			setCtrlText(inst.edSync, posStr)
			return 0
		}

	case wmClose:
		// Closing the desktop control window hides it to the system tray so N.I.N.A.'s
		// ASCOM Alpaca focuser link continues running uninterrupted during imaging!
		_, _, _ = procShowWindow.Call(hwnd, swHide)
		return 0

	case wmAppQuit:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0

	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// --- Win32 Control Helpers ---

func comboAdd(hwnd uintptr, items ...string) {
	for _, s := range items {
		u16, _ := syscall.UTF16PtrFromString(s)
		_, _, _ = procSendMessageW.Call(hwnd, cbAddString, 0, uintptr(unsafe.Pointer(u16)))
	}
}

func comboReplaceItems(hwnd uintptr, items ...string) {
	if hwnd == 0 {
		return
	}
	sel := comboGetSel(hwnd)
	_, _, _ = procSendMessageW.Call(hwnd, cbResetContent, 0, 0)
	comboAdd(hwnd, items...)
	if sel >= 0 && sel < len(items) {
		comboSetSel(hwnd, sel)
	} else if len(items) > 0 {
		comboSetSel(hwnd, 0)
	}
}

func comboSetSel(hwnd uintptr, index int) {
	_, _, _ = procSendMessageW.Call(hwnd, cbSetCurSel, uintptr(index), 0)
}

func comboGetSel(hwnd uintptr) int {
	r, _, _ := procSendMessageW.Call(hwnd, cbGetCurSel, 0, 0)
	return int(int32(r))
}

func setCheck(hwnd uintptr, checked bool) {
	var state uintptr
	if checked {
		state = bstChecked
	}
	_, _, _ = procSendMessageW.Call(hwnd, bmSetCheck, state, 0)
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

func appendMenuItem(hMenu uintptr, flags uint32, id uintptr, label string) {
	var ptr uintptr
	if flags&mfSeparator == 0 {
		u16, _ := syscall.UTF16PtrFromString(label)
		ptr = uintptr(unsafe.Pointer(u16))
	}
	_, _, _ = procAppendMenuW.Call(hMenu, uintptr(flags), id, ptr)
}

func setUTF16Fixed(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	u := syscall.StringToUTF16(s)
	if len(u) >= len(dst) {
		copy(dst, u[:len(dst)-1])
		dst[len(dst)-1] = 0
	} else {
		copy(dst, u)
	}
}

func createReticleIcon(argbColor uint32) uintptr {
	const size = 32
	hdr := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       size,
		BiHeight:      -size,
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0,
	}
	var bitsPtr *uint32
	hbmColor, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if hbmColor == 0 || bitsPtr == nil {
		fallback, _, _ := procLoadIconW.Call(0, idiApplication)
		return fallback
	}
	defer procDeleteObject.Call(hbmColor)

	pixels := unsafe.Slice(bitsPtr, size*size)
	bgDark := uint32(0xEB10161C)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - 15.5
			dy := float64(y) - 15.5
			distSq := dx*dx + dy*dy
			switch {
			case distSq <= 210 && distSq >= 132:
				pixels[y*size+x] = argbColor
			case distSq < 132 && distSq > 16:
				if (x >= 15 && x <= 16 && (y <= 9 || y >= 22)) || (y >= 15 && y <= 16 && (x <= 9 || x >= 22)) {
					pixels[y*size+x] = argbColor
				} else {
					pixels[y*size+x] = bgDark
				}
			case distSq <= 16:
				pixels[y*size+x] = argbColor
			default:
				pixels[y*size+x] = 0x00000000
			}
		}
	}

	maskBytes := make([]byte, (size*size)/8)
	hbmMask, _, _ := procCreateBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&maskBytes[0])))
	if hbmMask != 0 {
		defer procDeleteObject.Call(hbmMask)
	}

	ii := iconInfo{
		FIcon:    1,
		HbmMask:  hbmMask,
		HbmColor: hbmColor,
	}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if hIcon == 0 {
		fallback, _, _ := procLoadIconW.Call(0, idiApplication)
		return fallback
	}
	return hIcon
}
