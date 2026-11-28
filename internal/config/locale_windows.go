//go:build windows

package config

import "syscall"

var (
	modKernel32Locale          = syscall.NewLazyDLL("kernel32.dll")
	procGetUserDefaultUILangID = modKernel32Locale.NewProc("GetUserDefaultUILanguage")
)

// DetectSystemLanguage returns "zh" when Windows UI language is Chinese (PRIMARYLANGID == 0x04), otherwise "en".
func DetectSystemLanguage() string {
	langID, _, _ := procGetUserDefaultUILangID.Call()
	if (langID & 0x3FF) == 0x04 {
		return "zh"
	}
	return "en"
}
