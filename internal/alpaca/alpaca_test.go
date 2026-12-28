package alpaca

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qfocuser-alpaca/internal/config"
	"qfocuser-alpaca/internal/focuser"
	"qfocuser-alpaca/internal/serialport"
)

func setupTestAlpaca(t *testing.T) (*Server, *serialport.SimDevice, *focuser.Manager, func()) {
	t.Helper()
	sim := serialport.NewSimDevice()
	sim.PreloadOnOpen = `{"idx":5,"pos":5000}`
	sim.InjectOnFirstCmd = `{"idx":5,"pos":5000}`
	sim.StepRatePerTick = 80

	store, err := config.LoadOrCreate(filepath.Join(t.TempDir(), "cfg.json"))
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	_ = store.Update(func(c *config.Config) {
		c.OpenSettleMs = 5
		c.DrainWindowMs = 5
		c.CommandTimeoutMs = 250
		c.SubTimeoutKickMs = 40
	})

	mgr := focuser.NewManager(store, sim)
	srv := NewServer(store, mgr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>QHY Q-Focuser Setup</body></html>"))
	}))
	cleanup := func() {
		mgr.Close()
		sim.CloseSimulator()
	}
	return srv, sim, mgr, cleanup
}

func TestDiscovery_UDP32227_RespondsAlpacaPort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	disc, err := StartDiscovery(ctx, "127.0.0.1:0", 32323)
	if err != nil {
		t.Fatalf("StartDiscovery: %v", err)
	}
	defer disc.Close()

	clientConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer clientConn.Close()

	// 1. Send invalid packet -> ignored
	_, _ = clientConn.WriteTo([]byte("invalidprobe"), disc.LocalAddr())

	// 2. Send standard 64-byte padded alpacadiscovery1 probe (like ASCOM / N.I.N.A.)
	probe := make([]byte, 64)
	copy(probe, "alpacadiscovery1")
	if _, err := clientConn.WriteTo(probe, disc.LocalAddr()); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, _, err := clientConn.ReadFrom(buf[:])
	if err != nil {
		t.Fatalf("ReadFrom discovery reply failed: %v", err)
	}
	var resp struct {
		AlpacaPort int `json:"AlpacaPort"`
	}
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		t.Fatalf("invalid discovery json %q: %v", string(buf[:n]), err)
	}
	if resp.AlpacaPort != 32323 {
		t.Fatalf("got AlpacaPort=%d, want 32323", resp.AlpacaPort)
	}
}

func TestAlpaca_ManagementAndSetupRoutes(t *testing.T) {
	srv, _, _, cleanup := setupTestAlpaca(t)
	defer cleanup()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. /management/apiversions
	r1, err := http.Get(ts.URL + "/management/apiversions?ClientID=12&ClientTransactionID=34")
	if err != nil || r1.StatusCode != 200 {
		t.Fatalf("apiversions failed: %v", err)
	}
	var v1 struct {
		Value               []int  `json:"Value"`
		ClientTransactionID uint32 `json:"ClientTransactionID"`
		ServerTransactionID uint32 `json:"ServerTransactionID"`
		ErrorNumber         int    `json:"ErrorNumber"`
	}
	_ = json.NewDecoder(r1.Body).Decode(&v1)
	_ = r1.Body.Close()
	if len(v1.Value) != 1 || v1.Value[0] != 1 || v1.ClientTransactionID != 34 || v1.ServerTransactionID == 0 || v1.ErrorNumber != 0 {
		t.Fatalf("unexpected apiversions: %+v", v1)
	}

	// 2. /management/v1/configureddevices
	r2, err := http.Get(ts.URL + "/management/v1/configureddevices")
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("configureddevices failed: %v", err)
	}
	var cd struct {
		Value []struct {
			DeviceName   string `json:"DeviceName"`
			DeviceType   string `json:"DeviceType"`
			DeviceNumber int    `json:"DeviceNumber"`
			UniqueID     string `json:"UniqueID"`
		} `json:"Value"`
	}
	_ = json.NewDecoder(r2.Body).Decode(&cd)
	_ = r2.Body.Close()
	if len(cd.Value) != 1 || cd.Value[0].DeviceType != "Focuser" || cd.Value[0].DeviceNumber != 0 || cd.Value[0].UniqueID == "" {
		t.Fatalf("unexpected configureddevices: %+v", cd)
	}

	// 3. /setup and /setup/v1/focuser/0/setup -> 200 HTML; unsupported device -> 403
	rs, _ := http.Get(ts.URL + "/setup/v1/focuser/0/setup")
	if rs.StatusCode != 200 {
		t.Fatalf("expected 200 on focuser setup, got %d", rs.StatusCode)
	}
	_ = rs.Body.Close()

	rsBad, _ := http.Get(ts.URL + "/setup/v1/camera/0/setup")
	if rsBad.StatusCode != 403 {
		t.Fatalf("expected 403 on unsupported setup device, got %d", rsBad.StatusCode)
	}
	_ = rsBad.Body.Close()

	// 4. Verify N.I.N.A. setup gear on localhost raises native Windows desktop window when hook is registered
	raised := false
	srv.SetNativeWindowRaiseHook(func() bool {
		raised = true
		return true
	})
	rsNative, err := http.Get(ts.URL + "/setup/v1/focuser/0/setup")
	if err != nil || rsNative.StatusCode != 200 || !raised {
		t.Fatalf("expected native window raise hook to fire on localhost setup (raised=%v, err=%v)", raised, err)
	}
	_ = rsNative.Body.Close()
}

