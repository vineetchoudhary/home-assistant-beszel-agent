package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func webRequest(a *application, method, path, body, peer, csrf string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://bridge"+path, strings.NewReader(body))
	r.RemoteAddr = peer
	r.Header.Set("X-Ingress-Path", "/api/hassio_ingress/example")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestManagedSettingsImportAndPrivateStorage(t *testing.T) {
	dir := t.TempDir()
	c := testConfig()
	c.Metrics = []string{"cpu_usage", "smart"}
	c.GroupEntities = true
	c.DiskAggregateExclude = []diskExclusion{{"sys000000000001", "root"}}
	data, _ := json.Marshal(c)
	legacy := filepath.Join(dir, "options.json")
	if err := os.WriteFile(legacy, data, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings(dir, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !s.LegacyImported || s.Config.Profile != "custom" || !s.Config.GroupEntities || len(s.Config.Metrics) != 2 || s.Config.HubPassword != c.HubPassword || len(s.Config.DiskAggregateExclude) != 1 {
		t.Fatalf("legacy settings changed: %+v", s.Config)
	}
	info, _ := os.Stat(filepath.Join(dir, "bridge-settings.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("settings must be private")
	}
	// Supervisor rewrites options at each start. They must never replace UI edits.
	s.Config.PollInterval = 45
	s.Revision++
	if err := s.save(dir); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(legacy, []byte(`{}`), 0600)
	again, err := loadSettings(dir, legacy)
	if err != nil || again.Config.PollInterval != 45 || again.Config.HubPassword != c.HubPassword {
		t.Fatal("managed settings were overwritten by Supervisor options")
	}
	for _, corrupt := range []string{`{"version":999}`, `{}`, `null`, `{"version":1,"revision":1}`, `{"version":1,"revision":1,"config":null}`} {
		_ = os.WriteFile(filepath.Join(dir, "bridge-settings.json"), []byte(corrupt), 0600)
		if _, err := loadSettings(dir, legacy); err == nil {
			t.Fatal("invalid settings silently replaced by defaults", corrupt)
		}
	}
}

func TestUpgradeImportsOptionsThatSupervisorNoLongerWrites(t *testing.T) {
	delay := supervisorRetryDelay
	supervisorRetryDelay = time.Millisecond
	t.Cleanup(func() { supervisorRetryDelay = delay })
	previous := testConfig()
	previous.Metrics = []string{"cpu_usage", "smart"}
	var stored any = previous
	failing, requests := false, 0
	supervisor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/addons/self/info" || r.Header.Get("Authorization") != "Bearer private-supervisor-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if failing {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok", "data": map[string]any{"options": stored, "watchdog": true}})
	}))
	defer supervisor.Close()
	t.Setenv("SUPERVISOR_TOKEN", "private-supervisor-token")
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", supervisor.URL)
	// With its schema disabled, Supervisor filters every stored option out of
	// the file it writes at each start.
	start := func() (string, managedSettings, error) {
		dir := t.TempDir()
		legacy := filepath.Join(dir, "options.json")
		if err := os.WriteFile(legacy, []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
		s, err := loadSettings(dir, legacy)
		return dir, s, err
	}
	dir, s, err := start()
	if err != nil || !s.LegacyImported || s.Config.HubURL != previous.HubURL || s.Config.HubPassword != previous.HubPassword || s.Config.Profile != "custom" || len(s.Config.Metrics) != 2 || !strings.Contains(s.Notice, "imported") {
		t.Fatalf("previous options were not imported from Supervisor: %v %+v", err, s)
	}
	requests = 0
	if again, err := loadSettings(dir, filepath.Join(dir, "options.json")); err != nil || again.Config.HubURL != previous.HubURL || requests != 0 {
		t.Fatal("managed settings asked Supervisor for options again", err, requests)
	}
	// A failed read must not save defaults, which would use up the only import.
	failing = true
	dir, _, err = start()
	if _, statErr := os.Stat(filepath.Join(dir, "bridge-settings.json")); err == nil || !os.IsNotExist(statErr) || requests != 5 {
		t.Fatal("unreadable Supervisor options were treated as a new installation", err, statErr, requests)
	}
	failing = false
	if s, err = loadSettings(dir, filepath.Join(dir, "options.json")); err != nil || !s.LegacyImported || s.Config.HubEmail != previous.HubEmail {
		t.Fatal("import did not recover on the next start", err)
	}
	for _, empty := range []any{map[string]any{}, nil} {
		stored = empty
		if _, s, err = start(); err != nil || s.LegacyImported || s.Config.HubURL != "" || s.Config.Profile != "essentials" || s.Notice != "" {
			t.Fatalf("new installation did not start with Essentials: %v %+v", err, s)
		}
	}
	stored = []string{"unexpected"}
	if _, _, err = start(); err == nil {
		t.Fatal("malformed Supervisor options were treated as a new installation")
	}
	// Docker has no Supervisor to ask.
	t.Setenv("SUPERVISOR_TOKEN", "")
	requests = 0
	if _, s, err = start(); err != nil || s.LegacyImported || requests != 0 {
		t.Fatal("standalone start contacted Supervisor", err, requests)
	}
}

func TestCollectorKeepsRetryingAfterAStartupError(t *testing.T) {
	hub := httptest.NewTLSServer(http.NotFoundHandler())
	defer hub.Close()
	c := testConfig()
	c.HubURL = hub.URL
	c.HubCAFile = filepath.Join(t.TempDir(), "hub-ca.pem")
	h := &health{status: healthStatus{Alive: true}}
	ctx, cancel := context.WithCancel(context.Background())
	refresh, done := make(chan struct{}, 1), make(chan error, 1)
	go func() { done <- runCollector(ctx, c, t.TempDir(), h, &runtimeMonitor{}, refresh, nil) }()
	reported := func(want func(string) bool) bool {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			h.mu.Lock()
			message := h.status.Error
			h.mu.Unlock()
			if want(message) {
				return true
			}
		}
		return false
	}
	if !reported(func(message string) bool { return message == "cannot read configured CA file" }) {
		t.Fatal("missing CA file was not reported")
	}
	select {
	case err := <-done:
		t.Fatal("collector stopped for good while the app stayed alive", err)
	case <-time.After(50 * time.Millisecond):
	}
	// Mounting the certificate and refreshing reaches the Hub without a restart.
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: hub.Certificate().Raw})
	if err := os.WriteFile(c.HubCAFile, certificate, 0600); err != nil {
		t.Fatal(err)
	}
	refresh <- struct{}{}
	if !reported(func(message string) bool { return strings.Contains(message, "HTTP 404") }) {
		t.Fatal("collector did not retry with the corrected CA file")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("collector ignored cancellation while waiting to retry")
	}
}

