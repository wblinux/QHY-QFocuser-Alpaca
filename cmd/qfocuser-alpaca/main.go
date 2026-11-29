package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"qfocuser-alpaca/internal/alpaca"
	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
	"qfocuser-alpaca/internal/platform"
	"qfocuser-alpaca/internal/serialport"
	"qfocuser-alpaca/internal/webui"
)

func main() {
	platform.AttachParentConsole()

	var (
		flagPort            = flag.Int("port", -1, "HTTP listen port for ASCOM Alpaca service (default 32323)")
		flagBind            = flag.String("bind", "", "HTTP/UDP bind address (default 127.0.0.1; set 0.0.0.0 for LAN)")
		flagLAN             = flag.Bool("lan", false, "Allow LAN access by binding to 0.0.0.0 (default is 127.0.0.1 only)")
		flagLocalhost       = flag.Bool("localhost", false, "Bind strictly to 127.0.0.1 (default mode)")
		flagLang            = flag.String("lang", "", "UI language: zh, en, or auto")
		flagDiscoveryPort   = flag.Int("discovery-port", -1, "ASCOM Alpaca UDP discovery port (default 32227)")
		flagNoDiscovery     = flag.Bool("no-discovery", false, "Disable UDP 32227 discovery responder")
		flagCOM             = flag.String("com", "", "Lock specific serial port (e.g. COM16)")
		flagSim             = flag.Bool("sim", false, "Use built-in QHY Q-Focuser hardware simulator")
		flagAutoConnect     = flag.Bool("auto-connect", false, "Connect to focuser immediately on start")
		flagHeadless        = flag.Bool("headless", false, "Run headless without native Windows GUI window or system tray")
		flagMinimized       = flag.Bool("minimized", false, "Start minimized to Windows system tray")
		flagAutostartLaunch = flag.Bool("autostart-launch", false, "Internal flag set when launched by Windows logon Run key")
		flagConfigPath      = flag.String("config", "", "Path to JSON configuration file")
		flagVersion         = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *flagVersion {
		fmt.Printf("QHY Q-Focuser (High-Precision) Native Windows & ASCOM Alpaca Driver v%s (%s/%s)\n",
			alpaca.DriverVersion, runtime.GOOS, runtime.GOARCH)
		return
	}

	cfgPath := config.ResolveDefaultPath(*flagConfigPath)
	store, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		log.Fatalf("Failed to load config %s: %v", cfgPath, err)
	}

	_ = store.Update(func(c *config.Config) {
		if *flagPort >= 0 {
			c.HTTPPort = *flagPort
		}
		if *flagBind != "" {
			c.BindAddress = *flagBind
			c.AllowLANAccess = !config.IsLoopbackBind(*flagBind)
		}
		if *flagLAN {
			c.AllowLANAccess = true
			c.BindAddress = "0.0.0.0"
		}
		if *flagLocalhost {
			c.AllowLANAccess = false
			c.BindAddress = "127.0.0.1"
		}
		if *flagLang != "" {
			c.Language = *flagLang
		}
		if *flagDiscoveryPort > 0 {
			c.DiscoveryPort = *flagDiscoveryPort
		}
		if *flagNoDiscovery {
			c.DiscoveryEnabled = false
		}
		if *flagCOM != "" {
			c.PortMode = "manual"
			c.ManualPort = *flagCOM
		}
		if *flagSim {
			c.PortMode = "sim"
		}
	})
	cfg := store.Get()

	// Single-instance & seamless upgrade check on Windows:
	// - If an identical v1.2+ native desktop window is already running, bring it to foreground!
	// - If an older headless/tray v1.0.0 QHY-QFocuser-Alpaca.exe is occupying port 32323 & COM16,
	//   automatically terminate the stale legacy tray process and take over cleanly!
	releaseMutex, alreadyRunning := platform.AcquireSingleInstance(cfg.HTTPPort)
	if alreadyRunning {
		if !*flagHeadless && platform.FocusExistingWindow() {
			return
		}
		if killed := platform.TerminateLegacyProcesses(); killed > 0 {
			log.Printf("[INFO] Stopped %d legacy background QHY-QFocuser process(es) to complete upgrade", killed)
			for i := 0; i < 20; i++ {
				time.Sleep(150 * time.Millisecond)
				releaseMutex, alreadyRunning = platform.AcquireSingleInstance(cfg.HTTPPort)
				if !alreadyRunning {
					time.Sleep(250 * time.Millisecond) // allow Windows USB-CDC driver to finish releasing COM handle
					break
				}
			}
		}
		if alreadyRunning {
			log.Fatalf("Another instance is already running on port %d", cfg.HTTPPort)
		}
	}
	defer releaseMutex()

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	simDev := serialport.NewSimDevice()
	defer simDev.CloseSimulator()

	provider := serialport.NewNativeProvider(simDev)
	mgr := focuser.NewManager(store, provider)
	defer mgr.Close()

	var autostartArgs []string
	if *flagConfigPath != "" {
		autostartArgs = append(autostartArgs, "--config", fmt.Sprintf(`"%s"`, cfgPath))
	}
	autostartCtrl := platform.NewAutostartController(autostartArgs...)

	alpacaSrv := alpaca.NewServer(store, mgr, webui.Handler())
	alpacaSrv.SetAutostartController(autostartCtrl)
	if runtime.GOOS == "windows" && !*flagHeadless {
		alpacaSrv.SetNativeWindowRaiseHook(platform.RequestShowMainWindow)
	}

	endpointMgr := alpaca.NewEndpointManager(ctx, alpacaSrv.Handler(), cfg.HTTPPort, cfg.DiscoveryEnabled, cfg.DiscoveryPort)
	if err := endpointMgr.StartOrRebind(cfg.BindAddress); err != nil {
		log.Fatalf("Failed to listen on %s:%d: %v", cfg.BindAddress, cfg.HTTPPort, err)
	}
	defer endpointMgr.Close()

	_, actualHTTPPort := endpointMgr.CurrentEndpoint()
	discHitsFn := endpointMgr.DiscoveryHits
	alpacaSrv.SetDiscoveryHitsProvider(discHitsFn)
	alpacaSrv.SetEndpointRebindHook(endpointMgr.StartOrRebind)

	if *flagAutoConnect || cfg.AutoConnectOnStart {
		go func() {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if cerr := mgr.Connect(cctx); cerr != nil {
				log.Printf("[WARN] Auto-connect on startup did not succeed yet: %v", cerr)
			}
		}()
	}

	if runtime.GOOS == "windows" && !*flagHeadless {
		_ = platform.RunDesktopApp(ctx, platform.DesktopAppConfig{
			Store:           store,
			Manager:         mgr,
			Autostart:       autostartCtrl,
			ConfigPath:      cfgPath,
			HTTPPort:        actualHTTPPort,
			StartMinimized:  *flagMinimized || *flagAutostartLaunch,
			DiscoveryHitsFn: discHitsFn,
			OnRebind:        endpointMgr.StartOrRebind,
			OnRequestExit: func() {
				stopSignals()
			},
		})
	} else {
		<-ctx.Done()
	}
}
