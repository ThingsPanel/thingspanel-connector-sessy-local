package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/thingspanel/device-connector-sdk-go"
)

// All numeric fixtures below are independently fabricated, not actual site telemetry.
const batteryPower = `{"status":"ok","sessy":{"power":-420,"state_of_charge":0.63},"renewable_energy_phase1":{"voltage_rms":227500},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":231200}}`
const batteryEnergy = `{"status":"ok","sessy_energy":{"import_wh":12500,"export_wh":3400}}`
const p1Details = `{"status":"ok","state":"P1_OK","power_total":-92,"power_consumed_tariff1":1000,"power_consumed_tariff2":2000,"power_produced_tariff1":5000,"power_produced_tariff2":500,"voltage_l1":230000,"voltage_l2":0,"voltage_l3":232000,"current_l1":1500,"current_l2":0,"current_l3":2300}`

func fixture(t *testing.T, fail *atomic.Bool, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
			w.WriteHeader(405)
			return
		}
		requests.Add(1)
		switch r.URL.Path {
		case "/api/v1/power/status", "/api/v1/energy/status":
			u, p, ok := r.BasicAuth()
			if !ok || u != "fixture-user" || p != "fixture-pass" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/api/v1/power/status" {
				fmt.Fprint(w, batteryPower)
				return
			}
			if fail.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, batteryEnergy)
		case "/api/v2/p1/details":
			if r.Header.Get("Authorization") != "" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, p1Details)
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(404)
		}
	}))
}
func voucher(origin, model string) map[string]any {
	c := map[string]any{"base_url": origin, "model": model, "physical_id": "asset-1"}
	v := map[string]any{"sessy_config": c, "remote_id": "asset-1"}
	if model == "smart-battery" {
		c["battery_phase_voltage_unit"] = "mV"
		v["auth_username"] = "fixture-user"
		v["auth_password"] = "fixture-pass"
	}
	return v
}
func configured(t *testing.T, v map[string]any) sessyConfig {
	t.Helper()
	c, e := parseConfig(v)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestBothModelPollAndFailClosed(t *testing.T) {
	var fail atomic.Bool
	var req atomic.Int32
	server := fixture(t, &fail, &req)
	defer server.Close()
	ctx := context.Background()
	b := configured(t, voucher(server.URL, "smart-battery"))
	if b.IntervalSeconds != 15 || b.TimeoutSeconds != 5 {
		t.Fatal("default config not retained")
	}
	samples, e := poll(ctx, b, makeHTTPClient(b), time.Now())
	if e != nil || len(samples) != 1 {
		t.Fatalf("battery poll: %v", e)
	}
	val := samples[0].Values
	for k, want := range map[string]float64{"battery_power_w": -420, "soc_pct": 63, "charged_energy_kwh": 12.5, "discharged_energy_kwh": 3.4, "voltage_l1_v": 227.5, "voltage_l2_v": 0, "voltage_l3_v": 231.2} {
		if val[k] != want {
			t.Fatalf("unexpected %s=%v", k, val[k])
		}
	}
	if req.Load() != 2 {
		t.Fatal("battery must read both endpoints exactly once")
	}
	fail.Store(true)
	if a, e := poll(ctx, b, makeHTTPClient(b), time.Now()); e == nil || len(a) != 0 {
		t.Fatal("partial battery data should not be emitted")
	}
	p := configured(t, voucher(server.URL, "p1"))
	a, e := poll(ctx, p, makeHTTPClient(p), time.Now())
	if e != nil || len(a) != 1 {
		t.Fatal(e)
	}
	v := a[0].Values
	for k, want := range map[string]float64{"grid_power_w": -92, "import_energy_kwh": 3, "export_energy_kwh": 5.5, "net_energy_kwh": -2.5, "current_l1_a": 1.5, "current_l2_a": 0, "voltage_l1_v": 230} {
		if v[k] != want {
			t.Fatalf("unexpected %s=%v", k, v[k])
		}
	}
	if v["current_l2_zero_or_unavailable"] != true || v["voltage_l1_zero_or_unavailable"] != false {
		t.Fatal("missing firmware zero ambiguity flag")
	}
}
func TestDataErrorsAndUnitModes(t *testing.T) {
	tests := []struct {
		name, model, power, energy string
		good                       bool
	}{
		{"soc-range", "smart-battery", strings.Replace(batteryPower, "0.63", "1.3", 1), batteryEnergy, false},
		{"missing-energy", "smart-battery", batteryPower, `{"status":"ok","sessy_energy":{"import_wh":100}}`, false},
		{"energy-null-status", "smart-battery", batteryPower, strings.Replace(batteryEnergy, `"ok"`, `null`, 1), false},
		{"explicit-error", "smart-battery", strings.Replace(batteryPower, `"ok"`, `"error"`, 1), batteryEnergy, false},
		{"bad-p1-state", "p1", strings.Replace(p1Details, "P1_OK", "P1_NOT_CONNECTED", 1), "", false},
		{"missing-p1", "p1", strings.Replace(p1Details, `"current_l2":0`, `"current_l2":null`, 1), "", false},
		{"v-scale", "smart-battery", strings.ReplaceAll(strings.ReplaceAll(batteryPower, "227500", "227.5"), "231200", "231.2"), batteryEnergy, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/energy/status" {
					fmt.Fprint(w, tc.energy)
				} else {
					fmt.Fprint(w, tc.power)
				}
			}))
			defer s.Close()
			c := configured(t, voucher(s.URL, tc.model))
			if tc.name == "v-scale" {
				c.PhaseVoltageUnit = "V"
			}
			a, e := poll(context.Background(), c, makeHTTPClient(c), time.Now())
			if (tc.good && e != nil) || (!tc.good && (e == nil || len(a) > 0)) {
				t.Fatalf("invalid result %v %v", a, e)
			}
			if tc.good && a[0].Values["voltage_l1_v"] != 227.5 {
				t.Fatal("V mode wrong")
			}
		})
	}
}
func TestSDKDiscoveryReconcileLifecycle(t *testing.T) {
	var fail atomic.Bool
	var req atomic.Int32
	up := fixture(t, &fail, &req)
	defer up.Close()
	v := voucher(up.URL, "smart-battery")
	c := configured(t, v)
	// Address and credentials do not change the original physical discovery ID.
	other := c
	other.BaseURL = "https://192.0.2.40"
	other.Password = "rotated"
	if deviceNumber(c, c.StaticDeviceID) != deviceNumber(other, other.StaticDeviceID) || groupKey(c) == groupKey(other) {
		t.Fatal("identity/cache separation")
	}
	var present atomic.Bool
	present.Store(true)
	var tokenMu sync.Mutex
	deviceToken := "device-1"
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/plugin/service/access/list" || r.Header.Get("Authorization") != "Bearer runtime-only" {
			w.WriteHeader(403)
			return
		}
		tokenMu.Lock()
		defer tokenMu.Unlock()
		devices := []any{}
		if present.Load() {
			devices = append(devices, map[string]any{"id": "platform-device", "device_number": "svc-namespaced", "protocol_config": map[string]any{"remote_id": "asset-1", "device_number": deviceNumber(c, c.StaticDeviceID), "sessy_config": "must-not-override", "auth_password": "must-not-override"}, "voucher": map[string]any{"username": deviceToken}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"voucher": v, "devices": devices}}})
	}))
	defer platform.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "sessy-local", InstanceID: "test", RuntimeToken: "runtime-only", BackendURL: platform.URL}
	h := newHandler(info)
	server := httptest.NewServer(sdk.NewServer(info, h))
	defer server.Close()
	get := func(p string) string {
		r, e := http.Get(server.URL + p)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		var val any
		if e = json.NewDecoder(r.Body).Decode(&val); e != nil {
			t.Fatal(e)
		}
		return marshal(val)
	}
	if !strings.Contains(get("/health"), "sessy-local") || !strings.Contains(get("/api/v1/form/config"), "sessy_config") {
		t.Fatal("missing SDK health/form")
	}
	body := get("/api/v1/plugin/device/list?voucher=" + url.QueryEscape(marshal(v)) + "&page=1&page_size=1")
	var wire struct {
		Data sdk.DeviceListResponse `json:"data"`
	}
	if json.Unmarshal([]byte(body), &wire) != nil || len(wire.Data.List) != 1 {
		t.Fatal("invalid discovery")
	}
	discovered := wire.Data.List[0]
	pc := parseMap(discovered.ProtocolConfig)
	if pc["device_number"] != discovered.DeviceNumber || pc["remote_id"] != "asset-1" || len(pc) != 2 || strings.Contains(body, "fixture-pass") || strings.Contains(body, "fixture-user") {
		t.Fatal("discovery mismatch/credential leak")
	}
	ctx := context.Background()
	client := sdk.NewPlatformClient(info, nil)
	var seen []bool
	var tokens []string
	h.publishOverride = func(id, token string, p map[string]any, online bool) error {
		if id != "platform-device" {
			t.Error("wrong platform ID")
		}
		seen = append(seen, online)
		tokens = append(tokens, token)
		if online && p["battery_power_w"] != float64(-420) {
			t.Error("wrong payload")
		}
		if !online && p != nil {
			t.Error("offline had telemetry")
		}
		return nil
	}
	if e := reconcileOnce(ctx, client, h); e != nil || len(h.jobs()) != 1 {
		t.Fatal("reconcile failed", e)
	}
	old := h.jobs()[0]
	h.runJob(ctx, old)
	h.runJob(ctx, old)
	if len(seen) != 1 || !seen[0] {
		t.Fatal("cache telemetry not deduped")
	}
	reset := func(j pollJob) {
		s, e := h.stateFor(j.cfg)
		if e != nil {
			t.Fatal(e)
		}
		s.mu.Lock()
		s.next = time.Time{}
		s.mu.Unlock()
	}
	reset(old)
	fail.Store(true)
	h.runJob(ctx, old)
	reset(old)
	fail.Store(false)
	h.runJob(ctx, old)
	if len(seen) != 3 || seen[1] || !seen[2] {
		t.Fatal("failure/recovery not reflected")
	}
	tokenMu.Lock()
	deviceToken = "device-2"
	tokenMu.Unlock()
	if e := reconcileOnce(ctx, client, h); e != nil {
		t.Fatal(e)
	}
	h.runJob(ctx, old)
	if len(seen) != 3 {
		t.Fatal("obsolete generation published")
	}
	fresh := h.jobs()[0]
	reset(fresh)
	h.runJob(ctx, fresh)
	if len(seen) != 4 || tokens[3] != "device-2" {
		t.Fatal("credential rotation not applied")
	}
	present.Store(false)
	if e := reconcileOnce(ctx, client, h); e != nil || len(h.jobs()) != 0 {
		t.Fatal("unbind failed")
	}
	h.runJob(ctx, fresh)
	if len(seen) != 4 {
		t.Fatal("unbound device published")
	}
	resp, e := http.Post(server.URL+"/api/v1/device/command", "application/json", strings.NewReader(`{"device_id":"platform-device","command":{"set":1}}`))
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		t.Fatal("write accepted")
	}
}
func TestNetworkAndCredentialsFailClosed(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	c := configured(t, voucher(redirect.URL, "smart-battery"))
	if a, e := poll(context.Background(), c, makeHTTPClient(c), time.Now()); e == nil || len(a) > 0 || leaked.Load() {
		t.Fatal("redirect followed")
	}
	n, _ := parseAllowCIDRs("192.0.2.1/32")
	if _, e := poll(context.Background(), c, makeHTTPClient(c, n...), time.Now()); e == nil {
		t.Fatal("allowlist bypass")
	}
	if _, e := parseAllowCIDRs("0.0.0.0/0"); e == nil {
		t.Fatal("universal CIDR permitted")
	}
	for _, origin := range []string{"http://user:password@192.0.2.1", "http://192.0.2.1/api/v1/power/status", "http://192.0.2.1/?x=1", "http://169.254.169.254"} {
		if _, e := parseConfig(voucher(origin, "p1")); e == nil {
			t.Fatal("invalid origin allowed")
		}
	}
	v := voucher(redirect.URL, "smart-battery")
	delete(v, "auth_password")
	if _, e := parseConfig(v); e == nil {
		t.Fatal("anonymous battery allowed")
	}
}
