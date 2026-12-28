package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
)

// Standard ASCOM Alpaca Error Numbers (0x400 .. 0xFFF).
const (
	ErrCodeSuccess              = 0
	ErrCodeNotImplemented       = 0x400 // 1024
	ErrCodeInvalidValue         = 0x401 // 1025
	ErrCodeValueNotSet          = 0x402 // 1026
	ErrCodeNotConnected         = 0x407 // 1031
	ErrCodeInvalidWhileParked   = 0x408 // 1032
	ErrCodeInvalidWhileSlaved   = 0x409 // 1033
	ErrCodeInvalidOperation     = 0x40B // 1035
	ErrCodeActionNotImplemented = 0x40C // 1036
	ErrCodeDriverBase           = 0x500 // 1280
)

const DriverVersion = "1.5.1"

// AutostartController allows the Web Console to query/toggle Windows logon autostart cleanly.
type AutostartController interface {
	Supported() bool
	IsEnabled() bool
	SetEnabled(enable bool) error
}

type noopAutostart struct{}

func (noopAutostart) Supported() bool        { return false }
func (noopAutostart) IsEnabled() bool        { return false }
func (noopAutostart) SetEnabled(bool) error  { return errors.New("autostart only supported on Windows") }

type methodResponse struct {
	ClientTransactionID uint32 `json:"ClientTransactionID"`
	ServerTransactionID uint32 `json:"ServerTransactionID"`
	ErrorNumber         int    `json:"ErrorNumber"`
	ErrorMessage        string `json:"ErrorMessage"`
}

type valueResponse[T any] struct {
	Value               T      `json:"Value"`
	ClientTransactionID uint32 `json:"ClientTransactionID"`
	ServerTransactionID uint32 `json:"ServerTransactionID"`
	ErrorNumber         int    `json:"ErrorNumber"`
	ErrorMessage        string `json:"ErrorMessage"`
}

type statePair struct {
	Name  string `json:"Name"`
	Value any    `json:"Value"`
}

type serverDescription struct {
	ServerName          string `json:"ServerName"`
	Manufacturer        string `json:"Manufacturer"`
	ManufacturerVersion string `json:"ManufacturerVersion"`
	Location            string `json:"Location"`
}

type configuredDevice struct {
	DeviceName   string `json:"DeviceName"`
	DeviceType   string `json:"DeviceType"`
	DeviceNumber int    `json:"DeviceNumber"`
	UniqueID     string `json:"UniqueID"`
}

// Server exposes ASCOM Alpaca Management API, IFocuserV3/V4 REST API, Setup UI, and Local Web Console API.
type Server struct {
	store             *config.Store
	mgr               *focuser.Manager
	uiHandler         http.Handler
	autostart         AutostartController
	discoveryFunc     func() uint64
	raiseWindowHook   func() bool
	rebindHook        func(bindAddr string) error
	serverTxID        atomic.Uint32
}

func NewServer(store *config.Store, mgr *focuser.Manager, uiHandler http.Handler) *Server {
	return &Server{
		store:     store,
		mgr:       mgr,
		uiHandler: uiHandler,
		autostart: noopAutostart{},
	}
}

func (s *Server) SetAutostartController(ac AutostartController) {
	if ac != nil {
		s.autostart = ac
	}
}

func (s *Server) SetDiscoveryHitsProvider(fn func() uint64) {
	s.discoveryFunc = fn
}

// SetNativeWindowRaiseHook registers a callback to pop up the native Windows desktop GUI
// whenever N.I.N.A. or another ASCOM client opens /setup/v1/focuser/0/setup on localhost.
func (s *Server) SetNativeWindowRaiseHook(fn func() bool) {
	s.raiseWindowHook = fn
}

func (s *Server) SetEndpointRebindHook(fn func(bindAddr string) error) {
	s.rebindHook = fn
}

