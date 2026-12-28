// Adapted from ThingsPanel P045 first-party Apache-2.0 scoped control (e432e3ca); P044 zero-only Sessy stop.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const controlPrefix = "plugin/sessy-local/devices/command/"

var controlTopicID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type controlBinding struct {
	number, tenant string
	ctx            context.Context
	cancel         context.CancelFunc
	subscribed     bool
}

func (c *controlBinding) clear() {
	if c.cancel != nil {
		c.cancel()
	}
	*c = controlBinding{}
}
func (h *handler) disableControl() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range h.bound {
		if b.control.ctx != nil {
			b.control.clear()
			if b.client != nil {
				b.client.Disconnect(100)
				b.client = nil
			}
		}
	}
}
func controlHostKey(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil {
		return ""
	}
	return ip.String()
}
func sameControlHost(a, b string) bool {
	key := controlHostKey(a)
	return key != "" && key == controlHostKey(b)
}
func eligibleControlMessage(m mqtt.Message) bool {
	// MQTT's DUP flag declares retransmission even if this process has no
	// corresponding ID in its bounded dedup store (e.g. after restart).
	// Fail closed; a fresh operator command is required, never replay.
	return m != nil && !m.Retained() && !m.Duplicate() && m.Qos() == 1 && len(m.Payload()) <= 4096
}
func validEntitlement(dev, cfg map[string]any, token string) (string, string, bool) {
	n, tenant := value(dev, "device_number"), value(dev, "tenant_id")
	c, err := parseConfig(cfg)
	remote := value(cfg, "remote_id")
	literalIP := controlHostKey(c.BaseURL) != ""
	ok := err == nil && literalIP && c.Model == "smart-battery" && remote == c.StaticDeviceID &&
		value(cfg, "device_number") == deviceNumber(c, remote) && cfg["control_enabled"] == true &&
		cfg["control_api_version"] == "1.1.0"
	return n, tenant, ok && token != "" && controlTopicID.MatchString(n) && tenant != "" &&
		dev["is_enabled"] == "enabled" && dev["activate_flag"] == "active"
}
func (h *handler) applyControlEntitlement(id string, dev, cfg map[string]any, token string) {
	number, tenant, ok := validEntitlement(dev, cfg, token)
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.bound[id]
	if b == nil {
		return
	}
	if !ok || b.token != token || !sameConfig(b.raw, cfg) {
		if b.control.ctx != nil {
			b.control.clear()
			if b.client != nil {
				b.client.Disconnect(100)
				b.client = nil
			}
		}
		return
	}
	if b.control.ctx != nil && b.control.number == number && b.control.tenant == tenant {
		return
	}
	b.control.clear()
	if b.client != nil {
		b.client.Disconnect(100)
		b.client = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.control = controlBinding{number: number, tenant: tenant, ctx: ctx, cancel: cancel}
	slog.Info("control entitlement ready")
}
func (h *handler) ensureControlSubscriptionLocked(id string, b *binding) error {
	if h.platform == nil || h.info.ServiceIdentifier != "sessy-local" || b.control.ctx == nil || b.control.subscribed || b.client == nil || !b.client.IsConnected() {
		return nil
	}
	number := b.control.number
	gen := b.generation
	client := b.client
	filter := controlPrefix + number + "/+"
	t := b.client.Subscribe(filter, 1, func(c mqtt.Client, m mqtt.Message) {
		// No arbitrary subscription, retained control, backlog queue, or real work in MQTT callback.
		if c != client || !eligibleControlMessage(m) {
			return
		}
		topic := m.Topic()
		expected := controlPrefix + number + "/"
		if !strings.HasPrefix(topic, expected) {
			return
		}
		messageID := strings.TrimPrefix(topic, expected)
		if !controlTopicID.MatchString(messageID) {
			return
		}
		slog.Info("control scoped message received")
		payload := append([]byte(nil), m.Payload()...)
		select {
		case h.controlSlots <- struct{}{}:
			go func() {
				defer func() { <-h.controlSlots }()
				h.handleMQTTControl(id, gen, c, number, messageID, payload)
			}()
		default:
		}
	})
	if !t.WaitTimeout(3*time.Second) || t.Error() != nil {
		slog.Warn("control scoped subscription unavailable")
		return errors.New("scoped command subscription failed")
	}
	// An MQTT SUBACK may be successful at the packet level even when its
	// individual filter was denied (0x80). Do not consider the subscription
	// active until the broker explicitly grants the exact QoS1 filter.
	// On denial, keep subscribed=false and retry at a later telemetry cycle.
	token, ok := t.(*mqtt.SubscribeToken)
	if !ok || !controlSubscriptionGranted(filter, token.Result()) {
		slog.Warn("control scoped subscription denied")
		return errors.New("scoped command subscription not granted")
	}
	b.control.subscribed = true
	slog.Info("control scoped subscription granted")
	return nil
}
func controlSubscriptionGranted(filter string, result map[string]byte) bool {
	qos, ok := result[filter]
	return ok && len(result) == 1 && qos == 1
}

func parseStopCommand(payload []byte) error {
	// Exact method and explicit confirm=true; duplicate/unknown keys fail closed.
	d := json.NewDecoder(strings.NewReader(string(payload)))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return errors.New("invalid command")
	}
	seen := map[string]bool{}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		if e != nil || !ok || seen[key] {
			return errors.New("invalid key")
		}
		seen[key] = true
		switch key {
		case "method":
			var m string
			if d.Decode(&m) != nil || m != "stop_power" {
				return errors.New("unsupported command")
			}
		case "params":
			t, e = d.Token()
			if e != nil || t != json.Delim('{') {
				return errors.New("invalid params")
			}
			k, e := d.Token()
			if e != nil || k != "confirm" {
				return errors.New("confirm required")
			}
			v, e := d.Token()
			if e != nil || v != true {
				return errors.New("explicit true required")
			}
			t, e = d.Token()
			if e != nil || t != json.Delim('}') {
				return errors.New("unexpected params")
			}
		default:
			return errors.New("unknown command key")
		}
	}
	t, e = d.Token()
	if e != nil || t != json.Delim('}') || !seen["method"] || !seen["params"] {
		return errors.New("missing fields")
	}
	if _, e = d.Token(); e != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}
