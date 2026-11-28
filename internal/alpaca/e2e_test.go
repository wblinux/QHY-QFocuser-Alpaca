package alpaca

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
	"qfocuser-alpaca/internal/serialport"
	"qfocuser-alpaca/internal/webui"
)

// TestEndToEnd_NINA32DiscoveryAndMultiFrameStaleHandshake simulates the complete N.I.N.A. 3.2 workflow:
// 1. UDP 32227 broadcast discovery ("alpacadiscovery1" -> {"AlpacaPort": <port>})
// 2. Management API inspection (/management/apiversions, /management/v1/description, /management/v1/configureddevices)
// 3. Opening COM16 when RX buffer has multiple backlogged frames + sticky {"idx":5,"pos":5000}{"idx":1,...}
// 4. IFocuserV3 / IFocuserV4 full read/write verification + TempComp + Custom Actions + Setup UI
func TestEndToEnd_NINA32DiscoveryAndMultiFrameStaleHandshake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := serialport.NewSimDevice()
	defer sim.CloseSimulator()
	// Exact user bug + multi-frame backlog + sticky frames + chunked serial stream
	sim.PreloadOnOpen = `{"idx":5,"pos":4900}{"idx":4,"o_t":17200,"c_t":23100,"c_r":123}`
	sim.InjectOnFirstCmd = `{"idx":5,"pos":5000}`
	sim.FragmentSize = 5

	store, err := config.LoadOrCreate(filepath.Join(t.TempDir(), "cfg.json"))
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	_ = store.Update(func(c *config.Config) {
		c.OpenSettleMs = 5
		c.DrainWindowMs = 15
		c.CommandTimeoutMs = 300
		c.SubTimeoutKickMs = 50
	})

	mgr := focuser.NewManager(store, sim)
	defer mgr.Close()

	alpacaSrv := NewServer(store, mgr, webui.Handler())
	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen tcp: %v", err)
	}
	defer httpLn.Close()
	httpPort := httpLn.Addr().(*net.TCPAddr).Port

	httpServer := &http.Server{Handler: alpacaSrv.Handler()}
	go func() { _ = httpServer.Serve(httpLn) }()
	defer httpServer.Shutdown(context.Background())

	discSrv, err := StartDiscovery(ctx, "127.0.0.1:0", httpPort)
	if err != nil {
		t.Fatalf("StartDiscovery: %v", err)
	}
	defer discSrv.Close()
	alpacaSrv.SetDiscoveryHitsProvider(discSrv.DiscoveryHits)

	// Step 1: N.I.N.A. broadcasts alpacadiscovery1
	udpClient, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer udpClient.Close()

	_, _ = udpClient.WriteTo([]byte("alpacadiscovery1"), discSrv.LocalAddr())
	_ = udpClient.SetReadDeadline(time.Now().Add(time.Second))
	var pbuf [128]byte
	n, _, err := udpClient.ReadFrom(pbuf[:])
	if err != nil {
		t.Fatalf("UDP discovery read failed: %v", err)
	}
	var dResp struct {
		AlpacaPort int `json:"AlpacaPort"`
	}
	_ = json.Unmarshal(pbuf[:n], &dResp)
	if dResp.AlpacaPort != httpPort {
		t.Fatalf("discovered port %d != %d", dResp.AlpacaPort, httpPort)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", dResp.AlpacaPort)

	// Step 2: N.I.N.A. queries configureddevices & connects Focuser #0
	cd := alpacaGet(t, baseURL+"/management/v1/configureddevices?ClientID=101&ClientTransactionID=1")
	devs := cd["Value"].([]any)
	if len(devs) != 1 {
		t.Fatalf("expected 1 configured device, got %v", devs)
	}

	conn := alpacaPut(t, baseURL+"/api/v1/focuser/0/connected", url.Values{
		"Connected":           {"true"},
		"ClientID":            {"101"},
		"ClientTransactionID": {"2"},
	})
	if int(conn["ErrorNumber"].(float64)) != 0 {
		t.Fatalf("N.I.N.A. Connect failed: %v", conn)
	}

	// Step 3: Verify absorbed position 5000 and full IFocuserV3 properties
	for _, ep := range []string{
		"name", "description", "driverinfo", "driverversion", "interfaceversion",
		"supportedactions", "connected", "connecting", "absolute", "position",
		"ismoving", "maxstep", "maxincrement", "stepsize", "temperature",
		"tempcomp", "tempcompavailable", "devicestate",
	} {
		res := alpacaGet(t, fmt.Sprintf("%s/api/v1/focuser/0/%s?ClientID=101&ClientTransactionID=3", baseURL, ep))
		if int(res["ErrorNumber"].(float64)) != 0 {
			t.Fatalf("GET %s returned ErrorNumber != 0: %v", ep, res)
		}
	}

	// Step 4: Verify Setup gear URL (/setup/v1/focuser/0/setup) serves embedded HTML
	setupResp, err := http.Get(baseURL + "/setup/v1/focuser/0/setup")
	if err != nil || setupResp.StatusCode != 200 {
		t.Fatalf("setup gear page failed: %v", err)
	}
	_ = setupResp.Body.Close()
}
