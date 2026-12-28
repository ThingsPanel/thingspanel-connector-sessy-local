package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	sdk "github.com/thingspanel/device-connector-sdk-go"
)

type pollState struct {
	mu       sync.Mutex
	client   *http.Client
	next     time.Time
	seq      uint64
	failures int
	samples  []sample
	err      error
}
type binding struct {
	config     sessyConfig
	raw        map[string]any
	token      string
	remoteID   string
	generation uint64
	lastSeq    uint64
	client     mqtt.Client
	control    controlBinding
}
type handler struct {
	allowedCIDRs    []*net.IPNet
	info            sdk.ConnectorInfo
	mu              sync.Mutex
	bound           map[string]*binding
	states          map[string]*pollState
	active          map[string]bool
	reconcile       chan struct{}
	nextGeneration  uint64
	platform        *sdk.PlatformClient
	controlSlots    chan struct{}
	controlSeen     map[string]time.Time
	controlBusy     map[string]bool
	publishOverride func(string, string, map[string]any, bool) error
}

func newHandler(info sdk.ConnectorInfo) *handler {
	return &handler{info: info, bound: map[string]*binding{}, states: map[string]*pollState{}, active: map[string]bool{}, reconcile: make(chan struct{}, 1), controlSlots: make(chan struct{}, 8), controlSeen: map[string]time.Time{}, controlBusy: map[string]bool{}}
}
func value(m map[string]any, key string) string { s, _ := m[key].(string); return strings.TrimSpace(s) }
func marshal(v any) string                      { b, _ := json.Marshal(v); return string(b) }
func clone(m map[string]any) map[string]any {
	// Preserve isolation between platform responses and poll workers.
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		return map[string]any{}
	}
	return out
}
func (h *handler) FormConfig(context.Context) (sdk.FormConfig, error) {
	return sdk.FormConfig{Schema: map[string]any{
		"type": "object", "title": "Sessy 本地监测（停止功率须单资产授权）", "properties": map[string]any{
			"sessy_config":  map[string]any{"type": "string", "title": "Sessy 型号和本地地址 JSON（不得含密钥）"},
			"auth_username": map[string]any{"type": "string", "title": "本地设备用户名（电池必填）"},
			"auth_password": map[string]any{"type": "string", "title": "本地设备密码（电池必填）", "inputType": "password"},
		}, "required": []string{"sessy_config"}, "x-order": []string{"sessy_config", "auth_username", "auth_password"},
	}, UISchema: map[string]any{"sessy_config": map[string]any{"ui:widget": "textarea"}, "auth_password": map[string]any{"ui:widget": "password"}}}, nil
}
func (h *handler) FormConfigFor(ctx context.Context, req sdk.FormConfigRequest) (sdk.FormConfig, error) {
	if req.FormType == "CFG" {
		return sdk.FormConfig{Schema: map[string]any{"type": "object", "title": "Sessy 设备绑定", "properties": map[string]any{"remote_id": map[string]any{"type": "string", "title": "远端设备标识"}, "device_number": map[string]any{"type": "string", "title": "外部发现号", "readOnly": true}, "control_enabled": map[string]any{"type": "boolean", "title": "仅允许停止功率（Open模式）", "default": false}, "control_api_version": map[string]any{"type": "string", "title": "已核对设备 API 版本", "enum": []string{"1.1.0"}}}, "required": []string{"remote_id"}}}, nil
	}
	return h.FormConfig(ctx)
}
func (h *handler) RawFormDataFor(_ context.Context, req sdk.FormConfigRequest) (any, bool, error) {
	if req.FormType == "VCRT" {
		return map[string]any{}, true, nil
	}
	return nil, false, nil
}
func (h *handler) stateFor(c sessyConfig) (*pollState, error) {
	key := groupKey(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.states[key]; s != nil {
		return s, nil
	}
	if len(h.states) >= 512 {
		// Bounded state, reclaim only idle, expired, unbound states.
		used := map[string]bool{}
		for _, b := range h.bound {
			used[groupKey(b.config)] = true
		}
		for k, s := range h.states {
			if used[k] || h.active[k] || !s.mu.TryLock() {
				continue
			}
			if time.Now().After(s.next.Add(10 * time.Minute)) {
				s.client.CloseIdleConnections()
				delete(h.states, k)
			}
			s.mu.Unlock()
		}
		if len(h.states) >= 512 {
			return nil, errors.New("poll state capacity reached")
		}
	}
	s := &pollState{client: makeHTTPClient(c, h.allowedCIDRs...)}
	h.states[key] = s
	return s, nil
}
func (s *pollState) samplesDue(ctx context.Context, c sessyConfig) ([]sample, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.next) {
		return s.samples, s.seq, s.err
	}
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	now := time.Now()
	result, err := poll(ctx, c, s.client, now)
	s.seq++
	s.samples = result
	s.err = err
	delay := time.Duration(c.IntervalSeconds) * time.Second
	if err != nil {
		s.failures++
		n := s.failures
		if n > 6 {
			n = 6
		}
		backoff := time.Second * time.Duration(1<<n)
		if backoff > delay {
			delay = backoff
		}
		var pe *pollError
		if errors.As(err, &pe) && pe.retryAfter > delay {
			delay = pe.retryAfter
		}
	} else {
		s.failures = 0
	}
	if delay > 24*time.Hour {
		delay = 24 * time.Hour
	}
	s.next = time.Now().Add(delay)
	return s.samples, s.seq, s.err
}
func (h *handler) ListDevices(ctx context.Context, req sdk.DeviceListRequest) (sdk.DeviceListResponse, error) {
	var voucher map[string]any
	if err := json.Unmarshal([]byte(req.Voucher), &voucher); err != nil {
		return sdk.DeviceListResponse{}, errors.New("invalid access-point voucher")
	}
	c, err := parseConfig(voucher)
	if err != nil {
		return sdk.DeviceListResponse{}, err
	}
	state, err := h.stateFor(c)
	if err != nil {
		return sdk.DeviceListResponse{}, err
	}
	samples, _, err := state.samplesDue(ctx, c)
	if err != nil {
		return sdk.DeviceListResponse{}, err
	}
	var found []sdk.DiscoveredDevice
	for _, s := range samples {
		desc := "Sessy local read-only"
		if s.Err != nil {
			desc += "; mapping incomplete"
		}
		number := deviceNumber(c, s.ID)
		// Preserve the external discovery number for ThingsPanel v1.4.x,
		// which namespaces the stored platform device_number upon binding.
		found = append(found, sdk.DiscoveredDevice{DeviceName: s.Name, DeviceNumber: number, Description: desc, ProtocolConfig: marshal(map[string]any{"remote_id": s.ID, "device_number": number})})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].DeviceNumber < found[j].DeviceNumber })
	page, size := req.Page, req.PageSize
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	if found == nil {
		found = []sdk.DiscoveredDevice{}
	}
	start := len(found)
	if page-1 <= len(found)/size {
		start = (page - 1) * size
	}
	if start > len(found) {
		start = len(found)
	}
	end := start + size
	if end > len(found) {
		end = len(found)
	}
	return sdk.DeviceListResponse{Total: len(found), List: found[start:end]}, nil
}
func (h *handler) OnDeviceAdd(_ context.Context, req sdk.DeviceAddRequest) error {
	c, err := parseConfig(req.DeviceConfig)
	if err != nil {
		return err
	}
	remote := value(req.DeviceConfig, "remote_id")
	if req.DeviceID == "" || req.AccessToken == "" || remote == "" {
		return errors.New("binding requires device ID, device MQTT credential and remote ID")
	}
	if c.StaticDeviceID != "" && remote != c.StaticDeviceID {
		return errors.New("static identity mismatch")
	}
	if n := value(req.DeviceConfig, "device_number"); n != "" && n != deviceNumber(c, remote) {
		return errors.New("external discovery identity mismatch")
	}
	if strings.ContainsAny(req.DeviceID, "/# +\x00\r\n") {
		return errors.New("invalid platform device ID")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.bound[req.DeviceID]; old != nil {
		old.control.clear()
		if old.client != nil {
			old.client.Disconnect(100)
		}
	}
	h.nextGeneration++
	h.bound[req.DeviceID] = &binding{config: c, raw: clone(req.DeviceConfig), remoteID: remote, token: req.AccessToken, generation: h.nextGeneration}
	return nil
}
func (h *handler) OnConfigUpdate(ctx context.Context, req sdk.ConfigUpdateRequest) error {
	h.mu.Lock()
	b := h.bound[req.DeviceID]
	token := ""
	if b != nil {
		token = b.token
	}
	h.mu.Unlock()
	if b == nil {
		return errors.New("binding not found")
	}
	if err := h.OnDeviceAdd(ctx, sdk.DeviceAddRequest{DeviceID: req.DeviceID, DeviceConfig: req.DeviceConfig, AccessToken: token}); err != nil {
		_ = h.OnDeviceDelete(ctx, sdk.DeviceDeleteRequest{DeviceID: req.DeviceID})
		return err
	}
	return nil
}
func (h *handler) OnDeviceDelete(_ context.Context, req sdk.DeviceDeleteRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.bound[req.DeviceID]; old != nil {
		old.control.clear()
		if old.client != nil {
			old.client.Disconnect(100)
		}
	}
	delete(h.bound, req.DeviceID)
	return nil
}
func (h *handler) OnEvent(context.Context, sdk.EventNotification) error {
	select {
	case h.reconcile <- struct{}{}:
	default:
	}
	return nil
}
func (h *handler) snapshot() (map[string]map[string]any, map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := map[string]map[string]any{}
	tok := map[string]string{}
	for id, b := range h.bound {
		cfg[id] = clone(b.raw)
		tok[id] = b.token
	}
	return cfg, tok
}
func (h *handler) clearBindings() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, b := range h.bound {
		b.control.clear()
		if b.client != nil {
			b.client.Disconnect(100)
		}
		delete(h.bound, id)
	}
}

