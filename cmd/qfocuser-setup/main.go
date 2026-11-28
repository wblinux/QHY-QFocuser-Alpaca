package main

import (
	"embed"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"qfocuser-alpaca/internal/alpaca"
)

//go:embed payload/*
var embeddedPayload embed.FS

type setupFlags struct {
	Silent    bool
	Uninstall bool
	TargetDir string
	Lang      string
}

func main() {
	// Support NSIS/Inno-style /S and /U flags by normalizing before flag.Parse()
	normArgs := make([]string, 0, len(os.Args))
	normArgs = append(normArgs, os.Args[0])
	for _, a := range os.Args[1:] {
		switch strings.ToUpper(strings.TrimSpace(a)) {
		case "/S", "/SILENT", "/VERYSILENT":
			normArgs = append(normArgs, "--silent")
		case "/U", "/UNINSTALL":
			normArgs = append(normArgs, "--uninstall")
		default:
			normArgs = append(normArgs, a)
		}
	}
	os.Args = normArgs

	var (
		flagSilent    = flag.Bool("silent", false, "Run silent non-interactive install/update or uninstall")
		flagUninstall = flag.Bool("uninstall", false, "Run uninstaller mode")
		flagDir       = flag.String("dir", "", "Custom installation directory")
		flagLang      = flag.String("lang", "", "Installer language: zh or en")
		flagVersion   = flag.Bool("version", false, "Print installer version and exit")
	)
	flag.Parse()

	if *flagVersion {
		fmt.Printf("QHY Q-Focuser Setup & Updater v%s (%s/%s)\n", alpaca.DriverVersion, runtime.GOOS, runtime.GOARCH)
		return
	}

	isUninst := *flagUninstall
	if exe, err := os.Executable(); err == nil {
		base := strings.ToLower(filepath.Base(exe))
		if strings.HasPrefix(base, "uninstall") {
			isUninst = true
		}
	}

	if err := runSetupPlatform(setupFlags{
		Silent:    *flagSilent,
		Uninstall: isUninst,
		TargetDir: strings.TrimSpace(*flagDir),
		Lang:      strings.TrimSpace(*flagLang),
	}); err != nil {
		os.Exit(1)
	}
}
