// Adapted from ThingsPanel P045 first-party Apache-2.0 scoped MQTT tests (e432e3ca).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	sdk "github.com/thingspanel/device-connector-sdk-go"
)

func TestStrictStopCommand(t *testing.T) {
	for _, p := range []string{`{"method":"stop_power","params":{"confirm":true}}`, `{"params":{"confirm":true},"method":"stop_power"}`} {
		if e := parseStopCommand([]byte(p)); e != nil {
			t.Fatal(e)
		}
	}
	for _, p := range []string{`{"method":"stop_power","params":{"confirm":1}}`, `{"method":"stop_power","params":{"confirm":"true"}}`, `{"method":"toggle","params":{"confirm":true}}`, `{"method":"stop_power","params":{"confirm":true,"id":3}}`, `{"method":"stop_power","params":{"confirm":true,"confirm":false}}`, `{"method":"stop_power","method":"stop_power","params":{"confirm":true}}`, `{"method":"stop_power"}`, `{"method":"stop_power","params":null}`, `{"method":"stop_power","params":{"confirm":true},"device_id":"other"}`} {
		if e := parseStopCommand([]byte(p)); e == nil {
			t.Fatal("accepted", p)
		}
	}
}
func localControlBroker(t *testing.T) string {
	t.Helper()
	p, e := exec.LookPath("mosquitto")
	if e != nil {
		t.Skip("local test-only broker unavailable")
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := l.Addr().String()
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	dir := t.TempDir()
	conf := filepath.Join(dir, "mosquitto.conf")
	acl := filepath.Join(dir, "broker.acl")
	content := "user platform-publisher\ntopic write plugin/sessy-local/devices/command/+/+\ntopic read devices/command/response/+\ntopic read devices/telemetry\nuser token-a\ntopic read plugin/sessy-local/devices/command/actual-a/+\ntopic write devices/command/response/+\ntopic write devices/telemetry\ntopic write devices/status/platform-a\n"
	if e = os.WriteFile(acl, []byte(content), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(conf, []byte(fmt.Sprintf("listener %d 127.0.0.1\nallow_anonymous true\npersistence false\nacl_file %s\n", port, acl)), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, p, "-c", conf)
	if e = cmd.Start(); e != nil {
		cancel()
		t.Fatal(e)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("broker startup")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "tcp://" + addr
}
func TestScopedControlMQTTAndFreshAuthorization(t *testing.T) {
	broker := localControlBroker(t)
	fixture := newStopFixture()
	u := httptest.NewServer(fixture)
	defer u.Close()
	remote := "asset-1"
	v := voucher(u.URL, "smart-battery")
	pc, _ := parseConfig(v)
	protocol := map[string]any{"remote_id": remote, "device_number": deviceNumber(pc, remote), "control_enabled": true, "control_api_version": "1.1.0"}
	var fault atomic.Int64
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/plugin/service/access/list" || r.Header.Get("Authorization") != "Bearer fixture-runtime" {
			w.WriteHeader(403)
			return
		}
		dev := map[string]any{"id": "platform-a", "device_number": "actual-a", "tenant_id": "tenant-a", "is_enabled": "enabled", "activate_flag": "active", "protocol_config": marshal(protocol), "voucher": marshal(map[string]any{"username": "token-a"})}
		devs := []any{dev}
		switch fault.Load() {
		case 1:
			dev["tenant_id"] = "different-tenant"
		case 2:
			dev["is_enabled"] = "disabled"
		case 3:
			dev["device_number"] = "other-number"
		case 4:
			devs = nil
		case 5:
			w.WriteHeader(403)
			return
		case 6:
			devs = append(devs, dev)
		case 7:
			dev["activate_flag"] = "inactive"
		case 9:
			dev["protocol_config"] = map[string]any{"remote_id": remote, "device_number": deviceNumber(pc, remote), "control_enabled": true, "control_api_version": "unknown"}
		case 10:
			other := map[string]any{"id": "other-platform", "device_number": "actual-b", "tenant_id": "tenant-a", "is_enabled": "enabled", "activate_flag": "active", "protocol_config": protocol, "voucher": map[string]any{"username": "token-b"}}
			devs = append(devs, other)
		case 8:
			dev["protocol_config"] = map[string]any{"remote_id": remote, "device_number": deviceNumber(pc, remote)}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"voucher": marshal(v), "devices": devs}}})
	}))
	defer backend.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "sessy-local", InstanceID: "fixture", BackendURL: backend.URL, RuntimeToken: "fixture-runtime", MQTTBroker: broker}
	h := newHandler(info)
	defer h.clearBindings()
	srv := sdk.NewServer(info, h)
	h.platform = srv.Platform()
	h.allowedCIDRs, _ = parseAllowCIDRs("127.0.0.1/32")
	if e := reconcileOnce(context.Background(), h.platform, h); e != nil {
		t.Fatal(e)
	}
	// Actual device_number differs intentionally from discovered/stable remote identity.
	if h.bound["platform-a"].control.number != "actual-a" {
		t.Fatal("actual platform number not preserved")
	}
	received := make(chan string, 30)
	pub := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(broker).SetUsername("platform-publisher").SetClientID("fixture-publisher").SetAutoReconnect(false))
	ct := pub.Connect()
	if !ct.WaitTimeout(3*time.Second) || ct.Error() != nil {
		t.Fatal("publisher connection")
	}
	defer pub.Disconnect(100)
	for _, topic := range []string{"devices/command/response/+", "devices/telemetry"} {
		st := pub.Subscribe(topic, 1, func(_ mqtt.Client, m mqtt.Message) { received <- m.Topic() + " " + string(m.Payload()) })
		if !st.WaitTimeout(3*time.Second) || st.Error() != nil {
			t.Fatal("publisher subscription")
		}
	}
	send := func(number, id, body string, retained bool) {
		t.Helper()
		tk := pub.Publish(controlPrefix+number+"/"+id, 1, retained, body)
		if !tk.WaitTimeout(3*time.Second) || tk.Error() != nil {
			t.Fatal("send")
		}
	}
	await := func(id string, want bool) {
		t.Helper()
		expected := "devices/command/response/" + id + " "
		timer := time.After(6 * time.Second)
		for {
			select {
			case s := <-received:
				if strings.HasPrefix(s, expected) {
					if strings.Contains(s, `"result":0`) != want {
						t.Fatal(s)
					}
					return
				}
			case <-timer:
				t.Fatal("missing ack", id)
			}
		}
	}
	good := `{"method":"stop_power","params":{"confirm":true}}`
	bad := `{"method":"stop_power","params":{"confirm":1}}`
	send("actual-a", "retained-old", good, true) // retained prior subscription must never actuate
	h.runJob(context.Background(), h.jobs()[0])
	time.Sleep(200 * time.Millisecond)
	if fixture.writes.Load() != 0 {
		t.Fatal("retained write")
	}
	send("not-actual-a", "wrong-binding", good, false)
	time.Sleep(150 * time.Millisecond)
	if fixture.writes.Load() != 0 {
		t.Fatal("cross binding write")
	}
	send("actual-a", "good-command", good, false)
	await("good-command", true)
	if fixture.writes.Load() != 1 || fixture.power.Load() != 0 || fixture.setpoint.Load() != 0 {
		t.Fatal("no verified write")
	}
	// No downlink-derived telemetry: ACK path submits no telemetry. A later
	// independent poll observes output=1 and retains normal telemetry contract.
	select {
	case got := <-received:
		if strings.HasPrefix(got, "devices/telemetry ") {
			t.Fatal("unsolicited command-derived telemetry", got)
		}
	case <-time.After(100 * time.Millisecond):
	}
	h.runJob(context.Background(), h.jobs()[0])
	select {
	case got := <-received:
		if !strings.HasPrefix(got, "devices/telemetry ") || !strings.Contains(got, `"battery_power_w":0`) {
			t.Fatal("missing observed post-control telemetry", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing independent poll")
	}
	send("actual-a", "good-command", good, false)
	time.Sleep(150 * time.Millisecond)
	if fixture.writes.Load() != 1 {
		t.Fatal("duplicate command wrote twice")
	}
	send("actual-a", "bad-command", bad, false)
	await("bad-command", false)
	if fixture.writes.Load() != 1 {
		t.Fatal("invalid payload wrote")
	}
	for i := int64(1); i <= 10; i++ {
		fault.Store(i)
		send("actual-a", fmt.Sprintf("invalid-auth-%d", i), good, false)
		time.Sleep(130 * time.Millisecond)
		if fixture.writes.Load() != 1 {
			t.Fatal("fresh authorization rejection failed", i)
		}
	}
	fault.Store(0)
	fixture.power.Store(700)
	fixture.setpoint.Store(700)
	fixture.fault.Store(8)
	send("actual-a", "readback-failure", good, false)
	await("readback-failure", false)
	if fixture.writes.Load() != 2 {
		t.Fatal("write count")
	}
	fixture.fault.Store(0)
	// Simulated connection replacement causes fresh exact-scope subscription; old command ID remains deduped.
	h.mu.Lock()
	h.bound["platform-a"].client.Disconnect(100)
	h.bound["platform-a"].client = nil
	h.mu.Unlock()
	st, _ := h.stateFor(pc)
	st.mu.Lock()
	st.next = time.Time{}
	st.mu.Unlock()
	h.runJob(context.Background(), h.jobs()[0])
	send("actual-a", "reconnected", good, false)
	await("reconnected", true)
	if fixture.writes.Load() != 3 {
		t.Fatal("reconnect")
	}
	// Persisted revoke via normal authenticated reconciliation must replace generation;
	// no existing scoped subscription should survive.
	fault.Store(8)
	if e := reconcileOnce(context.Background(), h.platform, h); e != nil {
		t.Fatal(e)
	}
	h.mu.Lock()
	revoked := h.bound["platform-a"].control.ctx == nil
	h.mu.Unlock()
	if !revoked {
		t.Fatal("control context survived opt-out")
	}
	send("actual-a", "revoked", good, false)
	time.Sleep(150 * time.Millisecond)
	if fixture.writes.Load() != 3 {
		t.Fatal("revoked wrote")
	}
	fault.Store(0)
	if e := reconcileOnce(context.Background(), h.platform, h); e != nil {
		t.Fatal(e)
	}
	st, _ = h.stateFor(pc)
	st.mu.Lock()
	st.next = time.Time{}
	st.mu.Unlock()
	h.runJob(context.Background(), h.jobs()[0])
	send("actual-a", "new-opt-in", good, false)
	await("new-opt-in", true)
	if fixture.writes.Load() != 4 {
		t.Fatal("explicit new opt-in failed")
	}
	fault.Store(4)
	if e := reconcileOnce(context.Background(), h.platform, h); e != nil {
		t.Fatal(e)
	}
	send("actual-a", "deleted", good, false)
	time.Sleep(150 * time.Millisecond)
	if fixture.writes.Load() != 4 || len(h.jobs()) != 0 {
		t.Fatal("deleted device accepted")
	}
}

func TestControlSubscriptionGranted(t *testing.T) {
	f := controlPrefix + "actual-a/+"
	for _, r := range []map[string]byte{nil, {}, {f: 0x80}, {f: 0}, {f: 1, "other": 1}, {"other": 1}} {
		if controlSubscriptionGranted(f, r) {
			t.Fatal("ungranted exact filter accepted")
		}
	}
	if !controlSubscriptionGranted(f, map[string]byte{f: 1}) {
		t.Fatal("exact QoS1 denied")
	}
}

type syntheticMQTTMessage struct {
	duplicate, retained bool
	qos                 byte
	payload             []byte
}

func (m syntheticMQTTMessage) Duplicate() bool   { return m.duplicate }
func (m syntheticMQTTMessage) Qos() byte         { return m.qos }
func (m syntheticMQTTMessage) Retained() bool    { return m.retained }
func (m syntheticMQTTMessage) Topic() string     { return controlPrefix + "actual-a/first-unknown" }
func (m syntheticMQTTMessage) MessageID() uint16 { return 1 }
func (m syntheticMQTTMessage) Payload() []byte   { return m.payload }
func (m syntheticMQTTMessage) Ack()              {}
func TestUnknownFirstDuplicateAndIPKey(t *testing.T) {
	fresh := syntheticMQTTMessage{qos: 1, payload: []byte(`{"method":"stop_power","params":{"confirm":true}}`)}
	if !eligibleControlMessage(fresh) {
		t.Fatal("fresh message denied")
	}
	// Unknown first ID with DUP set is rejected before dedup/dispatch, not accepted
	// on premise that the current process has never observed it.
	dup := fresh
	dup.duplicate = true
	if eligibleControlMessage(dup) {
		t.Fatal("first unknown DUP accepted")
	}
	retained := fresh
	retained.retained = true
	if eligibleControlMessage(retained) {
		t.Fatal("retained accepted")
	}
	qos0 := fresh
	qos0.qos = 0
	if eligibleControlMessage(qos0) {
		t.Fatal("QoS0 accepted")
	}
	if !sameControlHost("http://127.0.0.1:80", "https://[::ffff:127.0.0.1]:443") {
		t.Fatal("IP aliases not serialized")
	}
	if sameControlHost("http://127.0.0.1", "http://127.0.0.2") || controlHostKey("http://localhost") != "" {
		t.Fatal("unexpected IP identity")
	}
}