func TestAlpaca_CaseSensitivityAndIFocuserV3Lifecycle(t *testing.T) {
	srv, _, _, cleanup := setupTestAlpaca(t)
	defer cleanup()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Uppercase path must return HTTP 400 per ASCOM Alpaca URL specification
	badCase, _ := http.Get(ts.URL + "/api/v1/Focuser/0/position")
	if badCase.StatusCode != 400 {
		t.Fatalf("expected HTTP 400 for uppercase device_type, got %d", badCase.StatusCode)
	}
	_ = badCase.Body.Close()

	badDev, _ := http.Get(ts.URL + "/api/v1/focuser/1/position")
	if badDev.StatusCode != 400 {
		t.Fatalf("expected HTTP 400 for device_number=1, got %d", badDev.StatusCode)
	}
	_ = badDev.Body.Close()

	// Before connect: GET /position returns HTTP 200 with ErrorNumber 0x407 (1031 NotConnected)
	posDisconn := alpacaGet(t, ts.URL+"/api/v1/focuser/0/position?ClientID=5&ClientTransactionID=9")
	if int(posDisconn["ErrorNumber"].(float64)) != ErrCodeNotConnected {
		t.Fatalf("expected NotConnected (1031), got %v", posDisconn)
	}

	// Connect (case-insensitive form keys: connected=True&clientid=5&clienttransactionid=10)
	connRes := alpacaPut(t, ts.URL+"/api/v1/focuser/0/connected", url.Values{
		"connected":           {"True"},
		"clientid":            {"5"},
		"clienttransactionid": {"10"},
	})
	if int(connRes["ErrorNumber"].(float64)) != 0 || int(connRes["ClientTransactionID"].(float64)) != 10 {
		t.Fatalf("PUT connected=true failed: %v", connRes)
	}

	// Verify IFocuserV3 / V4 properties
	if got := alpacaGet(t, ts.URL+"/api/v1/focuser/0/connected")["Value"]; got != true {
		t.Fatalf("expected connected=true, got %v", got)
	}
	if got := alpacaGet(t, ts.URL+"/api/v1/focuser/0/absolute")["Value"]; got != true {
		t.Fatalf("expected absolute=true, got %v", got)
	}
	if got := int(alpacaGet(t, ts.URL+"/api/v1/focuser/0/position")["Value"].(float64)); got != 5000 {
		t.Fatalf("expected absorbed position=5000, got %d", got)
	}
	if got := alpacaGet(t, ts.URL+"/api/v1/focuser/0/tempcompavailable")["Value"]; got != true {
		t.Fatalf("expected tempcompavailable=true, got %v", got)
	}

	// DeviceState bulk query (Platform 7 IFocuserV4)
	ds := alpacaGet(t, ts.URL+"/api/v1/focuser/0/devicestate")
	arr, ok := ds["Value"].([]any)
	if !ok || len(arr) < 3 {
		t.Fatalf("expected DeviceState array, got %v", ds)
	}

	// Out-of-range Move -> ErrorNumber 0x401 (1025 InvalidValue)
	badMove := alpacaPut(t, ts.URL+"/api/v1/focuser/0/move", url.Values{"Position": {"-5"}})
	if int(badMove["ErrorNumber"].(float64)) != ErrCodeInvalidValue {
		t.Fatalf("expected InvalidValue (1025), got %v", badMove)
	}

	// Valid Move + IsMoving + Halt
	okMove := alpacaPut(t, ts.URL+"/api/v1/focuser/0/move", url.Values{"Position": {"18000"}})
	if int(okMove["ErrorNumber"].(float64)) != 0 {
		t.Fatalf("Move failed: %v", okMove)
	}
	if got := alpacaGet(t, ts.URL+"/api/v1/focuser/0/ismoving")["Value"]; got != true {
		t.Fatalf("expected ismoving=true after Move, got %v", got)
	}
	haltRes := alpacaPut(t, ts.URL+"/api/v1/focuser/0/halt", url.Values{"ClientID": {"5"}})
	if int(haltRes["ErrorNumber"].(float64)) != 0 {
		t.Fatalf("Halt failed: %v", haltRes)
	}
	if got := alpacaGet(t, ts.URL+"/api/v1/focuser/0/ismoving")["Value"]; got != false {
		t.Fatalf("expected ismoving=false after Halt, got %v", got)
	}

	// Local Web Console sync endpoint check
	syncBody, _ := json.Marshal(map[string]any{"position": 12345})
	sr, err := http.Post(ts.URL+"/api/local/sync", "application/json", bytes.NewReader(syncBody))
	if err != nil || sr.StatusCode != 200 {
		t.Fatalf("local sync failed: %v", err)
	}
	_ = sr.Body.Close()
	if got := int(alpacaGet(t, ts.URL+"/api/v1/focuser/0/position")["Value"].(float64)); got != 12345 {
		t.Fatalf("expected synced position=12345, got %d", got)
	}
}