func TestStatusNeedsAuthorizationWhenProxiedFromLoopback(t *testing.T) {
	a := newApplication(context.Background(), t.TempDir(), managedSettings{Version: 1, Revision: 1, Config: testConfig()})
	status := func(peer, header string) int {
		r := httptest.NewRequest("GET", "http://bridge/status", nil)
		r.RemoteAddr = peer
		if header != "" {
			r.Header.Set(header, "203.0.113.7")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w.Code
	}
	// The status command inside the container connects directly.
	for _, peer := range []string{"127.0.0.1:5555", "[::1]:5555"} {
		if status(peer, "") != 200 {
			t.Fatal("local status command was rejected", peer)
		}
		for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
			if status(peer, header) != 403 {
				t.Fatal("proxied request used the local status exemption", peer, header)
			}
		}
	}
	if status("192.0.2.1:5555", "") != 403 || status("172.30.32.2:5555", "X-Forwarded-For") != 200 {
		t.Fatal("status authorization changed for direct or Ingress requests")
	}
}

func TestUnencodableHubTimestampsCannotBlankTheInterface(t *testing.T) {
	record := rawObject{"far": json.RawMessage(`999999999999999999`), "now": json.RawMessage(`1794787200000`)}
	if !recordTime(record, "far").IsZero() || recordTime(record, "now").Year() != 2026 {
		t.Fatal("record time accepted an unencodable instant or rejected a valid one")
	}
	_, b, _ := expandedFixture(t)
	b.packageMetrics(collectionResult{Complete: true, Rows: []rawObject{{"checkedAt": json.RawMessage(`999999999999999`), "packages": json.RawMessage(`[]`)}}})
	b.monitorMetrics(collectionResult{Complete: true, Rows: []rawObject{{"id": json.RawMessage(`"net000000000009"`), "system": json.RawMessage(`"` + b.system.ID + `"`), "updated": json.RawMessage(`999999999999999999`), "certInfo": json.RawMessage(`{"expires":999999999999999999}`)}}}, nil, "")
	a := newApplication(context.Background(), t.TempDir(), managedSettings{Version: 1, Revision: 1, Config: testConfig()})
	a.monitor.record(b.system, map[string]string{}, b.now, nil, b, &State{Topics: map[string]ownedEntity{}}, nil)
	response := webRequest(a, "GET", "/api/state", "", "172.30.32.2:1234", "")
	var state struct {
		Systems []systemView `json:"systems"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &state) != nil || len(state.Systems) != 1 {
		t.Fatal("reading status was not returned", response.Code, response.Body.Len())
	}
	for key, r := range b.readings {
		if _, err := json.Marshal(r.Source); err != nil || strings.Contains(r.Value, "+") {
			t.Fatal("unencodable instant reached a reading", key, r.Value)
		}
	}
	// A response that still cannot be encoded is an error, not an empty success.
	w := httptest.NewRecorder()
	writeJSON(w, map[string]any{"at": time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})
	if w.Code != 500 || !strings.Contains(w.Body.String(), `"operation_failed"`) {
		t.Fatal("unencodable response was sent as a success", w.Code, w.Body.String())
	}
}

func TestHomeAssistantURLSchemeIsNormalizedForItsWebSocket(t *testing.T) {
	for address, want := range map[string]string{"HTTP://ha.example:8123/": "ws://ha.example:8123/api/websocket", "Https://ha.example/base": "wss://ha.example/base/api/websocket", "http://ha.example:8123": "ws://ha.example:8123/api/websocket"} {
		c := testConfig()
		c.HomeAssistantURL, c.HomeAssistantToken = address, "private-token"
		if err := c.validate(); err != nil {
			t.Fatal(address, err)
		}
		if got, token := homeAssistantAPI(c); got != want || token != "private-token" {
			t.Fatalf("%s: got %q, want %q", address, got, want)
		}
	}
}

func TestWebSetupAccessAndSecretRedaction(t *testing.T) {
	dir := t.TempDir()
	s, err := loadSettings(dir, filepath.Join(dir, "options.json"))
	if err != nil || s.Config.Profile != "essentials" {
		t.Fatal("new install lacks Essentials defaults", err)
	}
	a := newApplication(context.Background(), dir, s)
	for _, path := range []string{"/", "/app.js", "/api/session", "/api/settings"} {
		if response := webRequest(a, "GET", path, "", "192.0.2.1:1234", ""); response.Code != 403 {
			t.Fatal("untrusted peer reached", path)
		}
	}
	// Forwarded headers cannot impersonate the actual ingress peer.
	r := httptest.NewRequest("GET", "http://bridge/api/settings", nil)
	r.RemoteAddr = "192.0.2.1:1234"
	r.Header.Set("X-Forwarded-For", "172.30.32.2")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("trusted forwarded address")
	}
	for _, path := range []string{"/", "/app.js", "/app.css", "/InterVariable.woff2", "/favicon.svg", "/api/session", "/api/state"} {
		response := webRequest(a, "GET", path, "", "172.30.32.2:1234", "")
		if response.Code != 200 {
			t.Fatalf("setup interface unavailable %s: %d", path, response.Code)
		}
		if response.Header().Get("Content-Security-Policy") == "" || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("response lacks web protection")
		}
	}
	a.settings.Config.HubPassword = "hub-private-secret"
	a.settings.Config.MQTTPassword = "mqtt-private-secret"
	response := webRequest(a, "GET", "/api/settings", "", "172.30.32.2:1234", "")
	if strings.Contains(response.Body.String(), "private-secret") || !strings.Contains(response.Body.String(), `"hub_password_set":true`) {
		t.Fatal("secret returned through settings API")
	}
	for _, token := range []string{"", "wrong"} {
		if w := webRequest(a, "PUT", "/api/settings", `{}`, "172.30.32.2:1234", token); w.Code != 403 {
			t.Fatal("mutation accepted without CSRF token")
		}
	}
	if w := webRequest(a, "PUT", "/api/settings", `{"unknown":true}`, "172.30.32.2:1234", a.csrf); w.Code != 400 {
		t.Fatal("unknown settings accepted")
	}
	// Resuming before setup explains the missing setting instead of a server error.
	if w := webRequest(a, "POST", "/api/maintenance", `{"revision":1,"action":"resume"}`, "172.30.32.2:1234", a.csrf); w.Code != 400 || !strings.Contains(w.Body.String(), `"invalid_settings"`) || !strings.Contains(w.Body.String(), `"hub_url"`) {
		t.Fatal("incomplete setup was not reported as a settings problem", w.Code, w.Body.String())
	}
	if w := webRequest(a, "GET", "/health", "", "127.0.0.1:1234", ""); w.Code != 200 {
		t.Fatal("setup liveness unavailable")
	}
}

func TestApplySettingsPreservesSecretsAndRejectsStaleWrites(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := managedSettings{Version: 1, Revision: 3, Config: testConfig()}
	s.Config.MQTTPassword = "broker-secret"
	a := newApplication(ctx, t.TempDir(), s)
	c := cloneConfig(s.Config)
	c.HubPassword = ""
	c.MQTTPassword = ""
	c.PollInterval = 45
	c.Profile = "network"
	if err := a.apply(ctx, settingsRequest{Revision: 2, Config: c}); err == nil {
		t.Fatal("stale revision accepted")
	}
	if err := a.apply(ctx, settingsRequest{Revision: 3, Config: c}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.stopLocked()
	a.mu.Unlock()
	if a.settings.Config.HubPassword != s.Config.HubPassword || a.settings.Config.MQTTPassword != "broker-secret" || a.settings.Config.PollInterval != 45 || a.settings.Revision != 4 {
		t.Fatal("apply lost secrets or settings")
	}
	c.PollInterval = 1
	if err := a.apply(ctx, settingsRequest{Revision: 4, Config: c}); err == nil || a.settings.Revision != 4 {
		t.Fatal("invalid settings persisted")
	}
	c.PollInterval = 45
	if err := a.apply(ctx, settingsRequest{Revision: 4, Config: c, ClearMQTTPassword: true}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.stopLocked()
	a.mu.Unlock()
	if a.settings.Config.MQTTPassword != "" {
		t.Fatal("explicit password clear ignored")
	}
	loaded, err := loadSettings(a.dir, "unused")
	if err != nil || loaded.Config.Profile != "network" {
		t.Fatal("applied settings not durable")
	}
	if err := a.maintenance(ctx, a.settings.Revision, "pause"); err != nil {
		t.Fatal(err)
	}
	c.PollInterval = 60
	if err := a.apply(ctx, settingsRequest{Revision: a.settings.Revision, Config: c}); err != nil {
		t.Fatal(err)
	}
	if !a.settings.Paused || a.cancel != nil {
		t.Fatal("saving settings resumed an intentional pause")
	}
}

func TestProfilesAndSystemOverrides(t *testing.T) {
	c := testConfig()
	c.Profile = "essentials"
	if !c.enabled("memory") || !c.enabled("cpu_usage") || c.enabled("smart") || c.enabled("cpu") {
		t.Fatal("Essentials selected unexpected metrics")
	}
	c.Profile = "custom"
	c.Metrics = nil
	if c.enabled("cpu_usage") || c.enabled("memory") {
		t.Fatal("empty custom profile should select no metrics")
	}
	c.Profile = "full"
	c.GroupEntities = true
	no := false
	c.SystemRules = map[string]systemRule{"sys000000000001": {Enabled: &no, Profile: "storage", Grouping: map[string]bool{"smart": false}, ComponentFilters: map[string]componentFilter{"network": {Exclude: []string{"veth*"}}}}}
	scoped := c.forSystem("sys000000000001")
	if c.selected("sys000000000001") || !scoped.enabled("smart") || scoped.enabled("services") || scoped.grouped("smart") || !scoped.grouped("containers") {
		t.Fatal("system overrides did not take priority")
	}
	if !c.enabled("services") || !c.grouped("smart") {
		t.Fatal("system override mutated global settings")
	}
	c.SystemRules["bad"] = systemRule{}
	if c.validate() == nil {
		t.Fatal("invalid system rule accepted")
	}
}

func TestComponentFilterPublicationAndAvailabilityReasons(t *testing.T) {
	_, b, sample := expandedFixture(t)
	b.cfg.ComponentFilters = map[string]componentFilter{"filesystems": {Exclude: []string{"data"}}, "network": {Include: []string{"eth*"}, Exclude: []string{"veth*"}}}
	b.system.Status = "up"
	b.systemMetrics(sample)
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "stable"}, "homeassistant", "tcp://broker:1883")
	p := &recordingPublisher{}
	s := service{cfg: b.cfg, dir: dir, state: state, pub: p, published: map[string]string{}}
	if err := s.publishTelemetry(b.system, b); err != nil {
		t.Fatal(err)
	}
	key := metricKey("filesystems", "data", "usage")
	if _, ok := b.readings[key]; ok {
		t.Fatal("excluded filesystem was published")
	}
	if _, ok := b.excludedReadings[key]; !ok {
		t.Fatal("excluded reading lost explanation")
	}
	if b.readings["filesystems_combined_usage"].Value != "14" {
		t.Fatal("display filter changed combined totals")
	}
	m := &runtimeMonitor{}
	values, created, _ := metricValues(b.system, sample)
	m.record(b.system, values, created, sample, b, state, nil)
	views := m.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)
	found := false
	for _, e := range views[0].Entities {
		if e.Key == key {
			found = e.Code == "component_filtered" && !e.Available
		}
	}
	if !found {
		t.Fatal("filter reason not visible")
	}
	// Wildcards work across slash-separated source device names.
	c := testConfig()
	c.ComponentFilters = map[string]componentFilter{"smart": {Include: []string{"/dev/disk*"}}}
	if !c.componentSelected(componentDescriptionFor("smart", "smart:id", "", map[string]any{"device": "/dev/disk/by-id/example"})) {
		t.Fatal("device glob did not span slash")
	}
	m.inventory(nil, b.cfg, false)
	if m.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)[0].Status == "missing" {
		t.Fatal("incomplete inventory marked a system missing")
	}
	m.inventory(nil, b.cfg, true)
	if m.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)[0].Status != "missing" {
		t.Fatal("complete missing inventory lacks explanation")
	}
	m.pruneMissing(map[string]bool{b.system.ID: true})
	if len(m.snapshot(healthStatus{}, true, false)) != 1 {
		t.Fatal("missing system disappeared before its discovery was removed")
	}
	m.pruneMissing(nil)
	if len(m.snapshot(healthStatus{}, true, false)) != 0 {
		t.Fatal("removed system remained in the overview")
	}
}

func TestExactComponentExclusionPreservesInheritedFilters(t *testing.T) {
	c := testConfig()
	id := "sys000000000001"
	c.ComponentFilters = map[string]componentFilter{"containers": {Exclude: []string{"backup-*"}}}
	c.SystemRules = map[string]systemRule{id: {ExcludedComponents: []string{"containers:app[1]"}}}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	component := func(id, name string) componentDescription {
		return componentDescriptionFor("containers", "containers:"+id, "Container "+name+" CPU", map[string]any{"name": name})
	}
	selected := c.forSystem(id)
	if selected.componentSelected(component("app[1]", "App")) || selected.componentSelected(component("other", "backup-weekly")) {
		t.Fatal("the exact ID and inherited filter should both apply")
	}
	if !selected.componentSelected(component("app1", "app[1]")) || !c.componentSelected(component("app[1]", "App")) {
		t.Fatal("exact exclusion affected a matching name, glob or another system")
	}
	c.ComponentFilters["containers"] = componentFilter{Exclude: []string{"nightly-*"}}
	if !c.forSystem(id).componentSelected(component("other", "backup-weekly")) || c.forSystem(id).componentSelected(component("other", "nightly-run")) {
		t.Fatal("component selection stopped inheriting changes to name filters")
	}
}

func TestNameFiltersMatchSourceNamesNotEntityLabels(t *testing.T) {
	selected := func(family string, exclude ...string) map[string]bool {
		t.Helper()
		data, b, sample := expandedFixture(t)
		b.cfg.ComponentFilters = map[string]componentFilter{family: {Exclude: exclude}}
		b.systemMetrics(sample)
		b.smartMetrics(expandedRecords(data, "smart_devices"))
		b.containerMetrics(expandedRecords(data, "containers"), expandedRecords(data, "container_stats"))
		s, _ := telemetryService(t, b)
		if err := s.publishTelemetry(b.system, b); err != nil {
			t.Fatal(err)
		}
		result := map[string]bool{}
		for _, description := range b.descriptions {
			if description.Family == family && description.Identity != "" {
				result[description.Name] = b.cfg.componentSelected(description)
			}
		}
		return result
	}
	// Labels such as "Temperature ambient temperature" or "Container web CPU"
	// contain these words. The source names and identities do not.
	for family, pattern := range map[string]string{"network": "N*", "temperatures": "*temp*", "containers": "C*", "smart": "S*"} {
		components := selected(family, pattern)
		if len(components) == 0 {
			t.Fatal("fixture has no components for", family)
		}
		for name, kept := range components {
			if !kept {
				t.Fatalf("%s pattern %q matched the entity label of %q", family, pattern, name)
			}
		}
	}
	for family, test := range map[string]struct{ pattern, dropped, kept string }{
		"temperatures": {"cpu_*", "cpu_package", "ambient"},
		"smart":        {"/dev/sd*", "/dev/sda", "/dev/nvme0"},
		"containers":   {"w?b", "web", ""},
		"network":      {"eth*", "eth0", ""},
	} {
		components := selected(family, test.pattern)
		if components[test.dropped] || (test.kept != "" && !components[test.kept]) {
			t.Fatalf("%s pattern %q no longer matches source names: %v", family, test.pattern, components)
		}
	}
}

func TestNameFilterKeepsDiscoveryWhileSourceNamesAreUnavailable(t *testing.T) {
	data, b, _ := expandedFixture(t)
	records := expandedRecords(data, "network_monitors")
	probes := map[string]collectionResult{"probe:net000000000001": expandedRecords(data, "network_monitor_stats")}
	b.cfg.ComponentFilters = map[string]componentFilter{"network_monitors": {Include: []string{"https://example.test"}}}
	b.monitorMetrics(records, probes, "")
	s, p := telemetryService(t, b)
	publish := func(next *telemetry) (owned []ownedEntity) {
		t.Helper()
		s.cfg = next.cfg
		p.messages = nil
		if err := s.publishTelemetry(next.system, next); err != nil {
			t.Fatal(err)
		}
		for _, entity := range s.state.Topics {
			if entity.Family == "network_monitors" {
				owned = append(owned, entity)
			}
		}
		return owned
	}
	discovered := publish(b)
	if len(discovered) == 0 {
		t.Fatal("fixture did not publish the included monitor")
	}
	// The pattern matches the monitor's target, which a failed request cannot supply.
	failed := newTelemetry(b.cfg, b.system, b.now.Add(30*time.Second))
	failed.monitorMetrics(collectionResult{Err: &apiError{Status: 503, Operation: "/api/collections/network_monitors/records"}}, nil, "")
	if remaining := publish(failed); len(remaining) != len(discovered) {
		t.Fatalf("one failed request removed %d of %d included entities", len(discovered)-len(remaining), len(discovered))
	}
	for _, entity := range discovered {
		root := s.state.hostRoot(b.system.ID) + "/" + entity.Metric
		if p.last(s.state.discoveryTopic(entity.Definition.Domain, b.system.ID, entity.Metric)) != "" || p.last(root+"/availability") != "offline" {
			t.Fatal("unavailable source was not kept discovered and offline", entity.Metric)
		}
	}
	recovered := newTelemetry(b.cfg, b.system, b.now.Add(60*time.Second))
	recovered.monitorMetrics(records, probes, "")
	if remaining := publish(recovered); len(remaining) != len(discovered) || p.last(s.state.hostRoot(b.system.ID)+"/"+discovered[0].Metric+"/availability") != "online" {
		t.Fatal("included monitor did not recover")
	}
	// An exact exclusion needs no source names, so it applies during the outage too.
	excluded := b.cfg
	excluded.SystemRules = map[string]systemRule{b.system.ID: {ExcludedComponents: []string{discovered[0].Component}}}
	outage := newTelemetry(excluded.forSystem(b.system.ID), b.system, b.now.Add(90*time.Second))
	outage.monitorMetrics(collectionResult{Err: &apiError{Status: 503, Operation: "/api/collections/network_monitors/records"}}, nil, "")
	if remaining := publish(outage); len(remaining) != 0 {
		t.Fatal("exact exclusion waited for source names", len(remaining))
	}
	// With its names present, a monitor that no longer matches is removed at once.
	if len(publish(recovered)) != len(discovered) {
		t.Fatal("included monitor was not rediscovered")
	}
	narrowed := b.cfg
	narrowed.ComponentFilters = map[string]componentFilter{"network_monitors": {Include: []string{"https://other.test"}}}
	observed := newTelemetry(narrowed, b.system, b.now.Add(120*time.Second))
	observed.monitorMetrics(records, probes, "")
	if remaining := publish(observed); len(remaining) != 0 {
		t.Fatal("observed monitor outside the include filter kept its discovery", len(remaining))
	}
}

func TestComponentSourceNameWinsOverDerivedPropertyLabels(t *testing.T) {
	data, b, sample := expandedFixture(t)
	b.systemMetrics(sample)
	b.poolMetrics(expandedRecords(data, "zfs_pools"), sample)
	state, _ := loadState(t.TempDir())
	for i := 0; i < 5; i++ {
		descriptions := b.describeComponents(state)
		pool := descriptions["storage_pools:zfs000000000001"]
		if pool.Name != "Storage" {
			t.Fatal("property label replaced the pool's source display name", pool.Name)
		}
	}
}

func TestReadingStatusForgetsComponentsAfterTheirDiscoveryIsRemoved(t *testing.T) {
	now := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	system := System{ID: "sys000000000001", Name: "Server", Status: "up"}
	inventory := func(complete bool, ids ...string) *telemetry {
		b := newTelemetry(testConfig(), system, now)
		b.scope("containers", complete)
		for _, id := range ids {
			b.text("containers", id, "status", "Container "+id+" status", "running", now, 180, false, false, nil)
		}
		return b
	}
	s, _ := telemetryService(t, inventory(true))
	m := &runtimeMonitor{}
	shown := func(b *telemetry) map[string]string {
		t.Helper()
		if err := s.publishTelemetry(system, b); err != nil {
			t.Fatal(err)
		}
		m.record(system, map[string]string{}, now, nil, b, s.state, nil)
		codes := map[string]string{}
		for _, entity := range m.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)[0].Entities {
			if entity.Family == "containers" {
				codes[entity.Key] = entity.Code
			}
		}
		return codes
	}
	old, replacement := metricKey("containers", "old000000001", "status"), metricKey("containers", "new000000001", "status")
	if codes := shown(inventory(true, "old000000001")); codes[old] != "available" {
		t.Fatal("container reading missing", codes)
	}
	// The grace period keeps its discovery, so the explanation stays visible.
	if codes := shown(inventory(true, "new000000001")); codes[old] != "not_reported" || codes[replacement] != "available" {
		t.Fatal("recreated container lost its explanation during the removal grace", codes)
	}
	now = now.Add(6 * time.Minute)
	if codes := shown(inventory(false, "new000000001")); codes[old] != "not_reported" {
		t.Fatal("an incomplete inventory forgot a component", codes)
	}
	// An incomplete inventory restarts the grace period.
	if codes := shown(inventory(true, "new000000001")); codes[old] != "not_reported" {
		t.Fatal("component forgotten before its discovery was removed", codes)
	}
	now = now.Add(6 * time.Minute)
	// This complete poll removes the discovery. The view follows it.
	if codes := shown(inventory(true, "new000000001")); len(codes) != 1 || codes[replacement] != "available" {
		t.Fatal("removed container remained in reading status", codes)
	}
	// A family that is no longer selected keeps explaining its last readings.
	s.cfg.Profile, s.cfg.Metrics = "custom", []string{"cpu_usage"}
	b := newTelemetry(s.cfg, system, now)
	if codes := shown(b); codes[replacement] != "profile_filtered" {
		t.Fatal("profile-filtered reading lost its explanation", codes)
	}
}

func TestDiagnosticsOmitPrivateSourceData(t *testing.T) {
	s := managedSettings{Version: 1, Revision: 1, Config: testConfig()}
	a := newApplication(context.Background(), t.TempDir(), s)
	a.monitor.systems = map[string]systemView{"private-id": {ID: "private-id", Name: "private-name", Entities: []entityView{{Key: "serial-number", Value: "private-value", Code: "stale", Source: time.Now()}}}}
	w := webRequest(a, "GET", "/api/diagnostics", "", "172.30.32.2:1234", "")
	for _, secret := range []string{s.Config.HubPassword, s.Config.HubURL, s.Config.HubEmail, "private-", "serial-number"} {
		if secret != "" && strings.Contains(w.Body.String(), secret) {
			t.Fatal("diagnostics contain private data")
		}
	}
	if !strings.Contains(w.Body.String(), `"stale":1`) {
		t.Fatal("diagnostic reason counts missing")
	}
}

func TestIdentityChangesRequirePreviousDiscoveryCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := testConfig()
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "previous-Hub-key"}, c.DiscoveryPrefix, brokerAddress(c))
	state.Topics[state.discoveryTopic("sensor", "bridge", "hub_version")] = ownedEntity{Metric: "hub_version"}
	_ = state.save(dir)
	a := newApplication(ctx, dir, managedSettings{Version: 1, Revision: 1, Config: c})
	next := cloneConfig(c)
	next.DiscoveryPrefix = "another-prefix"
	err := a.apply(ctx, settingsRequest{Revision: 1, Config: next})
	a.mu.Lock()
	a.stopLocked()
	a.mu.Unlock()
	action, ok := err.(*actionError)
	if !ok || action.Code != "cleanup_required" || a.settings.Config.DiscoveryPrefix != c.DiscoveryPrefix || a.settings.Revision != 1 {
		t.Fatal("identity switch escaped cleanup gate", err)
	}
	still, _ := loadState(dir)
	if still.Namespace != state.Namespace || still.DiscoveryPrefix != c.DiscoveryPrefix {
		t.Fatal("rejected switch changed ownership")
	}
}

func TestBrokerCorrectionWithoutDiscovery(t *testing.T) {
	ctx := context.Background()
	c := testConfig()
	dir := t.TempDir()
	state, err := loadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.initialize(HubInfo{Key: "previous-Hub-key"}, c.DiscoveryPrefix, brokerAddress(c)); err != nil {
		t.Fatal(err)
	}
	if err := state.save(dir); err != nil {
		t.Fatal(err)
	}
	a := newApplication(ctx, dir, managedSettings{Version: 1, Revision: 1, Config: c, Paused: true})
	next := c
	next.MQTTHost = "working-broker"
	if err := a.apply(ctx, settingsRequest{Revision: 1, Config: next}); err != nil {
		t.Fatal("failed first-time connection prevented broker correction", err)
	}
	settings, err := loadSettings(dir, "")
	if err != nil || settings.Config.MQTTHost != next.MQTTHost || settings.Revision != 2 {
		t.Fatal("corrected broker settings were not saved", err)
	}
	state, err = loadState(dir)
	if err != nil || state.Namespace != "" {
		t.Fatal("empty manifest still blocks the new broker", err)
	}
}

func TestConnectionTestRequiresCurrentSettingsRevision(t *testing.T) {
	a := newApplication(context.Background(), t.TempDir(), managedSettings{Revision: 2, Config: testConfig()})
	body, err := json.Marshal(settingsRequest{Revision: 1, Config: testConfig()})
	if err != nil {
		t.Fatal(err)
	}
	w := webRequest(a, "POST", "/api/test", string(body), "172.30.32.2:1234", a.csrf)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"revision_conflict"`) {
		t.Fatal("stale form could test the current saved credentials", w.Code, w.Body.String())
	}
}

