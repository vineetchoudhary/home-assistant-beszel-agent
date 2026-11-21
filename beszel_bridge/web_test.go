package main

import (
	"context"
	"encoding/json"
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
		return componentDescriptionFor("containers", "containers:"+id, name, nil)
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
	if !retryPause(context.Background(), time.Hour, refresh) {
		t.Fatal("manual refresh did not wake retry")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if retryPause(ctx, time.Hour, nil) {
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
	go func() { done <- runCollector(ctx, c, t.TempDir(), h, &runtimeMonitor{}, nil) }()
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
