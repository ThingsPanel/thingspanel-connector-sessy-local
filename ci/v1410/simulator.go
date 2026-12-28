// Disposable synthetic Sessy REST fixture. No upstream/physical device requests.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

type state struct{ Username, Password, Phase string }

func fixtureHandler(role, statePath string) http.Handler {
	if role != "smart-battery" && role != "p1" {
		panic("invalid synthetic fixture role")
	}
	var attempts, writes atomic.Int64
	var stopped atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/__lab/control-observation" {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
				w.WriteHeader(403)
				return
			}
			var s state
			data, e := os.ReadFile(statePath)
			if e != nil || json.Unmarshal(data, &s) != nil {
				w.WriteHeader(503)
				return
			}
			measured := -610
			if s.Phase == "recovery" {
				measured = 390
			}
			if role == "p1" {
				measured = -350
				if s.Phase == "recovery" {
					measured = 125
				}
			}
			if stopped.Load() {
				measured = 0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"attempts": attempts.Load(), "writes": writes.Load(), "stopped": stopped.Load(), "measured": measured})
			return
		}
		if r.Method == "POST" {
			attempts.Add(1)
		}
		if r.Method != "GET" && !(r.Method == "POST" && r.URL.Path == "/api/v1/power/setpoint") {
			w.WriteHeader(405)
			return
		}
		if (role == "smart-battery" && r.URL.Path == "/api/v2/p1/details") || (role == "p1" && r.URL.Path != "/api/v2/p1/details") {
			w.WriteHeader(404)
			return
		}
		var s state
		data, e := os.ReadFile(statePath)
		if e != nil || json.Unmarshal(data, &s) != nil || s.Username == "" || s.Password == "" || (s.Phase != "baseline" && s.Phase != "recovery") {
			w.WriteHeader(503)
			return
		}
		if role == "smart-battery" {
			u, p, ok := r.BasicAuth()
			if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(s.Username)) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(s.Password)) != 1 {
				w.WriteHeader(401)
				return
			}
		}
		if r.Method == "POST" {
			body, err := io.ReadAll(io.LimitReader(r.Body, 128))
			if err != nil || string(body) != `{"setpoint":0}` || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(400)
				return
			}
			writes.Add(1)
			stopped.Store(true)
			fmt.Fprint(w, `{"status":"ok"}`)
			return
		}
		var out string
		switch r.URL.Path {
		case "/api/v1/power/active_strategy":
			out = `{"status":"ok","strategy":"POWER_STRATEGY_API"}`
		case "/api/v1/power/status":
			if s.Phase == "baseline" {
				out = `{"status":"ok","sessy":{"power":-610,"power_setpoint":-610,"system_state":"SYSTEM_STATE_RUNNING_SAFE","strategy_overridden":false,"state_of_charge":0.42},"renewable_energy_phase1":{"voltage_rms":229000},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":233500}}`
			} else {
				out = `{"status":"ok","sessy":{"power":390,"power_setpoint":390,"system_state":"SYSTEM_STATE_RUNNING_SAFE","strategy_overridden":false,"state_of_charge":0.43},"renewable_energy_phase1":{"voltage_rms":229300},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":233000}}`
			}
			if stopped.Load() {
				out = `{"status":"ok","sessy":{"power":0,"power_setpoint":0,"system_state":"SYSTEM_STATE_STANDBY","strategy_overridden":false,"state_of_charge":0.43},"renewable_energy_phase1":{"voltage_rms":229300},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":233000}}`
			}
		case "/api/v1/energy/status":
			if s.Phase == "baseline" {
				out = `{"status":"ok","sessy_energy":{"import_wh":7250,"export_wh":1250}}`
			} else {
				out = `{"status":"ok","sessy_energy":{"import_wh":7350,"export_wh":1300}}`
			}
		case "/api/v2/p1/details":
			if r.Header.Get("Authorization") != "" {
				w.WriteHeader(401)
				return
			}
			if s.Phase == "baseline" {
				out = `{"status":"ok","state":"P1_OK","power_total":-350,"power_consumed_tariff1":3000,"power_consumed_tariff2":1000,"power_produced_tariff1":5000,"power_produced_tariff2":500,"voltage_l1":230000,"voltage_l2":0,"voltage_l3":231000,"current_l1":1300,"current_l2":0,"current_l3":2300}`
			} else {
				out = `{"status":"ok","state":"P1_OK","power_total":125,"power_consumed_tariff1":3200,"power_consumed_tariff2":1100,"power_produced_tariff1":5100,"power_produced_tariff2":600,"voltage_l1":230500,"voltage_l2":0,"voltage_l3":231100,"current_l1":1400,"current_l2":0,"current_l3":2200}`
			}
		default:
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, out)
	})
	return mux
}
func main() {
	role := os.Getenv("MOCK_SESSY_ROLE")
	if role != "smart-battery" && role != "p1" {
		os.Exit(2)
	}
	mux := fixtureHandler(role, "/fixture/state.json")
	srv := http.Server{Addr: ":18081", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if e := srv.ListenAndServe(); e != nil {
		os.Exit(1)
	}
}