func TestConcurrentSettingsWritesUseOneRevision(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := testConfig()
	a := newApplication(ctx, t.TempDir(), managedSettings{Version: 1, Revision: 1, Config: c})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, interval := range []int{45, 60} {
		next := cloneConfig(c)
		next.PollInterval = interval
		workers.Add(1)
		go func() { defer workers.Done(); results <- a.apply(ctx, settingsRequest{Revision: 1, Config: next}) }()
	}
	workers.Wait()
	close(results)
	a.mu.Lock()
	a.stopLocked()
	a.mu.Unlock()
	successes, conflicts := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if action, ok := err.(*actionError); ok && action.Code == "revision_conflict" {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 || a.settings.Revision != 2 {
		t.Fatal("concurrent write lost revision protection")
	}
}

func TestColdStartGroupedAndMissingReadingsHaveExplanations(t *testing.T) {
	data, b, sample := expandedFixture(t)
	b.cfg.Grouping = map[string]bool{"containers": true, "smart": true}
	b.system.Status = "up"
	b.systemMetrics(sample)
	stats := expandedRecords(data, "container_stats")
	staleTime, _ := json.Marshal(b.now.Add(-181 * time.Second).Format(time.RFC3339))
	stats.Rows[0]["created"] = staleTime
	b.containerMetrics(expandedRecords(data, "containers"), stats)
	b.smartMetrics(expandedRecords(data, "smart_devices"))
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "stable"}, "homeassistant", "tcp://broker:1883")
	s := service{cfg: b.cfg, dir: dir, state: state, pub: &recordingPublisher{}, published: map[string]string{}}
	if err := s.publishTelemetry(b.system, b); err != nil {
		t.Fatal(err)
	}
	m := &runtimeMonitor{}
	_, created, _ := metricValues(b.system, sample)
	m.record(b.system, map[string]string{}, created, sample, b, state, nil)
	view := m.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)[0]
	grouped, missing, omittedAge, staleProperty := false, false, false, false
	for _, entity := range view.Entities {
		if entity.Family == "containers" && entity.Code == "grouped" && entity.Related != "" && !entity.Source.IsZero() {
			grouped = true
		}
		if entity.Key == "cpu_usage" && entity.Code == "not_reported" {
			missing = true
		}
		if entity.Family == "smart" && strings.HasSuffix(entity.Key, "_update_age") && strings.Contains(entity.Reason, "last_updated") {
			omittedAge = true
		}
		if entity.Family == "containers" && strings.HasSuffix(entity.Key, "_receive") && entity.Code == "stale" {
			staleProperty = true
		}
	}
	if !grouped || !missing || !omittedAge || !staleProperty {
		t.Fatal("cold-start explanations missing", grouped, missing, omittedAge, staleProperty)
	}
}

