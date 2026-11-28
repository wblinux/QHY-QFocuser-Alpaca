//go:build !windows

package platform

import (
	"context"
	"errors"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
)

type WindowsAutostart struct{}

func NewAutostartController(extraArgs ...string) *WindowsAutostart { return &WindowsAutostart{} }
func (a *WindowsAutostart) Supported() bool                        { return false }
func (a *WindowsAutostart) IsEnabled() bool                        { return false }
func (a *WindowsAutostart) SetEnabled(bool) error                  { return errors.New("windows only") }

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

func AttachParentConsole() {}

func AcquireSingleInstance(port int) (func(), bool) {
	return func() {}, false
}

func FocusExistingWindow() bool {
	return false
}

func TerminateLegacyProcesses() int {
	return 0
}

func RequestShowMainWindow() bool {
	return false
}

func RunDesktopApp(ctx context.Context, cfg DesktopAppConfig) error {
	<-ctx.Done()
	return nil
}
