//go:build !windows

package main

import (
	"fmt"
	"os"
)

func runSetupPlatform(_ setupFlags) error {
	_, _ = fmt.Fprintln(os.Stderr, "QHY-QFocuser-Setup is a Windows x64 installer executable.")
	return nil
}
