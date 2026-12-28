package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyntheticStopOneLiteralAndP1Isolation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(p, []byte(`{"username":"fixture","password":"pass","phase":"recovery"}`), 0600); err != nil {
		t.Fatal(err)
	}
	b := httptest.NewServer(fixtureHandler("smart-battery", p))
	defer b.Close()
	p1 := httptest.NewServer(fixtureHandler("p1", p))
	defer p1.Close()
	req := func(origin, method, path, body string, auth bool) (int, string) {
		t.Helper()
		r, e := http.NewRequest(method, origin+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		if auth {
			r.SetBasicAuth("fixture", "pass")
		}
		r.Header.Set("Content-Type", "application/json")
		resp, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		bytes, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		return resp.StatusCode, string(bytes)
	}
	observe := func(origin string) map[string]any {
		code, body := req(origin, "GET", "/__lab/control-observation", "", false)
		var v map[string]any
		if code != 200 || json.Unmarshal([]byte(body), &v) != nil {
			t.Fatal("observer")
		}
		return v
	}
	if got := observe(b.URL); got["writes"] != float64(0) || got["measured"] != float64(390) {
		t.Fatal(got)
	}
	if code, body := req(b.URL, "POST", "/api/v1/power/setpoint", `{"setpoint":0}`, true); code != 200 || body != `{"status":"ok"}` {
		t.Fatal(code, body)
	}
	if got := observe(b.URL); got["writes"] != float64(1) || got["attempts"] != float64(1) || got["measured"] != float64(0) || got["stopped"] != true {
		t.Fatal(got)
	}
	if code, body := req(b.URL, "GET", "/api/v1/power/status", "", true); code != 200 || !strings.Contains(body, `"power":0,"power_setpoint":0`) {
		t.Fatal(code, body)
	}
	if got := observe(p1.URL); got["writes"] != float64(0) || got["measured"] != float64(125) {
		t.Fatal(got)
	}
	if code, _ := req(p1.URL, "POST", "/api/v1/power/setpoint", `{"setpoint":0}`, false); code != 404 {
		t.Fatal("P1 accepted")
	}
	if got := observe(p1.URL); got["attempts"] != float64(1) || got["writes"] != float64(0) || got["measured"] != float64(125) {
		t.Fatal(got)
	}
	if code, _ := req(b.URL, "POST", "/api/v1/power/setpoint", `{"setpoint":100}`, true); code != 400 {
		t.Fatal("nonzero accepted")
	}
	if got := observe(b.URL); got["writes"] != float64(1) || got["attempts"] != float64(2) {
		t.Fatal(got)
	}
}