func alpacaGet(t *testing.T, rawURL string) map[string]any {
	t.Helper()
	resp, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s status=%d", rawURL, resp.StatusCode)
	}
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatalf("decode %s: %v", rawURL, err)
	}
	return m
}

func alpacaPut(t *testing.T, rawURL string, form url.Values) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, rawURL, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("PUT %s status=%d", rawURL, resp.StatusCode)
	}
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatalf("decode PUT %s: %v", rawURL, err)
	}
	return m
}

func TestLocalSettings_DefaultLoopbackAndOptInLAN(t *testing.T) {
	srv, _, _, cleanup := setupTestAlpaca(t)
	defer cleanup()

	rebindCh := make(chan string, 4)
	srv.SetEndpointRebindHook(func(bindAddr string) error {
		rebindCh <- bindAddr
		return nil
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Default state must be AllowLANAccess=false and BindAddress="127.0.0.1"
	st0 := alpacaGet(t, ts.URL+"/api/local/state")
	cfg0 := st0["config"].(map[string]any)
	if cfg0["allow_lan_access"] != false || cfg0["bind_address"] != "127.0.0.1" {
		t.Fatalf("expected default allow_lan_access=false & bind_address=127.0.0.1, got %v", cfg0)
	}

	// 2. Explicitly opt into LAN access -> 0.0.0.0 + rebindHook
	bodyLAN, _ := json.Marshal(map[string]any{"allow_lan_access": true})
	resp1, err := http.Post(ts.URL+"/api/local/settings", "application/json", bytes.NewReader(bodyLAN))
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("POST allow_lan_access=true failed: %v", err)
	}
	_ = resp1.Body.Close()
	select {
	case got := <-rebindCh:
		if got != "0.0.0.0" {
			t.Fatalf("expected rebind to 0.0.0.0, got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for rebindHook(0.0.0.0)")
	}

	// 3. Turn off LAN access -> back to 127.0.0.1 default mode
	bodyLocal, _ := json.Marshal(map[string]any{"allow_lan_access": false})
	resp2, err := http.Post(ts.URL+"/api/local/settings", "application/json", bytes.NewReader(bodyLocal))
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("POST allow_lan_access=false failed: %v", err)
	}
	_ = resp2.Body.Close()
	select {
	case got := <-rebindCh:
		if got != "127.0.0.1" {
			t.Fatalf("expected rebind to 127.0.0.1, got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for rebindHook(127.0.0.1)")
	}
}

func TestAlpaca_SyncPositionAction_ContractAndGuards(t *testing.T) {
	srv, sim, _, cleanup := setupTestAlpaca(t)
	defer cleanup()
	sim.StepRatePerTick = 20
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. SupportedActions advertises SyncPosition & SetPosition
	sa := alpacaGet(t, ts.URL+"/api/v1/focuser/0/supportedactions?ClientID=7&ClientTransactionID=1")
	actionsRaw, ok := sa["Value"].([]any)
	if !ok {
		t.Fatalf("expected []any for supportedactions, got %v", sa)
	}
	hasSyncPosition := false
	hasSetPosition := false
	for _, a := range actionsRaw {
		if a == "SyncPosition" {
			hasSyncPosition = true
		}
		if a == "SetPosition" {
			hasSetPosition = true
		}
	}
	if !hasSyncPosition || !hasSetPosition {
		t.Fatalf("expected SyncPosition and SetPosition in supportedactions, got %v", actionsRaw)
	}

	// 2. Action while disconnected -> ErrCodeNotConnected (0x407)
	disconnAct := alpacaPut(t, ts.URL+"/api/v1/focuser/0/action", url.Values{
		"Action":     {"SyncPosition"},
		"Parameters": {"10000"},
	})
	if int(disconnAct["ErrorNumber"].(float64)) != ErrCodeNotConnected {
		t.Fatalf("expected NotConnected (0x407) before connect, got %v", disconnAct)
	}

	// Connect focuser
	connRes := alpacaPut(t, ts.URL+"/api/v1/focuser/0/connected", url.Values{"Connected": {"true"}})
	if int(connRes["ErrorNumber"].(float64)) != 0 {
		t.Fatalf("Connect failed: %v", connRes)
	}

	// 3. Plain integer string + JSON {"position": N} across case-insensitive aliases
	cases := []struct {
		action string
		param  string
		want   int
	}{
		{"SyncPosition", "10000", 10000},
		{"setposition", `{"position": 12500}`, 12500},
		{"SetCurrentPosition", `{"position":0}`, 0},
		{"SYNC", "8888", 8888},
	}
	for _, tc := range cases {
		res := alpacaPut(t, ts.URL+"/api/v1/focuser/0/action", url.Values{
			"Action":     {tc.action},
			"Parameters": {tc.param},
		})
		if int(res["ErrorNumber"].(float64)) != 0 {
			t.Fatalf("Action %s(%s) failed: %v", tc.action, tc.param, res)
		}
		pos := int(alpacaGet(t, ts.URL+"/api/v1/focuser/0/position")["Value"].(float64))
		moving := alpacaGet(t, ts.URL+"/api/v1/focuser/0/ismoving")["Value"].(bool)
		if pos != tc.want || moving {
			t.Fatalf("after %s(%s): pos=%d want=%d moving=%v", tc.action, tc.param, pos, tc.want, moving)
		}
	}

	// 4. Out-of-range & malformed parameters -> ErrCodeInvalidValue (0x401)
	for _, badParam := range []string{"-1", "999999", "", "abc", `{"foo":100}`} {
		bad := alpacaPut(t, ts.URL+"/api/v1/focuser/0/action", url.Values{
			"Action":     {"SyncPosition"},
			"Parameters": {badParam},
		})
		if int(bad["ErrorNumber"].(float64)) != ErrCodeInvalidValue {
			t.Fatalf("expected InvalidValue (0x401) for param %q, got %v", badParam, bad)
		}
	}

	// 5. Reject while motor is moving -> Alpaca InvalidOperation (0x40B) and Local HTTP 409
	moveRes := alpacaPut(t, ts.URL+"/api/v1/focuser/0/move", url.Values{"Position": {"20000"}})
	if int(moveRes["ErrorNumber"].(float64)) != 0 {
		t.Fatalf("Move(20000) failed: %v", moveRes)
	}
	busyAct := alpacaPut(t, ts.URL+"/api/v1/focuser/0/action", url.Values{
		"Action":     {"SyncPosition"},
		"Parameters": {"10000"},
	})
	if int(busyAct["ErrorNumber"].(float64)) != ErrCodeInvalidOperation {
		t.Fatalf("expected InvalidOperation (0x40B) while moving, got %v", busyAct)
	}
	syncBody, _ := json.Marshal(map[string]any{"position": 10000})
	localBusy, err := http.Post(ts.URL+"/api/local/sync", "application/json", bytes.NewReader(syncBody))
	if err != nil {
		t.Fatalf("POST /api/local/sync: %v", err)
	}
	_ = localBusy.Body.Close()
	if localBusy.StatusCode != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict on /api/local/sync while moving, got %d", localBusy.StatusCode)
	}

	_ = alpacaPut(t, ts.URL+"/api/v1/focuser/0/halt", url.Values{"ClientID": {"7"}})
}
