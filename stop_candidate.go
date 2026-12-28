package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Only OEM v1.1.0 API, an already owner-selected Open/API strategy and a
// zero setpoint are supported. No mode change, nonzero dispatch or automatic
// retry is implemented. Never use the requested value as measured telemetry.
func performStopCandidate(ctx context.Context, c sessyConfig, allowed []*net.IPNet, authorize func() bool) error {
	if c.Model != "smart-battery" || c.Username == "" || c.Password == "" || len(allowed) == 0 || authorize == nil {
		return errors.New("unauthorized stop target")
	}
	client := makeHTTPClient(c, allowed...)
	defer client.CloseIdleConnections()
	safeMode := func() bool {
		r, err := fetch(ctx, client, c, endpoint(c, "/api/v1/power/active_strategy"), time.Now())
		mode, ok := node(r, "strategy")
		return err == nil && statusOK(r, true) && ok && mode == "POWER_STRATEGY_API"
	}
	read := func() (int64, int64, error) {
		r, err := fetch(ctx, client, c, endpoint(c, "/api/v1/power/status"), time.Now())
		if err != nil || !statusOK(r, true) {
			return 0, 0, errors.New("fresh power status unavailable")
		}
		overridden, ok := node(r, "sessy", "strategy_overridden")
		state, ok2 := node(r, "sessy", "system_state")
		if !ok || overridden != false || !ok2 || (state != "SYSTEM_STATE_RUNNING_SAFE" && state != "SYSTEM_STATE_STANDBY") {
			return 0, 0, errors.New("active override or unsupported state")
		}
		readInt := func(key string) (int64, error) {
			v, ok := node(r, "sessy", key)
			n, yes := v.(json.Number)
			if !ok || !yes {
				return 0, errors.New("missing measured state")
			}
			return n.Int64()
		}
		set, e := readInt("power_setpoint")
		p, e2 := readInt("power")
		if e != nil || e2 != nil {
			return 0, 0, errors.New("invalid measured state")
		}
		return set, p, nil
	}
	if ctx.Err() != nil || !safeMode() {
		return errors.New("Open mode not confirmed")
	}
	if _, _, err := read(); err != nil {
		return err
	}
	if !authorize() || ctx.Err() != nil {
		return errors.New("fresh entitlement unavailable")
	}
	// Only literal body; no device-provided URL, arbitrary parameters or command method.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(c, "/api/v1/power/setpoint").String(), strings.NewReader(`{"setpoint":0}`))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.Username, c.Password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	// No body replay on transport failure (including any redirect).
	req.GetBody = nil
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("stop response unavailable")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	resp.Body.Close()
	if err != nil || len(body) > maxBody || resp.StatusCode != 200 {
		return errors.New("stop rejected")
	}
	var ack any
	if json.Unmarshal(body, &ack) != nil || !statusOK(ack, true) {
		return errors.New("stop acknowledgement rejected")
	}
	// Fresh independent readback. Setpoint acceptance alone is not execution.
	for i := 0; i < 8; i++ {
		if ctx.Err() != nil || !safeMode() {
			return errors.New("Open mode no longer confirmed")
		}
		set, p, err := read()
		if err != nil {
			return err
		}
		if set == 0 && p == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("independent stop readback not confirmed")
}