func (s *Server) nextServerTxID() uint32 {
	return s.serverTxID.Add(1)
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.route)
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// 1. Local Web Console API (/api/local/...)
	if strings.HasPrefix(path, "/api/local/") {
		s.handleLocalAPI(w, r)
		return
	}

	// 2. ASCOM Alpaca Management REST API (/management/...)
	if strings.HasPrefix(strings.ToLower(path), "/management/") {
		if path != strings.ToLower(path) {
			http.Error(w, "ASCOM Alpaca management URL path must be lowercase", http.StatusBadRequest)
			return
		}
		s.handleManagement(w, r)
		return
	}

	// 3. ASCOM Alpaca Device REST API (/api/v1/...)
	if strings.HasPrefix(strings.ToLower(path), "/api/") {
		if path != strings.ToLower(path) {
			http.Error(w, "ASCOM Alpaca device URL path must be lowercase", http.StatusBadRequest)
			return
		}
		s.handleDeviceAPI(w, r)
		return
	}

	// 4. ASCOM Alpaca Setup HTML routes (/setup, /setup/v1/focuser/0/setup)
	if path == "/setup" || path == "/setup/" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		s.serveSetupPage(w, r)
		return
	}
	if strings.HasPrefix(strings.ToLower(path), "/setup/") {
		if path != strings.ToLower(path) {
			http.Error(w, "Invalid setup URL casing", http.StatusForbidden)
			return
		}
		if path == "/setup/v1/focuser/0/setup" {
			s.serveSetupPage(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html><body><h1>403 Unsupported ASCOM Device Setup Path</h1></body></html>"))
		return
	}

	// 5. Root & static UI assets
	if s.uiHandler != nil {
		s.uiHandler.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) serveSetupPage(w http.ResponseWriter, r *http.Request) {
	// If running as a native Windows desktop application and N.I.N.A. invokes Setup on localhost,
	// immediately bring the native Windows GUI window to the foreground!
	if s.raiseWindowHook != nil && isLoopbackRequest(r.RemoteAddr) && r.URL.Query().Get("web") != "1" {
		if s.raiseWindowHook() {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>QHY Q-Focuser</title></head>` +
				`<body style="background:#0f1720;color:#e6edf3;font-family:Segoe UI,Microsoft YaHei UI,sans-serif;padding:32px;text-align:center">` +
				`<h2>已在桌面唤起 QHY Q-Focuser Windows 控制程序窗口</h2>` +
				`<p style="color:#95a4b3">您可以直接关闭此浏览器标签页，在桌面窗口中操作电调。</p>` +
				`<script>setTimeout(function(){window.close();},400);</script></body></html>`))
			return
		}
	}
	if s.uiHandler == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>QHY Q-Focuser Alpaca Setup</body></html>"))
		return
	}
	r2 := r.Clone(r.Context())
	uCopy := *r.URL
	uCopy.Path = "/"
	r2.URL = &uCopy
	s.uiHandler.ServeHTTP(w, r2)
}

func isLoopbackRequest(remoteAddr string) bool {
	host := remoteAddr
	if idx := strings.LastIndex(remoteAddr, ":"); idx > 0 {
		host = strings.Trim(remoteAddr[:idx], "[]")
	}
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func (s *Server) handleManagement(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Management API only accepts HTTP GET", http.StatusBadRequest)
		return
	}
	params, clientTxID, ok := parseAlpacaParams(w, r)
	if !ok {
		return
	}
	_ = params

	cfg := s.store.Get()
	switch r.URL.Path {
	case "/management/apiversions":
		writeValueJSON(w, clientTxID, s.nextServerTxID(), []int{1}, 0, "")
	case "/management/v1/description":
		writeValueJSON(w, clientTxID, s.nextServerTxID(), serverDescription{
			ServerName:          "QHY Q-Focuser High-Precision Alpaca Server",
			Manufacturer:        "Independent Astro Drivers",
			ManufacturerVersion: DriverVersion,
			Location:            cfg.Location,
		}, 0, "")
	case "/management/v1/configureddevices":
		writeValueJSON(w, clientTxID, s.nextServerTxID(), []configuredDevice{
			{
				DeviceName:   cfg.DeviceName,
				DeviceType:   "Focuser",
				DeviceNumber: 0,
				UniqueID:     cfg.DeviceUniqueID,
			},
		}, 0, "")
	default:
		http.Error(w, "Unknown Alpaca Management endpoint", http.StatusBadRequest)
	}
}

func (s *Server) handleDeviceAPI(w http.ResponseWriter, r *http.Request) {
	// Expected path pattern: /api/v1/focuser/0/<method>
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "v1" {
		http.Error(w, "Invalid Alpaca API path structure", http.StatusBadRequest)
		return
	}
	devType := parts[2]
	devNumStr := parts[3]
	method := parts[4]

	if devType != "focuser" {
		http.Error(w, fmt.Sprintf("Unsupported ASCOM device type %q", devType), http.StatusBadRequest)
		return
	}
	devNum, err := strconv.Atoi(devNumStr)
	if err != nil || devNum != 0 {
		http.Error(w, fmt.Sprintf("Invalid Focuser device number %q (only device 0 is configured)", devNumStr), http.StatusBadRequest)
		return
	}

	params, clientTxID, ok := parseAlpacaParams(w, r)
	if !ok {
		return
	}
	serverTxID := s.nextServerTxID()
	cfg := s.store.Get()
	snap := s.mgr.Snapshot()

	switch method {
	// --- Common ASCOM Device Members ---
	case "connect":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		s.mgr.ConnectAsync()
		writeMethodJSON(w, clientTxID, serverTxID, 0, "")

	case "disconnect":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		s.mgr.DisconnectAsync()
		writeMethodJSON(w, clientTxID, serverTxID, 0, "")

	case "connecting":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, snap.Connecting, 0, "")

	case "connected":
		switch r.Method {
		case http.MethodGet:
			writeValueJSON(w, clientTxID, serverTxID, snap.Connected, 0, "")
		case http.MethodPut:
			val, ok := getParamCaseInsensitive(params, "Connected")
			if !ok {
				http.Error(w, "Missing required parameter Connected", http.StatusBadRequest)
				return
			}
			wantConn, err := parseStrictBool(val)
			if err != nil {
				http.Error(w, "Invalid boolean value for Connected", http.StatusBadRequest)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
			defer cancel()
			if wantConn {
				if err := s.mgr.Connect(ctx); err != nil {
					writeMethodJSON(w, clientTxID, serverTxID, ErrCodeDriverBase, err.Error())
					return
				}
			} else {
				if err := s.mgr.Disconnect(ctx); err != nil {
					writeMethodJSON(w, clientTxID, serverTxID, ErrCodeDriverBase, err.Error())
					return
				}
			}
			writeMethodJSON(w, clientTxID, serverTxID, 0, "")
		default:
			http.Error(w, "Method Not Allowed", http.StatusBadRequest)
		}

	case "description":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "Standalone High-Reliability Direct Serial Driver for QHY Q-Focuser (High-Precision)", 0, "")

	case "driverinfo":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		info := fmt.Sprintf("QHY Q-Focuser High-Precision Alpaca Driver v%s (GD32 CDC JSON stream framer + idx state machine)", DriverVersion)
		writeValueJSON(w, clientTxID, serverTxID, info, 0, "")

	case "driverversion":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, DriverVersion, 0, "")

	case "interfaceversion":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		// InterfaceVersion 4 (IFocuserV4, full superset of IFocuserV3 with Connect/Disconnect/Connecting/DeviceState)
		writeValueJSON(w, clientTxID, serverTxID, 4, 0, "")

	case "name":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, cfg.DeviceName, 0, "")

	case "supportedactions":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, []string{
			"SyncPosition",
			"SetPosition",
			"SetHoldForce",
			"SetHoldCurrent",
			"SetReverse",
			"SetSpeed",
		}, 0, "")

	case "action":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		actName, ok := getParamCaseInsensitive(params, "Action")
		if !ok {
			http.Error(w, "Missing Action parameter", http.StatusBadRequest)
			return
		}
		actParam, _ := getParamCaseInsensitive(params, "Parameters")
		s.handleCustomAction(w, r.Context(), clientTxID, serverTxID, actName, actParam)

	case "commandblind":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		writeMethodJSON(w, clientTxID, serverTxID, ErrCodeNotImplemented, "CommandBlind is not implemented")

	case "commandbool":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, false, ErrCodeNotImplemented, "CommandBool is not implemented")

	case "commandstring":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeNotImplemented, "CommandString is not implemented")

	case "devicestate":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		var states []statePair
		if snap.Connected {
			states = append(states,
				statePair{Name: "IsMoving", Value: snap.IsMoving},
				statePair{Name: "Position", Value: snap.Position},
			)
			if snap.EffectiveTempValid {
				states = append(states, statePair{Name: "Temperature", Value: snap.EffectiveTempC})
			}
		}
		ts := snap.LastUpdatedUTC
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		states = append(states, statePair{Name: "TimeStamp", Value: ts.UTC().Format("2006-01-02T15:04:05.0000000Z")})
		writeValueJSON(w, clientTxID, serverTxID, states, 0, "")

	// --- IFocuserV3 / IFocuserV4 Specific Members ---
	case "absolute":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, true, 0, "")

	case "ismoving":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		if !snap.Connected {
			writeValueJSON(w, clientTxID, serverTxID, false, ErrCodeNotConnected, "Focuser is not connected")
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, snap.IsMoving, 0, "")

	case "maxincrement":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, cfg.MaxIncrement, 0, "")

	case "maxstep":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, cfg.MaxStep, 0, "")

	case "position":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		if !snap.Connected {
			writeValueJSON(w, clientTxID, serverTxID, 0, ErrCodeNotConnected, "Focuser is not connected")
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, snap.Position, 0, "")

	case "stepsize":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, cfg.StepSizeMicrons, 0, "")

	case "tempcompavailable":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, true, 0, "")

	case "tempcomp":
		switch r.Method {
		case http.MethodGet:
			if !snap.Connected {
				writeValueJSON(w, clientTxID, serverTxID, false, ErrCodeNotConnected, "Focuser is not connected")
				return
			}
			writeValueJSON(w, clientTxID, serverTxID, cfg.TempCompEnabled, 0, "")
		case http.MethodPut:
			val, ok := getParamCaseInsensitive(params, "TempComp")
			if !ok {
				http.Error(w, "Missing required parameter TempComp", http.StatusBadRequest)
				return
			}
			enable, err := parseStrictBool(val)
			if err != nil {
				http.Error(w, "Invalid boolean value for TempComp", http.StatusBadRequest)
				return
			}
			if !snap.Connected {
				writeMethodJSON(w, clientTxID, serverTxID, ErrCodeNotConnected, "Focuser is not connected")
				return
			}
			if err := s.mgr.SetTempComp(enable); err != nil {
				writeMethodJSON(w, clientTxID, serverTxID, ErrCodeDriverBase, err.Error())
				return
			}
			writeMethodJSON(w, clientTxID, serverTxID, 0, "")
		default:
			http.Error(w, "Method Not Allowed", http.StatusBadRequest)
		}

	case "temperature":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		if !snap.Connected {
			writeValueJSON(w, clientTxID, serverTxID, 0.0, ErrCodeNotConnected, "Focuser is not connected")
			return
		}
		tVal, err := s.mgr.EffectiveTemperature()
		if err != nil {
			if errors.Is(err, focuser.ErrTemperatureUnavailable) {
				writeValueJSON(w, clientTxID, serverTxID, 0.0, ErrCodeNotImplemented, "External temperature probe is not plugged in (switch temperature source to Auto or Chip)")
				return
			}
			writeValueJSON(w, clientTxID, serverTxID, 0.0, ErrCodeDriverBase, err.Error())
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, tVal, 0, "")

	case "move":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		posStr, ok := getParamCaseInsensitive(params, "Position")
		if !ok {
			http.Error(w, "Missing required parameter Position", http.StatusBadRequest)
			return
		}
		target, err := strconv.Atoi(strings.TrimSpace(posStr))
		if err != nil {
			http.Error(w, "Invalid integer for Position", http.StatusBadRequest)
			return
		}
		if !snap.Connected {
			writeMethodJSON(w, clientTxID, serverTxID, ErrCodeNotConnected, "Focuser is not connected")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := s.mgr.Move(ctx, target); err != nil {
			if errors.Is(err, focuser.ErrInvalidValue) {
				writeMethodJSON(w, clientTxID, serverTxID, ErrCodeInvalidValue, err.Error())
				return
			}
			if errors.Is(err, focuser.ErrNotConnected) {
				writeMethodJSON(w, clientTxID, serverTxID, ErrCodeNotConnected, err.Error())
				return
			}
			writeMethodJSON(w, clientTxID, serverTxID, ErrCodeDriverBase, err.Error())
			return
		}
		writeMethodJSON(w, clientTxID, serverTxID, 0, "")

	case "halt":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		if !snap.Connected {
			writeMethodJSON(w, clientTxID, serverTxID, ErrCodeNotConnected, "Focuser is not connected")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.mgr.Halt(ctx); err != nil {
			writeMethodJSON(w, clientTxID, serverTxID, ErrCodeDriverBase, err.Error())
			return
		}
		writeMethodJSON(w, clientTxID, serverTxID, 0, "")

	default:
		http.Error(w, fmt.Sprintf("Unknown Focuser method %q", method), http.StatusBadRequest)
	}
}

func (s *Server) handleCustomAction(w http.ResponseWriter, ctx context.Context, clientTxID, serverTxID uint32, actName, actParam string) {
	switch strings.ToLower(strings.TrimSpace(actName)) {
	case "syncposition", "sync", "setposition", "setcurrentposition", "resetposition", "focusersync":
		pos, err := parseSyncPositionParam(actParam)
		if err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeInvalidValue, err.Error())
			return
		}
		actionCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if err := s.mgr.SyncPosition(actionCtx, pos); err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", mapFocuserErr(err), err.Error())
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "ok", 0, "")

	case "setholdforce":
		enable, err := parseStrictBool(actParam)
		if err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeInvalidValue, "Parameters must be true/false")
			return
		}
		cfg := s.store.Get()
		if err := s.mgr.SetHoldSettings(ctx, enable, cfg.HoldCurrentIHold, cfg.HoldCurrentIRun, cfg.PdnMode); err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", mapFocuserErr(err), err.Error())
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "ok", 0, "")

	case "setreverse":
		rev, err := parseStrictBool(actParam)
		if err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeInvalidValue, "Parameters must be true/false")
			return
		}
		if err := s.mgr.SetReverse(ctx, rev); err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", mapFocuserErr(err), err.Error())
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "ok", 0, "")

	case "setspeed":
		sp, err := strconv.Atoi(strings.TrimSpace(actParam))
		if err != nil || sp < 1 || sp > 8 {
			writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeInvalidValue, "Speed must be 1..8")
			return
		}
		if err := s.mgr.SetSpeed(ctx, sp); err != nil {
			writeValueJSON(w, clientTxID, serverTxID, "", mapFocuserErr(err), err.Error())
			return
		}
		writeValueJSON(w, clientTxID, serverTxID, "ok", 0, "")

	default:
		writeValueJSON(w, clientTxID, serverTxID, "", ErrCodeActionNotImplemented, fmt.Sprintf("Action %q is not supported", actName))
	}
}

func parseSyncPositionParam(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New(`Parameters must be integer position or JSON {"position": N}`)
	}
	if strings.HasPrefix(s, "{") {
		var obj struct {
			Position *int `json:"position"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err != nil || obj.Position == nil {
			return 0, errors.New(`Parameters JSON must contain integer field "position"`)
		}
		return *obj.Position, nil
	}
	pos, err := strconv.Atoi(s)
	if err != nil {
		return 0, errors.New(`Parameters must be integer position or JSON {"position": N}`)
	}
	return pos, nil
}

func mapFocuserErr(err error) int {
	if errors.Is(err, focuser.ErrNotConnected) {
		return ErrCodeNotConnected
	}
	if errors.Is(err, focuser.ErrInvalidValue) {
		return ErrCodeInvalidValue
	}
	if errors.Is(err, focuser.ErrBusyMoving) {
		return ErrCodeInvalidOperation
	}
	return ErrCodeDriverBase
}

// --- Local Web Console JSON Endpoints (/api/local/...) ---

func (s *Server) handleLocalAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/api/local/state":
		if r.Method != http.MethodGet {
			writeLocalErr(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		ports, _ := s.mgr.ListPorts()
		var discHits uint64
		if s.discoveryFunc != nil {
			discHits = s.discoveryFunc()
		}
		curCfg := s.store.Get()
		writeLocalJSON(w, http.StatusOK, map[string]any{
			"ok":                  true,
			"driver_version":      DriverVersion,
			"config_path":         s.store.Path(),
			"config":              curCfg,
			"effective_language":  config.EffectiveLanguage(curCfg.Language),
			"state":               s.mgr.Snapshot(),
			"ports":               ports,
			"discovery_hits":      discHits,
			"autostart_supported": s.autostart.Supported(),
			"autostart_enabled":   s.autostart.IsEnabled(),
		})

	case "/api/local/ports/scan":
		ports, err := s.mgr.ListPorts()
		if err != nil {
			writeLocalErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "ports": ports})

	case "/api/local/connect":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req struct {
			PortMode   *string `json:"port_mode"`
			ManualPort *string `json:"manual_port"`
		}
		_ = decodeJSONBody(r, &req)
		if req.PortMode != nil || req.ManualPort != nil {
			_ = s.store.Update(func(c *config.Config) {
				if req.PortMode != nil {
					c.PortMode = *req.PortMode
				}
				if req.ManualPort != nil {
					c.ManualPort = *req.ManualPort
				}
			})
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := s.mgr.Connect(ctx); err != nil {
			writeLocalErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.mgr.Snapshot()})

	case "/api/local/disconnect":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.mgr.Disconnect(ctx); err != nil {
			writeLocalErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.mgr.Snapshot()})

	case "/api/local/move":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req struct {
			Target   *int `json:"target"`
			Relative *int `json:"relative"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var err error
		if req.Target != nil {
			err = s.mgr.Move(ctx, *req.Target)
		} else if req.Relative != nil {
			err = s.mgr.MoveRelative(ctx, *req.Relative)
		} else {
			writeLocalErr(w, http.StatusBadRequest, "target or relative required")
			return
		}
		if err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.mgr.Snapshot()})

	case "/api/local/halt":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.mgr.Halt(ctx); err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.mgr.Snapshot()})

	case "/api/local/sync":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req struct {
			Position int `json:"position"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.mgr.SyncPosition(ctx, req.Position); err != nil {
			if errors.Is(err, focuser.ErrBusyMoving) {
				writeLocalErr(w, http.StatusConflict, err.Error())
				return
			}
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.mgr.Snapshot()})

	case "/api/local/motor":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req struct {
			Reverse          *bool `json:"reverse"`
			SoftwareReverse  *bool `json:"software_reverse"`
			Speed            *int  `json:"speed"`
			HoldForceEnabled *bool `json:"hold_force_enabled"`
			HoldCurrentIHold *int  `json:"hold_current_ihold"`
			HoldCurrentIRun  *int  `json:"hold_current_irun"`
			PdnMode          *int  `json:"pdn_mode"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if req.Reverse != nil || req.SoftwareReverse != nil {
			cur := s.store.Get()
			hwRev := cur.Reverse
			swRev := cur.SoftwareReverse
			if req.Reverse != nil {
				hwRev = *req.Reverse
			}
			if req.SoftwareReverse != nil {
				swRev = *req.SoftwareReverse
			}
			if err := s.mgr.SetDirectionMode(ctx, hwRev, swRev); err != nil {
				writeLocalErr(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		if req.Speed != nil {
			if err := s.mgr.SetSpeed(ctx, *req.Speed); err != nil {
				writeLocalErr(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		if req.HoldForceEnabled != nil || req.HoldCurrentIHold != nil || req.HoldCurrentIRun != nil || req.PdnMode != nil {
			cur := s.store.Get()
			hf := cur.HoldForceEnabled
			if req.HoldForceEnabled != nil {
				hf = *req.HoldForceEnabled
			}
			ih := cur.HoldCurrentIHold
			if req.HoldCurrentIHold != nil {
				ih = *req.HoldCurrentIHold
			}
			ir := cur.HoldCurrentIRun
			if req.HoldCurrentIRun != nil {
				ir = *req.HoldCurrentIRun
			}
			pdn := cur.PdnMode
			if req.PdnMode != nil {
				pdn = *req.PdnMode
			}
			if err := s.mgr.SetHoldSettings(ctx, hf, ih, ir, pdn); err != nil {
				writeLocalErr(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.store.Get(), "state": s.mgr.Snapshot()})

	case "/api/local/settings":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req struct {
			Language              *string  `json:"language"`
			AllowLANAccess        *bool    `json:"allow_lan_access"`
			BindAddress           *string  `json:"bind_address"`
			PortMode              *string  `json:"port_mode"`
			ManualPort            *string  `json:"manual_port"`
			MaxStep               *int     `json:"max_step"`
			MaxIncrement          *int     `json:"max_increment"`
			StepSizeMicrons       *float64 `json:"step_size_microns"`
			TemperatureSource     *string  `json:"temperature_source"`
			TempCompEnabled       *bool    `json:"temp_comp_enabled"`
			TempCompStepsPerDegC  *float64 `json:"temp_comp_steps_per_degc"`
			TempCompThresholdDegC *float64 `json:"temp_comp_threshold_degc"`
			AutoReconnect         *bool    `json:"auto_reconnect"`
			AutoConnectOnStart    *bool    `json:"auto_connect_on_start"`
			AutostartEnabled      *bool    `json:"autostart_enabled"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeLocalErr(w, http.StatusBadRequest, err.Error())
			return
		}
		prevBind := s.store.Get().BindAddress
		err := s.store.Update(func(c *config.Config) {
			if req.Language != nil {
				c.Language = *req.Language
			}
			if req.AllowLANAccess != nil {
				c.AllowLANAccess = *req.AllowLANAccess
				if *req.AllowLANAccess {
					c.BindAddress = "0.0.0.0"
				} else {
					c.BindAddress = "127.0.0.1"
				}
			} else if req.BindAddress != nil {
				c.BindAddress = *req.BindAddress
				c.AllowLANAccess = !config.IsLoopbackBind(*req.BindAddress)
			}
			if req.PortMode != nil {
				c.PortMode = *req.PortMode
			}
			if req.ManualPort != nil {
				c.ManualPort = *req.ManualPort
			}
			if req.StepSizeMicrons != nil {
				c.StepSizeMicrons = *req.StepSizeMicrons
			}
			if req.TemperatureSource != nil {
				c.TemperatureSource = *req.TemperatureSource
			}
			if req.TempCompEnabled != nil {
				c.TempCompEnabled = *req.TempCompEnabled
			}
			if req.TempCompStepsPerDegC != nil {
				c.TempCompStepsPerDegC = *req.TempCompStepsPerDegC
			}
			if req.TempCompThresholdDegC != nil {
				c.TempCompThresholdDegC = *req.TempCompThresholdDegC
			}
			if req.AutoReconnect != nil {
				c.AutoReconnect = *req.AutoReconnect
			}
			if req.AutoConnectOnStart != nil {
				c.AutoConnectOnStart = *req.AutoConnectOnStart
			}
		})
		if err != nil {
			writeLocalErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if req.MaxStep != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			if err := s.mgr.SetMaxStep(ctx, *req.MaxStep); err != nil {
				writeLocalErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if req.MaxIncrement != nil {
			_ = s.store.Update(func(c *config.Config) { c.MaxIncrement = *req.MaxIncrement })
		}
		if req.TempCompEnabled != nil {
			_ = s.mgr.SetTempComp(*req.TempCompEnabled)
		}
		if req.AutostartEnabled != nil && s.autostart.Supported() {
			if aerr := s.autostart.SetEnabled(*req.AutostartEnabled); aerr != nil {
				writeLocalErr(w, http.StatusInternalServerError, aerr.Error())
				return
			}
		}
		newCfg := s.store.Get()
		writeLocalJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"config":             newCfg,
			"effective_language": config.EffectiveLanguage(newCfg.Language),
			"state":              s.mgr.Snapshot(),
			"autostart_enabled":  s.autostart.IsEnabled(),
		})
		if (req.AllowLANAccess != nil || req.BindAddress != nil) && newCfg.BindAddress != prevBind && s.rebindHook != nil {
			go func(target string) {
				time.Sleep(40 * time.Millisecond)
				_ = s.rebindHook(target)
			}(newCfg.BindAddress)
		}

	case "/api/local/logs/clear":
		if r.Method != http.MethodPost {
			writeLocalErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		s.mgr.ClearLogs()
		writeLocalJSON(w, http.StatusOK, map[string]any{"ok": true})

	default:
		writeLocalErr(w, http.StatusNotFound, "unknown local endpoint")
	}
}

func parseAlpacaParams(w http.ResponseWriter, r *http.Request) (url.Values, uint32, bool) {
	var vals url.Values
	if r.Method == http.MethodGet {
		vals = r.URL.Query()
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err != nil {
			http.Error(w, "Failed to read request body", http.StatusBadRequest)
			return nil, 0, false
		}
		parsed, err := url.ParseQuery(string(body))
		if err != nil {
			http.Error(w, "Invalid form-urlencoded body", http.StatusBadRequest)
			return nil, 0, false
		}
		// Fallback: merge query params if a client sent ClientID/ClientTransactionID on URL
		for k, v := range r.URL.Query() {
			if _, exists := parsed[k]; !exists {
				parsed[k] = v
			}
		}
		vals = parsed
	}

	var clientTxID uint32
	if rawTx, ok := getParamCaseInsensitive(vals, "ClientTransactionID"); ok && strings.TrimSpace(rawTx) != "" {
		u, err := strconv.ParseUint(strings.TrimSpace(rawTx), 10, 32)
		if err != nil {
			http.Error(w, "Invalid ClientTransactionID (must be uint32)", http.StatusBadRequest)
			return nil, 0, false
		}
		clientTxID = uint32(u)
	}
	if rawCID, ok := getParamCaseInsensitive(vals, "ClientID"); ok && strings.TrimSpace(rawCID) != "" {
		if _, err := strconv.ParseUint(strings.TrimSpace(rawCID), 10, 32); err != nil {
			http.Error(w, "Invalid ClientID (must be uint32)", http.StatusBadRequest)
			return nil, 0, false
		}
	}
	return vals, clientTxID, true
}

func getParamCaseInsensitive(vals url.Values, target string) (string, bool) {
	for k, v := range vals {
		if strings.EqualFold(k, target) && len(v) > 0 {
			return v[0], true
		}
	}
	return "", false
}

func parseStrictBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, errors.New("invalid boolean")
	}
}

func requireMethod(w http.ResponseWriter, r *http.Request, want string) bool {
	if r.Method != want {
		http.Error(w, fmt.Sprintf("HTTP %s required", want), http.StatusBadRequest)
		return false
	}
	return true
}

func writeMethodJSON(w http.ResponseWriter, clientTxID, serverTxID uint32, errNum int, errMsg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(methodResponse{
		ClientTransactionID: clientTxID,
		ServerTransactionID: serverTxID,
		ErrorNumber:         errNum,
		ErrorMessage:        errMsg,
	})
}

func writeValueJSON[T any](w http.ResponseWriter, clientTxID, serverTxID uint32, val T, errNum int, errMsg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(valueResponse[T]{
		Value:               val,
		ClientTransactionID: clientTxID,
		ServerTransactionID: serverTxID,
		ErrorNumber:         errNum,
		ErrorMessage:        errMsg,
	})
}

func decodeJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	return json.Unmarshal(data, dst)
}

func writeLocalJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeLocalErr(w http.ResponseWriter, code int, msg string) {
	writeLocalJSON(w, code, map[string]any{"ok": false, "error": msg})
}
