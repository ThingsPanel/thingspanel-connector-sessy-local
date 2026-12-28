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
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			w.WriteHeader(405)
			return
		}
		var s state
		data, e := os.ReadFile("/fixture/state.json")
		if e != nil || json.Unmarshal(data, &s) != nil || s.Username == "" || s.Password == "" || (s.Phase != "baseline" && s.Phase != "recovery" && s.Phase != "invalid") {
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
		case "/api/v2/p1/details":
			if r.Header.Get("Authorization") != "" {
				w.WriteHeader(401)
				return
			}
			if s.Phase == "baseline" {
				out = `{"status":"ok","state":"P1_OK","power_total":-350,"power_consumed_tariff1":3000,"power_consumed_tariff2":1000,"power_produced_tariff1":5000,"power_produced_tariff2":500,"voltage_l1":230000,"voltage_l2":0,"voltage_l3":231000,"current_l1":1300,"current_l2":0,"current_l3":2300}`
			} else if s.Phase == "invalid" {
				fmt.Fprintln(os.Stderr, "T151_INVALID_STATE_SERVED")
				out = `{"status":"ok","state":"P1_DATAVALIDITY_ERR","power_total":99999,"power_consumed_tariff1":99999,"power_consumed_tariff2":99999,"power_produced_tariff1":99999,"power_produced_tariff2":99999,"voltage_l1":99999,"voltage_l2":99999,"voltage_l3":99999,"current_l1":99999,"current_l2":99999,"current_l3":99999}`
			} else {
				out = `{"status":"ok","state":"P1_OK","power_total":125,"power_consumed_tariff1":3200,"power_consumed_tariff2":1100,"power_produced_tariff1":5100,"power_produced_tariff2":600,"voltage_l1":0,"voltage_l2":230500,"voltage_l3":0,"current_l1":0,"current_l2":1400,"current_l3":0}`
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
