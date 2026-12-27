// Isolated synthetic local Sessy REST fixture. No device controls or upstream requests.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"
)

type state struct{ Username, Password, Phase string }

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		var s state
		data, e := os.ReadFile("/fixture/state.json")
		if e != nil || json.Unmarshal(data, &s) != nil || s.Username == "" || s.Password == "" || (s.Phase != "baseline" && s.Phase != "recovery") {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/api/v1/power/status" || r.URL.Path == "/api/v1/energy/status" {
			u, p, ok := r.BasicAuth()
			if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(s.Username)) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(s.Password)) != 1 {
				w.WriteHeader(401)
				return
			}
		}
		var out string
		switch r.URL.Path {
		case "/api/v1/power/status":
			if s.Phase == "baseline" {
				out = `{"status":"ok","sessy":{"power":-610,"state_of_charge":0.42},"renewable_energy_phase1":{"voltage_rms":229000},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":233500}}`
			} else {
				out = `{"status":"ok","sessy":{"power":390,"state_of_charge":0.43},"renewable_energy_phase1":{"voltage_rms":229300},"renewable_energy_phase2":{"voltage_rms":0},"renewable_energy_phase3":{"voltage_rms":233000}}`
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
	srv := http.Server{Addr: ":18081", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if e := srv.ListenAndServe(); e != nil {
		os.Exit(1)
	}
}
