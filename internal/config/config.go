package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	CurrentSchemaVersion    = 3
	InstalledModeMarkerFile = ".installed-mode"
	AppDataSubdir           = "QHYQFocuserAlpaca"
)

// Config holds persistent runtime, serial, motor, and ASCOM Alpaca settings.
type Config struct {
	SchemaVersion    int    `json:"schema_version"`
	Language         string `json:"language"` // "auto" | "zh" | "en"
	HTTPPort         int    `json:"http_port"`
	AllowLANAccess   bool   `json:"allow_lan_access"` // default false: listen on 127.0.0.1 only unless manually enabled
	BindAddress      string `json:"bind_address"`
	DiscoveryEnabled bool   `json:"discovery_enabled"`
	DiscoveryPort    int    `json:"discovery_port"`
	DeviceUniqueID   string `json:"device_unique_id"`
	DeviceName       string `json:"device_name"`
	Location         string `json:"location"`

	// Serial transport & auto-discovery
	PortMode                string `json:"port_mode"`   // "auto" | "manual" | "sim"
	ManualPort              string `json:"manual_port"` // e.g. "COM16"
	TargetVID               string `json:"target_vid"`  // "28E9"
	TargetPID               string `json:"target_pid"`  // "018A"
	BaudRate                int    `json:"baud_rate"`   // 9600
	DtrEnable               bool   `json:"dtr_enable"`  // false by default to avoid MCU reset
	RtsEnable               bool   `json:"rts_enable"`  // false by default
	OpenSettleMs            int    `json:"open_settle_ms"`
	DrainWindowMs           int    `json:"drain_window_ms"`
	InterCommandGapMs       int    `json:"inter_command_gap_ms"`
	CommandTimeoutMs        int    `json:"command_timeout_ms"`
	SubTimeoutKickMs        int    `json:"sub_timeout_kick_ms"`
	NewlineKickOnSubTimeout bool   `json:"newline_kick_on_sub_timeout"`
	MaxRetries              int    `json:"max_retries"`
	AutoReconnect           bool   `json:"auto_reconnect"`
	AutoConnectOnStart      bool   `json:"auto_connect_on_start"`

	// Focuser mechanical & High-Precision motor configuration
	MaxStep               int     `json:"max_step"`
	MaxIncrement          int     `json:"max_increment"`
	StepSizeMicrons       float64 `json:"step_size_microns"`
	Reverse               bool    `json:"reverse"`
	SoftwareReverse       bool    `json:"software_reverse"`
	Speed                 int     `json:"speed"`                    // 1 (fastest) .. 8 (slowest)
	HoldForceEnabled      bool    `json:"hold_force_enabled"`       // cmd_id 12 force (12V zenith anti-slip)
	HoldCurrentIHold      int     `json:"hold_current_ihold"`       // cmd_id 16 ihold (0..16)
	HoldCurrentIRun       int     `json:"hold_current_irun"`        // cmd_id 16 irun (0..30)
	PdnMode               int     `json:"pdn_mode"`                 // cmd_id 19 pdn_d (0..1)
	TcoolThreshold        int     `json:"tcool_threshold"`          // cmd_id 17 tcool (0 = skip)
	StallGuardThreshold   int     `json:"stallguard_threshold"`     // cmd_id 18 sgthrs (0 = skip)
	TemperatureSource     string  `json:"temperature_source"`       // "auto" | "external" | "chip"
	TempCompEnabled       bool    `json:"temp_comp_enabled"`        // IFocuserV3 TempComp
	TempCompStepsPerDegC  float64 `json:"temp_comp_steps_per_degc"` // steps / °C
	TempCompThresholdDegC float64 `json:"temp_comp_threshold_degc"` // deadband °C (default 0.5)
}

func Default() Config {
	return Config{
		SchemaVersion:           CurrentSchemaVersion,
		Language:                "auto",
		HTTPPort:                32323,
		AllowLANAccess:          false,
		BindAddress:             "127.0.0.1",
		DiscoveryEnabled:        true,
		DiscoveryPort:           32227,
		DeviceUniqueID:          newUUIDv4(),
		DeviceName:              "QHY Q-Focuser (High-Precision)",
		Location:                "Observatory / Local Host",
		PortMode:                "auto",
		ManualPort:              "COM16",
		TargetVID:               "28E9",
		TargetPID:               "018A",
		BaudRate:                9600,
		DtrEnable:               false,
		RtsEnable:               false,
		OpenSettleMs:            300,
		DrainWindowMs:           80,
		InterCommandGapMs:       65,
		CommandTimeoutMs:        1600,
		SubTimeoutKickMs:        650,
		NewlineKickOnSubTimeout: false,
		MaxRetries:              3,
		AutoReconnect:           true,
		AutoConnectOnStart:      false,
		MaxStep:                 100000,
		MaxIncrement:            100000,
		StepSizeMicrons:         1.0,
		Reverse:                 false,
		Speed:                   1,
		HoldForceEnabled:        true,
		HoldCurrentIHold:        4,
		HoldCurrentIRun:         8,
		PdnMode:                 1,
		TcoolThreshold:          0,
		StallGuardThreshold:     0,
		TemperatureSource:       "auto",
		TempCompEnabled:         false,
		TempCompStepsPerDegC:    0.0,
		TempCompThresholdDegC:   0.5,
	}
}

