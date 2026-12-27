package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type sessyConfig struct {
	Model            string `json:"model"`
	BaseURL          string `json:"base_url"`
	StaticDeviceID   string `json:"physical_id"`
	IntervalSeconds  int    `json:"interval_seconds"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	PhaseVoltageUnit string `json:"battery_phase_voltage_unit,omitempty"`
	Username         string `json:"-"`
	Password         string `json:"-"`
}
type sample struct {
	ID, Name string
	Values   map[string]any
	Observed time.Time
	Err      error
}

var physicalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func parseConfig(v map[string]any) (sessyConfig, error) {
	var c sessyConfig
	raw, ok := v["sessy_config"]
	if !ok {
		return c, errors.New("sessy_config required")
	}
	var b []byte
	switch x := raw.(type) {
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(x)
	}
	if len(b) > 8192 {
		return c, errors.New("config too large")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("invalid sessy_config")
	}
	if s, ok := v["auth_username"]; ok {
		if c.Username, ok = s.(string); !ok {
			return c, errors.New("invalid credentials")
		}
	}
	if s, ok := v["auth_password"]; ok {
		if c.Password, ok = s.(string); !ok {
			return c, errors.New("invalid credentials")
		}
	}
	if err := c.validate(); err != nil {
		return c, err
	}
	return c, nil
}
func (c *sessyConfig) validate() error {
	u, e := url.Parse(c.BaseURL)
	if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") {
		return errors.New("base_url must be an HTTP(S) origin with no path/query/credentials")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && blockedAddress(ip) {
		return errors.New("forbidden address")
	}
	if !physicalID.MatchString(c.StaticDeviceID) {
		return errors.New("physical_id must be an explicit stable operator asset ID")
	}
	c.BaseURL = u.Scheme + "://" + strings.ToLower(u.Host)
	if c.IntervalSeconds == 0 {
		c.IntervalSeconds = 15
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 5
	}
	if c.IntervalSeconds < 5 || c.IntervalSeconds > 86400 || c.TimeoutSeconds < 1 || c.TimeoutSeconds > 30 {
		return errors.New("poll interval or timeout out of range")
	}
	if len(c.Username) > 256 || len(c.Password) > 4096 || strings.ContainsAny(c.Username+c.Password, "\r\n\x00") || strings.Contains(c.Username, ":") || (c.Username == "") != (c.Password == "") {
		return errors.New("invalid Basic credentials")
	}
	switch c.Model {
	case "smart-battery":
		if c.Username == "" {
			return errors.New("battery requires Basic credentials")
		}
		if c.PhaseVoltageUnit != "mV" && c.PhaseVoltageUnit != "V" {
			return errors.New("select verified battery_phase_voltage_unit mV or V")
		}
	case "p1":
		if c.PhaseVoltageUnit != "" {
			return errors.New("battery_phase_voltage_unit not valid for P1")
		}
	default:
		return errors.New("unknown Sessy model")
	}
	return nil
}
func groupKey(c sessyConfig) string {
	b, _ := json.Marshal(struct {
		Config             sessyConfig
		Username, Password string
	}{c, c.Username, c.Password})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func deviceNumber(c sessyConfig, id string) string {
	h := sha256.Sum256([]byte(c.Model + "\x00" + id))
	return "sessy-" + hex.EncodeToString(h[:12])
}
func node(doc any, path ...string) (any, bool) {
	v := doc
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok = m[k]
		if !ok {
			return nil, false
		}
	}
	return v, v != nil
}
func number(doc any, path ...string) (float64, error) {
	v, ok := node(doc, path...)
	n, yes := v.(json.Number)
	if !ok || !yes {
		return 0, errors.New("missing or invalid numeric field")
	}
	f, e := n.Float64()
	if e != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("non-finite numeric field")
	}
	return f, nil
}
func statusOK(doc any, required bool) bool {
	m, ok := doc.(map[string]any)
	if !ok {
		return false
	}
	v, ok := m["status"]
	if !ok {
		return !required
	}
	s, ok := v.(string)
	return ok && s == "ok"
}
func endpoint(c sessyConfig, path string) *url.URL { u, _ := url.Parse(c.BaseURL + path); return u }
func battery(ctx context.Context, c sessyConfig, cl *http.Client, now time.Time) (map[string]any, error) {
	p, e := fetch(ctx, cl, c, endpoint(c, "/api/v1/power/status"), now)
	if e != nil {
		return nil, e
	}
	if !statusOK(p, false) {
		return nil, errors.New("battery power status rejected")
	}
	b, e := fetch(ctx, cl, c, endpoint(c, "/api/v1/energy/status"), now)
	if e != nil {
		return nil, e
	}
	if !statusOK(b, false) {
		return nil, errors.New("battery energy status rejected")
	}
	power, e := number(p, "sessy", "power")
	if e != nil {
		return nil, e
	}
	soc, e := number(p, "sessy", "state_of_charge")
	if e != nil || soc < 0 || soc > 1 {
		return nil, errors.New("invalid state of charge")
	}
	imported, e := number(b, "sessy_energy", "import_wh")
	if e != nil || imported < 0 {
		return nil, errors.New("invalid battery import counter")
	}
	exported, e := number(b, "sessy_energy", "export_wh")
	if e != nil || exported < 0 {
		return nil, errors.New("invalid battery export counter")
	}
	v := map[string]any{"battery_power_w": power, "soc_pct": soc * 100, "charged_energy_kwh": imported / 1000, "discharged_energy_kwh": exported / 1000}
	for i := 1; i <= 3; i++ {
		phase := fmt.Sprintf("renewable_energy_phase%d", i)
		val, e := number(p, phase, "voltage_rms")
		if e != nil || val < 0 {
			return nil, errors.New("invalid phase voltage")
		}
		if c.PhaseVoltageUnit == "mV" {
			val /= 1000
		}
		if val > 500 {
			return nil, errors.New("phase voltage outside expected scale; verify unit")
		}
		v[fmt.Sprintf("voltage_l%d_v", i)] = val
	}
	return v, nil
}
func p1(ctx context.Context, c sessyConfig, cl *http.Client, now time.Time) (map[string]any, error) {
	d, e := fetch(ctx, cl, c, endpoint(c, "/api/v2/p1/details"), now)
	if e != nil {
		return nil, e
	}
	state, _ := node(d, "state")
	if !statusOK(d, true) || state != "P1_OK" {
		return nil, errors.New("P1 telegram unavailable")
	}
	power, e := number(d, "power_total")
	if e != nil {
		return nil, e
	}
	var imp, exp float64
	for i := 1; i <= 2; i++ {
		x, e := number(d, fmt.Sprintf("power_consumed_tariff%d", i))
		if e != nil || x < 0 {
			return nil, errors.New("invalid import counter")
		}
		imp += x
		y, e := number(d, fmt.Sprintf("power_produced_tariff%d", i))
		if e != nil || y < 0 {
			return nil, errors.New("invalid export counter")
		}
		exp += y
	}
	if math.IsInf(imp, 0) || math.IsInf(exp, 0) {
		return nil, errors.New("counter overflow")
	}
	v := map[string]any{"grid_power_w": power, "import_energy_kwh": imp / 1000, "export_energy_kwh": exp / 1000, "net_energy_kwh": (imp - exp) / 1000}
	for i := 1; i <= 3; i++ {
		for _, f := range []struct{ raw, key string }{{"voltage", "v"}, {"current", "a"}} {
			name := fmt.Sprintf("%s_l%d", f.raw, i)
			n, e := number(d, name)
			if e != nil || n < 0 {
				return nil, errors.New("invalid P1 phase measurement")
			}
			v[name+"_"+f.key] = n / 1000
			v[name+"_zero_or_unavailable"] = n == 0
		}
	}
	return v, nil
}
func poll(ctx context.Context, c sessyConfig, cl *http.Client, now time.Time) ([]sample, error) {
	// Both battery reads must succeed for one coherent batch. No partial/stale energy.
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	var v map[string]any
	var err error
	switch c.Model {
	case "smart-battery":
		v, err = battery(ctx, c, cl, now)
	case "p1":
		v, err = p1(ctx, c, cl, now)
	default:
		err = errors.New("unsupported model")
	}
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return []sample{{ID: c.StaticDeviceID, Name: "Sessy " + c.Model + " " + c.StaticDeviceID, Values: v, Observed: now.UTC()}}, nil
}