type jobBinding struct {
	id, remote string
	generation uint64
}
type pollJob struct {
	key      string
	cfg      sessyConfig
	bindings []jobBinding
}

func (h *handler) jobs() []pollJob {
	h.mu.Lock()
	defer h.mu.Unlock()
	groups := map[string]*pollJob{}
	for id, b := range h.bound {
		key := groupKey(b.config)
		if h.active[key] {
			continue
		}
		if groups[key] == nil {
			groups[key] = &pollJob{key: key, cfg: b.config}
		}
		groups[key].bindings = append(groups[key].bindings, jobBinding{id: id, remote: b.remoteID, generation: b.generation})
	}
	out := make([]pollJob, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	return out
}
func (h *handler) runTelemetry(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var workers sync.WaitGroup
	sem := make(chan struct{}, 8)
	defer func() { workers.Wait(); h.clearBindings() }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if h.info.MQTTBroker == "" && h.publishOverride == nil {
				continue
			}
			for _, j := range h.jobs() {
				select {
				case sem <- struct{}{}:
					h.mu.Lock()
					h.active[j.key] = true
					h.mu.Unlock()
					workers.Add(1)
					go func(job pollJob) {
						defer workers.Done()
						defer func() { h.mu.Lock(); delete(h.active, job.key); h.mu.Unlock(); <-sem }()
						h.runJob(ctx, job)
					}(j)
				default:
				}
			}
		}
	}
}
func (h *handler) runJob(ctx context.Context, j pollJob) {
	st, err := h.stateFor(j.cfg)
	if err != nil {
		return
	}
	samples, seq, problem := st.samplesDue(ctx, j.cfg)
	if ctx.Err() != nil || seq == 0 {
		return
	}
	byID := map[string]sample{}
	for _, s := range samples {
		byID[s.ID] = s
	}
	for _, entry := range j.bindings {
		s, found := byID[entry.remote]
		online := problem == nil && found && s.Err == nil
		var payload map[string]any
		if online {
			payload = map[string]any{}
			for k, v := range s.Values {
				payload[k] = v
			}
			payload["observed_at"] = s.Observed.UTC().Format(time.RFC3339Nano)
		}
		h.mu.Lock()
		b := h.bound[entry.id]
		if b != nil && b.generation == entry.generation && b.lastSeq != seq {
			// Mark each attempt once. On later requests the next poll retries a failed MQTT session.
			b.lastSeq = seq
			if err := h.publishLocked(entry.id, b, payload, online); err != nil {
				slog.Warn("MQTT telemetry/status publish failed")
			} else if !online {
				slog.Warn("upstream poll or mapping unavailable")
			}
		}
		h.mu.Unlock()
	}
}
func (h *handler) publishLocked(id string, b *binding, payload map[string]any, online bool) error {
	if h.publishOverride != nil {
		return h.publishOverride(id, b.token, payload, online)
	}
	if h.info.MQTTBroker == "" || b.token == "" {
		return errors.New("MQTT unavailable")
	}
	if b.client == nil || !b.client.IsConnected() {
		if b.client != nil {
			b.client.Disconnect(100)
			b.client = nil
		}
		opts := mqtt.NewClientOptions().AddBroker(h.info.MQTTBroker).SetClientID("sessy-local-" + id).SetUsername(b.token).SetConnectTimeout(5 * time.Second).SetAutoReconnect(false).SetCleanSession(true)
		c := mqtt.NewClient(opts)
		tok := c.Connect()
		if !tok.WaitTimeout(6*time.Second) || tok.Error() != nil {
			c.Disconnect(100)
			return errors.New("MQTT connect failed")
		}
		b.client = c
		b.control.subscribed = false
	}
	if err := h.ensureControlSubscriptionLocked(id, b); err != nil {
		slog.Warn("control subscription unavailable; monitoring continues")
	}
	send := func(topic string, msg []byte) error {
		t := b.client.Publish(topic, 1, false, msg)
		if !t.WaitTimeout(5*time.Second) || t.Error() != nil {
			b.client.Disconnect(100)
			b.client = nil
			return errors.New("MQTT publish failed")
		}
		return nil
	}
	status := []byte("0")
	if online {
		body, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("invalid telemetry")
		}
		if err := send("devices/telemetry", body); err != nil {
			return err
		}
		status = []byte("1")
	}
	return send("devices/status/"+id, status)
}