func (c *Config) Normalize() {
	switch strings.ToLower(strings.TrimSpace(c.Language)) {
	case "zh", "zh-cn", "zh-tw", "zh-hk", "cn":
		c.Language = "zh"
	case "en", "en-us", "en-gb":
		c.Language = "en"
	default:
		c.Language = "auto"
	}
	if c.HTTPPort < 0 || c.HTTPPort > 65535 {
		c.HTTPPort = 32323
	}
	ba := strings.TrimSpace(c.BindAddress)
	switch {
	case ba == "" || strings.EqualFold(ba, "localhost"):
		c.BindAddress = "127.0.0.1"
	default:
		c.BindAddress = ba
	}
	if c.DiscoveryPort <= 0 || c.DiscoveryPort > 65535 {
		c.DiscoveryPort = 32227
	}
	if strings.TrimSpace(c.DeviceUniqueID) == "" {
		c.DeviceUniqueID = newUUIDv4()
	}
	if strings.TrimSpace(c.DeviceName) == "" {
		c.DeviceName = "QHY Q-Focuser (High-Precision)"
	}
	switch strings.ToLower(strings.TrimSpace(c.PortMode)) {
	case "manual":
		c.PortMode = "manual"
	case "sim":
		c.PortMode = "sim"
	default:
		c.PortMode = "auto"
	}
	mp := strings.TrimSpace(c.ManualPort)
	if strings.HasPrefix(strings.ToUpper(mp), "COM") {
		c.ManualPort = strings.ToUpper(mp)
	} else if mp != "" {
		c.ManualPort = mp
	}
	c.TargetVID = strings.ToUpper(strings.TrimSpace(c.TargetVID))
	if c.TargetVID == "" {
		c.TargetVID = "28E9"
	}
	c.TargetPID = strings.ToUpper(strings.TrimSpace(c.TargetPID))
	if c.TargetPID == "" {
		c.TargetPID = "018A"
	}
	if c.BaudRate <= 0 {
		c.BaudRate = 9600
	}
	if c.OpenSettleMs < 0 {
		c.OpenSettleMs = 0
	} else if c.OpenSettleMs > 5000 {
		c.OpenSettleMs = 5000
	}
	if c.DrainWindowMs < 0 {
		c.DrainWindowMs = 0
	} else if c.DrainWindowMs > 2000 {
		c.DrainWindowMs = 2000
	}
	if c.InterCommandGapMs < 0 {
		c.InterCommandGapMs = 0
	} else if c.InterCommandGapMs > 1000 {
		c.InterCommandGapMs = 1000
	}
	if c.CommandTimeoutMs < 100 {
		c.CommandTimeoutMs = 100
	} else if c.CommandTimeoutMs > 10000 {
		c.CommandTimeoutMs = 10000
	}
	if c.SubTimeoutKickMs < 20 {
		c.SubTimeoutKickMs = 20
	}
	// Migrate legacy v1 config files where 150ms newline-kick caused FW 20230710 rx_buf collisions
	if c.SchemaVersion < 2 {
		c.NewlineKickOnSubTimeout = false
		if c.CommandTimeoutMs == 1200 {
			c.CommandTimeoutMs = 1600
		}
		if c.SubTimeoutKickMs == 150 {
			c.SubTimeoutKickMs = 650
		}
		if c.InterCommandGapMs == 0 {
			c.InterCommandGapMs = 65
		}
	}
	// Migrate pre-v1.5.1 (schema < 3) configs so 127.0.0.1 is strictly the default mode;
	// LAN access (0.0.0.0) must be explicitly opted into by the user.
	if c.SchemaVersion < 3 {
		c.AllowLANAccess = false
		c.BindAddress = "127.0.0.1"
	}
	c.SchemaVersion = CurrentSchemaVersion

	if !c.AllowLANAccess {
		c.BindAddress = "127.0.0.1"
	} else if c.BindAddress == "" || IsLoopbackBind(c.BindAddress) {
		c.BindAddress = "0.0.0.0"
	}
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	} else if c.MaxRetries > 10 {
		c.MaxRetries = 10
	}
	if c.MaxStep < 1000 {
		c.MaxStep = 1000
	} else if c.MaxStep > 2000000 {
		c.MaxStep = 2000000
	}
	if c.MaxIncrement < 1 || c.MaxIncrement > c.MaxStep {
		c.MaxIncrement = c.MaxStep
	}
	if c.StepSizeMicrons <= 0 {
		c.StepSizeMicrons = 1.0
	}
	if c.SoftwareReverse {
		// Prevent double-inversion: SoftwareReverse inverts step coordinates while keeping hardware rev=0
		c.Reverse = false
	}
	if c.Speed < 1 {
		c.Speed = 1
	} else if c.Speed > 8 {
		c.Speed = 8
	}
	if c.HoldCurrentIHold < 0 {
		c.HoldCurrentIHold = 0
	} else if c.HoldCurrentIHold > 16 {
		c.HoldCurrentIHold = 16
	}
	if c.HoldCurrentIRun < 1 {
		c.HoldCurrentIRun = 1
	} else if c.HoldCurrentIRun > 30 {
		c.HoldCurrentIRun = 30
	}
	if c.PdnMode != 0 && c.PdnMode != 1 {
		c.PdnMode = 1
	}
	switch strings.ToLower(strings.TrimSpace(c.TemperatureSource)) {
	case "external":
		c.TemperatureSource = "external"
	case "chip":
		c.TemperatureSource = "chip"
	default:
		c.TemperatureSource = "auto"
	}
	if c.TempCompThresholdDegC <= 0.05 {
		c.TempCompThresholdDegC = 0.5
	}
}

