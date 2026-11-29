package config

import (
	"os"
	"path/filepath"
	"testing"
)

func osWriteFileForTest(p string, b []byte) error {
	return os.WriteFile(p, b, 0o644)
}

func TestConfig_DefaultsSaveLoadAndNormalize(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "qfocuser-alpaca.json")

	store, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate failed: %v", err)
	}
	snap := store.Get()
	if snap.HTTPPort != 32323 || snap.DiscoveryPort != 32227 {
		t.Fatalf("unexpected default ports: %+v", snap)
	}
	if snap.DeviceUniqueID == "" {
		t.Fatalf("expected generated DeviceUniqueID")
	}
	if snap.DtrEnable || snap.RtsEnable {
		t.Fatalf("DTR and RTS must default to false to avoid GD32 reset glitches")
	}

	err = store.Update(func(c *Config) {
		c.PortMode = "manual"
		c.ManualPort = "com16"
		c.HoldCurrentIHold = 99 // should clamp to 16
		c.HoldCurrentIRun = 50  // should clamp to 30
		c.Speed = 0             // should clamp to 1
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	reloaded, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	got := reloaded.Get()
	if got.ManualPort != "COM16" || got.HoldCurrentIHold != 16 || got.HoldCurrentIRun != 30 || got.Speed != 1 {
		t.Fatalf("unexpected normalized reload: %+v", got)
	}
	if got.DeviceUniqueID != snap.DeviceUniqueID {
		t.Fatalf("DeviceUniqueID did not persist across reload")
	}
}

func TestConfig_MigrateLegacyV1DisablesNewlineKick(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "qfocuser-alpaca.json")
	// Simulate a v1.0.0 config file on disk (no schema_version, newline_kick_on_sub_timeout=true, sub_timeout_kick_ms=150)
	legacy := `{"http_port":32323,"newline_kick_on_sub_timeout":true,"sub_timeout_kick_ms":150,"command_timeout_ms":1200}`
	if err := osWriteFileForTest(cfgPath, []byte(legacy)); err != nil {
		t.Fatalf("write legacy cfg: %v", err)
	}
	store, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate migrated: %v", err)
	}
	got := store.Get()
	if got.NewlineKickOnSubTimeout {
		t.Fatalf("expected legacy v1 NewlineKickOnSubTimeout=true to migrate to false")
	}
	if got.SchemaVersion != CurrentSchemaVersion || got.CommandTimeoutMs != 1600 || got.InterCommandGapMs != 65 {
		t.Fatalf("unexpected migrated config: %+v", got)
	}
}

func TestConfig_LanguageNormalizeAndEffective(t *testing.T) {
	cfg := Default()
	if cfg.Language != "auto" {
		t.Fatalf("expected default Language=auto, got %q", cfg.Language)
	}
	if EffectiveLanguage("en-US") != "en" || EffectiveLanguage("zh-CN") != "zh" {
		t.Fatalf("unexpected EffectiveLanguage resolution")
	}
	cfg.Language = "EN-US"
	cfg.Normalize()
	if cfg.Language != "en" {
		t.Fatalf("expected normalized Language=en, got %q", cfg.Language)
	}
	cfg.Language = "zh-CN"
	cfg.Normalize()
	if cfg.Language != "zh" {
		t.Fatalf("expected normalized Language=zh, got %q", cfg.Language)
	}
}

func TestConfig_DefaultLoopbackAndSchemaV3Migration(t *testing.T) {
	// 1. Fresh Default() must be 127.0.0.1 with AllowLANAccess=false
	def := Default()
	if def.AllowLANAccess || def.BindAddress != "127.0.0.1" {
		t.Fatalf("expected Default() to enforce 127.0.0.1 (AllowLANAccess=false), got %+v", def)
	}

	// 2. Existing schema v2 file with bind_address=0.0.0.0 must migrate to 127.0.0.1 default mode
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "qfocuser-alpaca.json")
	v2Raw := `{"schema_version":2,"http_port":32323,"bind_address":"0.0.0.0"}`
	if err := osWriteFileForTest(cfgPath, []byte(v2Raw)); err != nil {
		t.Fatalf("write v2 cfg: %v", err)
	}
	store, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate v2->v3: %v", err)
	}
	got := store.Get()
	if got.SchemaVersion != 3 || got.AllowLANAccess || got.BindAddress != "127.0.0.1" {
		t.Fatalf("expected schema v2 0.0.0.0 config to migrate to 127.0.0.1 default mode, got %+v", got)
	}

	// 3. Explicit manual opt-in to LAN access persists across reload
	if err := store.Update(func(c *Config) { c.AllowLANAccess = true }); err != nil {
		t.Fatalf("enable LAN: %v", err)
	}
	reloaded, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("reload v3: %v", err)
	}
	gotLAN := reloaded.Get()
	if !gotLAN.AllowLANAccess || gotLAN.BindAddress != "0.0.0.0" {
		t.Fatalf("expected explicit AllowLANAccess=true -> 0.0.0.0 to persist, got %+v", gotLAN)
	}
}
