package platform

import (
	"os/exec"
	"path/filepath"
	"runtime"
)

// OpenURL launches the system default browser asynchronously without blocking.
func OpenURL(targetURL string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL).Start()
	case "darwin":
		return exec.Command("open", targetURL).Start()
	default:
		return exec.Command("xdg-open", targetURL).Start()
	}
}

// OpenFolder opens the directory containing configPath in the OS file manager.
func OpenFolder(configPath string) error {
	dir := filepath.Dir(configPath)
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer.exe", dir).Start()
	case "darwin":
		return exec.Command("open", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}