func freshControlRow(raw []byte, id, number, tenant, token string, cfg map[string]any) bool {
	var accesses []map[string]any
	if json.Unmarshal(raw, &accesses) != nil {
		return false
	}
	hits := 0
	accepted := false
	expected, err := parseConfig(cfg)
	if err != nil {
		return false
	}
	for _, a := range accesses {
		v := parseMap(a["voucher"])
		items, _ := a["devices"].([]any)
		for _, item := range items {
			dev, _ := item.(map[string]any)
			if value(dev, "id") != id {
				if other, err := parseConfig(v); err == nil && sameControlHost(other.BaseURL, expected.BaseURL) {
					return false
				}
				continue
			}
			hits++
			protocol := parseMap(dev["protocol_config"])
			c := clone(v)
			delete(c, "control_enabled")
			delete(c, "control_api_version")
			c["remote_id"] = protocol["remote_id"]
			c["device_number"] = protocol["device_number"]
			if protocol["control_enabled"] == true {
				c["control_enabled"] = true
				c["control_api_version"] = protocol["control_api_version"]
			}
			t := value(parseMap(dev["voucher"]), "username")
			n, ten, ok := validEntitlement(dev, c, t)
			accepted = ok && n == number && ten == tenant && t == token && sameConfig(c, cfg)
		}
	}
	return hits == 1 && accepted
}
func (h *handler) handleMQTTControl(id string, gen uint64, client mqtt.Client, number, messageID string, payload []byte) {
	h.mu.Lock()
	b := h.bound[id]
	if b == nil || b.generation != gen || b.client != client || b.control.ctx == nil || b.control.number != number || !b.control.subscribed {
		h.mu.Unlock()
		slog.Warn("control scoped binding mismatch")
		return
	}
	// Dedup all IDs before any downstream action, including failures; bounded, fail closed.
	key := id + "\x00" + messageID
	now := time.Now()
	for k, v := range h.controlSeen {
		if now.Sub(v) > 24*time.Hour {
			delete(h.controlSeen, k)
		}
	}
	if _, dup := h.controlSeen[key]; dup || len(h.controlSeen) >= 4096 {
		h.mu.Unlock()
		return
	}
	h.controlSeen[key] = now
	for other, candidate := range h.bound {
		if other != id && sameControlHost(candidate.config.BaseURL, b.config.BaseURL) {
			h.mu.Unlock()
			return
		}
	}
	keyIP := controlHostKey(b.config.BaseURL)
	if keyIP == "" || h.controlBusy[keyIP] {
		h.mu.Unlock()
		return
	}
	h.controlBusy[keyIP] = true
	origin := keyIP
	defer func() { h.mu.Lock(); delete(h.controlBusy, origin); h.mu.Unlock() }()
	parent := b.control.ctx
	cfg := clone(b.raw)
	token := b.token
	tenant := b.control.tenant
	pc := b.config
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	raw, e := h.platform.ServiceAccessList(ctx)
	if e != nil || !freshControlRow(raw, id, number, tenant, token, cfg) || ctx.Err() != nil {
		slog.Warn("control fresh entitlement rejected")
		return
	}
	slog.Info("control fresh entitlement verified")
	e = parseStopCommand(payload)
	result := 1
	if e == nil {
		st, er := h.stateFor(pc)
		if er == nil && st.mu.TryLock() {
			e = performStopCandidate(ctx, pc, h.allowedCIDRs, func() bool {
				refreshed, err := h.platform.ServiceAccessList(ctx)
				return err == nil && freshControlRow(refreshed, id, number, tenant, token, cfg) && ctx.Err() == nil
			})
			st.next = time.Time{}
			st.mu.Unlock()
			if e == nil {
				result = 0
				slog.Info("control upstream readback confirmed")
			} else {
				slog.Warn("control upstream readback unconfirmed")
			}
		} else {
			slog.Warn("control poll busy or unavailable")
		}
	} else {
		slog.Warn("control unsupported command payload")
	}
	// Result 0 only after verified upstream ACK and fresh independent downstream readback.
	// Never publish command parameters as telemetry. Polling observes measured state normally.
	if result == 0 {
		raw, err := h.platform.ServiceAccessList(ctx)
		if err != nil || !freshControlRow(raw, id, number, tenant, token, cfg) {
			return
		}
	}
	if ctx.Err() != nil {
		slog.Warn("control cancelled before acknowledgement")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	b = h.bound[id]
	if b == nil || b.generation != gen || b.client != client || b.control.ctx != parent || !client.IsConnected() {
		slog.Warn("control binding changed before acknowledgement")
		return
	}
	body := []byte(`{"result":1,"errcode":"control_unconfirmed"}`)
	if result == 0 {
		body = []byte(`{"result":0}`)
	}
	t := client.Publish("devices/command/response/"+messageID, 1, false, body)
	if t.WaitTimeout(2*time.Second) && t.Error() == nil {
		slog.Info("control acknowledgement MQTT publish accepted")
	} else {
		slog.Warn("control acknowledgement MQTT publish unavailable")
	}
}
