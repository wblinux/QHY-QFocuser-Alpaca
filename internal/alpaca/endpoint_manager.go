package alpaca

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qfocuser-alpaca/internal/config"
)

// EndpointManager manages live HTTP (Alpaca API + Web UI) and UDP (Alpaca Discovery :32227) listeners,
// allowing zero-downtime hot-switching between "127.0.0.1" (localhost-only security mode) and "0.0.0.0" (LAN mode)
// without restarting the application or interrupting the active COM serial connection.
type EndpointManager struct {
	mu              sync.Mutex
	ctx             context.Context
	handler         http.Handler
	configuredPort  int
	discoveryPort   int
	discoveryEnable bool

	bindAddr   string
	actualPort int
	httpLn     net.Listener
	httpSrv    *http.Server
	discSrv    *DiscoveryServer
	priorHits  atomic.Uint64
}

func NewEndpointManager(ctx context.Context, handler http.Handler, httpPort int, discoveryEnable bool, discoveryPort int) *EndpointManager {
	return &EndpointManager{
		ctx:             ctx,
		handler:         handler,
		configuredPort:  httpPort,
		discoveryEnable: discoveryEnable,
		discoveryPort:   discoveryPort,
	}
}

// StartOrRebind binds (or hot-rebinds) both the HTTP server and UDP discovery server to bindAddr ("127.0.0.1" or "0.0.0.0").
// In "127.0.0.1" mode, BOTH TCP HTTP and UDP Discovery bind strictly to 127.0.0.1 so zero 0.0.0.0 ports are exposed on LAN interfaces.
func (m *EndpointManager) StartOrRebind(bindAddr string) error {
	targetBind := strings.TrimSpace(bindAddr)
	if targetBind == "" || config.IsLoopbackBind(targetBind) {
		targetBind = "127.0.0.1"
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.httpLn != nil && m.bindAddr == targetBind {
		return nil
	}

	prevBind := m.bindAddr
	m.stopLocked()

	portToBind := m.configuredPort
	if portToBind == 0 && m.actualPort > 0 {
		portToBind = m.actualPort
	}

	if err := m.startLocked(targetBind, portToBind); err != nil {
		// Roll back to previous bind address if rebinding failed (e.g. invalid interface IP)
		if prevBind != "" && prevBind != targetBind {
			_ = m.startLocked(prevBind, portToBind)
		}
		return err
	}
	return nil
}

func (m *EndpointManager) startLocked(bindAddr string, httpPort int) error {
	listenAddr := fmt.Sprintf("%s:%d", bindAddr, httpPort)
	lc := net.ListenConfig{}
	httpLn, err := lc.Listen(m.ctx, "tcp4", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	actualPort := httpLn.Addr().(*net.TCPAddr).Port

	srv := &http.Server{
		Handler:           m.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if serr := srv.Serve(httpLn); serr != nil && !errors.Is(serr, http.ErrServerClosed) && !errors.Is(serr, net.ErrClosed) {
			log.Printf("[WARN] HTTP listener %s stopped: %v", listenAddr, serr)
		}
	}()

	var disc *DiscoveryServer
	if m.discoveryEnable && m.discoveryPort >= 0 {
		discAddr := fmt.Sprintf("%s:%d", bindAddr, m.discoveryPort)
		d, derr := StartDiscovery(m.ctx, discAddr, actualPort)
		if derr != nil {
			log.Printf("[WARN] ASCOM Alpaca UDP discovery on %s could not bind (%v); HTTP remains active on %s:%d",
				discAddr, derr, bindAddr, actualPort)
		} else {
			disc = d
		}
	}

	m.bindAddr = bindAddr
	m.actualPort = actualPort
	m.httpLn = httpLn
	m.httpSrv = srv
	m.discSrv = disc
	log.Printf("[INFO] ASCOM Alpaca endpoint active on http://%s:%d (loopback_only=%v)",
		bindAddr, actualPort, config.IsLoopbackBind(bindAddr))
	return nil
}

func (m *EndpointManager) stopLocked() {
	if m.discSrv != nil {
		m.priorHits.Add(m.discSrv.DiscoveryHits())
		m.discSrv.Close()
		m.discSrv = nil
	}
	if m.httpSrv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = m.httpSrv.Shutdown(shutCtx)
		cancel()
		_ = m.httpSrv.Close()
		m.httpSrv = nil
	}
	if m.httpLn != nil {
		_ = m.httpLn.Close()
		m.httpLn = nil
	}
}

func (m *EndpointManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *EndpointManager) CurrentEndpoint() (bindAddr string, httpPort int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bindAddr, m.actualPort
}

func (m *EndpointManager) DiscoveryHits() uint64 {
	m.mu.Lock()
	ds := m.discSrv
	m.mu.Unlock()
	base := m.priorHits.Load()
	if ds != nil {
		return base + ds.DiscoveryHits()
	}
	return base
}
