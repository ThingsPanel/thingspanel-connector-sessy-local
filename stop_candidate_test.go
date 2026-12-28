package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type stopFixture struct {
	writes   atomic.Int32
	power    atomic.Int64
	setpoint atomic.Int64
	fault    atomic.Int64
}

func newStopFixture() *stopFixture {
	f := &stopFixture{}
	f.power.Store(700)
	f.setpoint.Store(700)
	return f
}
func (f *stopFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if !ok || u != "fixture-user" || p != "fixture-pass" {
		w.WriteHeader(401)
		return
	}
	fault := f.fault.Load()
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/v1/power/active_strategy":
		mode := "POWER_STRATEGY_API"
		if fault == 1 {
			mode = "POWER_STRATEGY_NOM"
		}
		fmt.Fprintf(w, `{"status":"ok","strategy":%q}`, mode)
	case r.Method == "GET" && r.URL.Path == "/api/v1/power/status":
		override := fault == 2
		state := "SYSTEM_STATE_RUNNING_SAFE"
		if fault == 3 {
			state = "SYSTEM_STATE_OVERRIDE_OVERFREQUENCY"
		}
		if fault == 4 {
			fmt.Fprint(w, `{"status":"ok","sessy":{"power":0}}`)
			return
		}
		fmt.Fprintf(w, `{"status":"ok","sessy":{"power":%d,"power_setpoint":%d,"state_of_charge":0.6,"strategy_overridden":%t,"system_state":%q},"renewable_energy_phase1":{"voltage_rms":227500},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":231200}}`, f.power.Load(), f.setpoint.Load(), override, state)
	case r.Method == "GET" && r.URL.Path == "/api/v1/energy/status":
		fmt.Fprint(w, batteryEnergy)
	case r.Method == "POST" && r.URL.Path == "/api/v1/power/setpoint":
		b, _ := io.ReadAll(r.Body)
		if string(b) != `{"setpoint":0}` || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(400)
			return
		}
		f.writes.Add(1)
		if fault == 5 {
			w.WriteHeader(500)
			return
		}
		if fault == 6 {
			fmt.Fprint(w, `{"status":"error"}`)
			return
		}
		if fault == 7 {
			w.Header().Set("Location", "/danger")
			w.WriteHeader(307)
			return
		}
		f.setpoint.Store(0)
		if fault != 8 {
			f.power.Store(0)
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	default:
		w.WriteHeader(404)
	}
}
func TestStopCandidateIndependentReadback(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fault      int64
		wantWrites int32
		ok         bool
		entitled   bool
	}{
		{"correct", 0, 1, true, true}, {"wrong-mode", 1, 0, false, true}, {"override", 2, 0, false, true}, {"unsafe-state", 3, 0, false, true}, {"missing-fields", 4, 0, false, true}, {"http-error", 5, 1, false, true}, {"business-error", 6, 1, false, true}, {"redirect", 7, 1, false, true}, {"setpoint-without-measured-stop", 8, 1, false, true}, {"revoked-before-write", 0, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStopFixture()
			f.fault.Store(tc.fault)
			u := httptest.NewServer(f)
			defer u.Close()
			c := configured(t, voucher(u.URL, "smart-battery"))
			allowed, _ := parseAllowCIDRs("127.0.0.1/32")
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			err := performStopCandidate(ctx, c, allowed, func() bool { return tc.entitled })
			if (err == nil) != tc.ok || f.writes.Load() != tc.wantWrites {
				t.Fatalf("error=%v writes=%d", err, f.writes.Load())
			}
			if tc.ok && (f.power.Load() != 0 || f.setpoint.Load() != 0) {
				t.Fatal("no measured stop")
			}
		})
	}
}
func TestStopCandidateUnauthorizedOrCancelled(t *testing.T) {
	f := newStopFixture()
	u := httptest.NewServer(f)
	defer u.Close()
	c := configured(t, voucher(u.URL, "smart-battery"))
	allowed, _ := parseAllowCIDRs("127.0.0.1/32")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if performStopCandidate(ctx, c, allowed, func() bool { return true }) == nil {
		t.Fatal("cancel accepted")
	}
	if performStopCandidate(context.Background(), c, nil, func() bool { return true }) == nil {
		t.Fatal("no CIDR accepted")
	}
	c.Password = "wrong"
	if performStopCandidate(context.Background(), c, allowed, func() bool { return true }) == nil {
		t.Fatal("auth accepted")
	}
	p1 := configured(t, voucher(u.URL, "p1"))
	if performStopCandidate(context.Background(), p1, allowed, func() bool { return true }) == nil {
		t.Fatal("P1 accepted")
	}
	if f.writes.Load() != 0 {
		t.Fatal("unexpected write")
	}
}