func TestRefreshWakesRetryAndRespectsPause(t *testing.T) {
	refresh := make(chan struct{}, 1)
	refresh <- struct{}{}
	if !retryPause(context.Background(), time.Hour, refresh, nil, nil) {
		t.Fatal("manual refresh did not wake retry")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if retryPause(ctx, time.Hour, nil, nil, nil) {
		t.Fatal("retry ignored cancellation")
	}
	a := newApplication(ctx, t.TempDir(), managedSettings{Version: 1, Revision: 1, Config: testConfig(), Paused: true})
	if err := a.maintenance(ctx, 1, "refresh"); err == nil {
		t.Fatal("refresh should explain that monitoring is paused")
	}
	a.settings.Paused = false
	a.done = make(chan struct{})
	close(a.done)
	a.cancel = func() {}
	a.health.status.Error = "previous collector failure"
	if err := a.maintenance(ctx, 1, "refresh"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.stopLocked()
	a.mu.Unlock()
	if a.health.status.Error != "" {
		t.Fatal("refresh did not restart a stopped collector")
	}
}

func TestFailedLegacyCleanupLeavesWebSettingsRecoverable(t *testing.T) {
	dir := t.TempDir()
	c := testConfig()
	c.Cleanup = true
	data, _ := json.Marshal(c)
	legacy := filepath.Join(dir, "options.json")
	_ = os.WriteFile(legacy, data, 0600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runApplication(ctx, legacy, dir, "127.0.0.1:0"); err != nil {
		t.Fatal("failed cleanup stopped the replacement interface", err)
	}
	settings, err := loadSettings(dir, legacy)
	if err != nil || settings.Config.Cleanup || !settings.Paused || settings.Notice == "" {
		t.Fatal("legacy cleanup failure is not recoverable through the UI")
	}
}

func TestStoppingCollectorClosesItsHubConnections(t *testing.T) {
	// Live settings create a replacement collector. The previous collector
	// must release its pooled Hub connections instead of accumulating them.
	t.Setenv("SUPERVISOR_TOKEN", "")
	closed := make(chan struct{}, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/auth-with-password") {
			respond(w, map[string]string{"token": "test-session"})
			return
		}
		respond(w, HubInfo{Key: "ssh-ed25519 stable-test-key", Version: "0.21.2"})
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	server.Start()
	defer server.Close()
	c := testConfig()
	c.HubURL, c.MQTTSource = server.URL, "supervisor"
	h := &health{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runCollector(ctx, c, t.TempDir(), h, &runtimeMonitor{}, nil, nil) }()
	deadline := time.After(3 * time.Second)
	for {
		h.mu.Lock()
		waiting := strings.Contains(h.status.Error, "Supervisor MQTT service is unavailable")
		h.mu.Unlock()
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatal("collector stopped before reaching its retry state", err)
		case <-deadline:
			t.Fatal("collector never completed its Hub request")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("collector did not stop")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stopped collector retained its Hub connection")
	}
}
