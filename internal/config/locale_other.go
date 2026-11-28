//go:build !windows

package config

import (
	"os"
	"strings"
)

// DetectSystemLanguage returns "zh" when LANG/LC_ALL starts with zh, otherwise "en".
func DetectSystemLanguage() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
		if v != "" {
			if strings.HasPrefix(v, "zh") {
				return "zh"
			}
			return "en"
		}
	}
	return "zh"
}