type Store struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

// AppDataConfigPath returns the per-user roaming AppData configuration path
// (e.g. %APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json on Windows) so updates never overwrite settings.
func AppDataConfigPath() string {
	if appData, err := os.UserConfigDir(); err == nil && appData != "" {
		return filepath.Join(appData, AppDataSubdir, "qfocuser-alpaca.json")
	}
	return ""
}

func ResolveDefaultPath(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		// When installed via QHY-QFocuser-Setup.exe (.installed-mode marker present),
		// store user settings in %APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json for clean future upgrades.
		if _, merr := os.Stat(filepath.Join(dir, InstalledModeMarkerFile)); merr == nil {
			if ap := AppDataConfigPath(); ap != "" {
				return ap
			}
		}
		candidate := filepath.Join(dir, "qfocuser-alpaca.json")
		if isDirWritable(dir) {
			return candidate
		}
	}
	if ap := AppDataConfigPath(); ap != "" {
		return ap
	}
	return "qfocuser-alpaca.json"
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".qfocuser-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func LoadOrCreate(path string) (*Store, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		cfg.Normalize()
		s := &Store{path: path, cfg: cfg}
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
		return s, nil
	}
	cfg.SchemaVersion = 0 // Legacy v1 files omit schema_version; ensure migration fires
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.Normalize()
	s := &Store{path: path, cfg: cfg}
	_ = s.saveLocked()
	return s, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	fn(&next)
	next.Normalize()
	s.cfg = next
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	raw, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		// On Windows os.Rename may fail if target is locked momentarily; fallback to direct write
		_ = os.Remove(s.path)
		if err2 := os.Rename(tmp, s.path); err2 != nil {
			_ = os.Remove(tmp)
			return os.WriteFile(s.path, append(raw, '\n'), 0o644)
		}
	}
	return nil
}

// EffectiveLanguage returns "zh" or "en", resolving "auto" against the OS UI language.
func EffectiveLanguage(pref string) string {
	p := strings.ToLower(strings.TrimSpace(pref))
	switch {
	case strings.HasPrefix(p, "zh") || p == "cn":
		return "zh"
	case strings.HasPrefix(p, "en"):
		return "en"
	default:
		return DetectSystemLanguage()
	}
}

// IsLoopbackBind returns true when addr restricts listening to the local machine (127.0.0.1 / localhost).
func IsLoopbackBind(addr string) bool {
	s := strings.TrimSpace(addr)
	return s == "127.0.0.1" || strings.EqualFold(s, "localhost") || s == "::1"
}

func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "9b73d8e0-5c41-4a9b-8f12-28e9018af0c0"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	)
}
