package alpaca

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func findNonLoopbackIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 != nil && !ip4.IsLoopback() {
				return ip4.String()
			}
		}
	}
	return ""
}

func TestEndpointManager_LoopbackIsolationAndLiveHotRebind(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("pong"))
	})

	// Use ephemeral HTTP (0) and ephemeral UDP discovery (0) for conflict-free testing
	em := NewEndpointManager(ctx, mux, 0, true, 0)
	defer em.Close()

	// 1. Start in 0.0.0.0 LAN mode
	if err := em.StartOrRebind("0.0.0.0"); err != nil {
		t.Fatalf("StartOrRebind(0.0.0.0): %v", err)
	}
	bind0, port := em.CurrentEndpoint()
	if bind0 != "0.0.0.0" || port <= 0 {
		t.Fatalf("unexpected endpoint %s:%d", bind0, port)
	}

	// Verify UDP discovery probe increments hits
	em.mu.Lock()
	discAddr0 := em.discSrv.LocalAddr()
	em.mu.Unlock()

	udpCli, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer udpCli.Close()

	_, _ = udpCli.WriteTo([]byte(DiscoveryProbePrefix), discAddr0)
	_ = udpCli.SetReadDeadline(time.Now().Add(time.Second))
	var buf [128]byte
	n, _, err := udpCli.ReadFrom(buf[:])
	if err != nil {
		t.Fatalf("ReadFrom discovery: %v", err)
	}
	var dResp discoveryResponse
	_ = json.Unmarshal(buf[:n], &dResp)
	if dResp.AlpacaPort != port {
		t.Fatalf("AlpacaPort = %d, want %d", dResp.AlpacaPort, port)
	}
	if em.DiscoveryHits() != 1 {
		t.Fatalf("DiscoveryHits = %d, want 1", em.DiscoveryHits())
	}

	// 2. Hot-rebind live to 127.0.0.1 (localhost-only security mode)
	if err := em.StartOrRebind("127.0.0.1"); err != nil {
		t.Fatalf("StartOrRebind(127.0.0.1): %v", err)
	}
	bind1, port1 := em.CurrentEndpoint()
	if bind1 != "127.0.0.1" || port1 != port {
		t.Fatalf("expected 127.0.0.1:%d after rebind, got %s:%d", port, bind1, port1)
	}
	// Prior discovery hits must be preserved across live rebind!
	if em.DiscoveryHits() != 1 {
		t.Fatalf("DiscoveryHits after rebind = %d, want 1", em.DiscoveryHits())
	}

	// Loopback HTTP must succeed
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", port1))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("loopback HTTP failed after rebind to 127.0.0.1: %v", err)
	}
	_ = resp.Body.Close()

	// Non-loopback LAN IPv4 interface MUST reject TCP connections when bound strictly to 127.0.0.1!
	if lanIP := findNonLoopbackIPv4(); lanIP != "" {
		conn, dialErr := net.DialTimeout("tcp4", fmt.Sprintf("%s:%d", lanIP, port1), 250*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			t.Fatalf("SECURITY FAILURE: LAN IP %s:%d accepted TCP connection while bound to 127.0.0.1!", lanIP, port1)
		}
	}

	// Verify UDP discovery socket is ALSO bound strictly to 127.0.0.1
	em.mu.Lock()
	discUDPAddr := em.discSrv.LocalAddr().(*net.UDPAddr)
	em.mu.Unlock()
	if !discUDPAddr.IP.IsLoopback() {
		t.Fatalf("expected UDP discovery bound to 127.0.0.1 loopback, got %v", discUDPAddr)
	}
}
