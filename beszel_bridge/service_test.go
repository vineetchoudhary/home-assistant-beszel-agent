package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type publication struct {
	topic, value string
	retain       bool
}
type recordingPublisher struct{ messages []publication }

func (p *recordingPublisher) publish(topic string, payload any, retain bool) error {
	if _, ok := payload.(string); !ok {
		if _, ok := payload.([]byte); !ok {
			return errors.New("publisher requires a string or byte payload")
		}
	}
	value := fmt.Sprint(payload)
	if bytes, ok := payload.([]byte); ok {
		value = string(bytes)
	}
	p.messages = append(p.messages, publication{topic, value, retain})
	return nil
}
func (p *recordingPublisher) last(topic string) string {
	for i := len(p.messages) - 1; i >= 0; i-- {
		if p.messages[i].topic == topic {
			return p.messages[i].value
		}
	}
	return ""
}

func TestPublicationFreshnessDiscoveryAndCleanup(t *testing.T) {
	system := fixture[page[System]](t, "0.20.0", "systems.json").Items[0]
	sample := fixture[page[Sample]](t, "0.20.0", "system_stats.json").Items[0]
	created, _ := sampleTime(sample.Created)
	now := created.Add(time.Second)
	inventory := []System{system}
	fail := false
	info := HubInfo{Version: "0.20.0", Key: "ssh-ed25519 stable-fixture"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(503)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			respond(w, info)
		case strings.HasSuffix(r.URL.Path, "/systems/records"):
			respond(w, page[System]{Page: 1, TotalPages: 1, TotalItems: len(inventory), Items: inventory})
		case strings.HasSuffix(r.URL.Path, "/system_stats/records"):
			if strings.Contains(r.URL.Query().Get("filter"), "type='10m'") {
				respond(w, page[Sample]{Page: 1, Items: []Sample{}})
				return
			}
			respond(w, page[Sample]{Page: 1, TotalPages: 1, TotalItems: 1, Items: []Sample{sample}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := testConfig()
	c.HubURL = server.URL
	hub, _ := newHub(c)
	hub.token = "fixture"
	state, _ := loadState(t.TempDir())
	_ = state.initialize(info, c.DiscoveryPrefix, "tcp://broker:1883")
	p := &recordingPublisher{}
	s := &service{cfg: c, dir: t.TempDir(), hub: hub, state: state, pub: p, health: &health{}, now: func() time.Time { return now }, published: map[string]string{}}
	if err := s.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	availability := state.hostRoot(system.ID) + "/cpu_usage/availability"
	if p.last(availability) != "online" {
		t.Fatal("fresh metric unavailable")
	}
	initialTopics := len(state.Topics)
	for _, message := range p.messages {
		if strings.HasSuffix(message.topic, "/cpu_usage") && message.retain {
			t.Error("live metric retained and can replay stale after restart")
		}
	}
	configTopic := state.discoveryTopic("sensor", system.ID, "cpu_usage")
	config := p.last(configTopic)
	if !strings.Contains(config, `"state_class":"measurement"`) || !strings.Contains(config, `"availability_mode":"all"`) {
		t.Error("discovery missing statistics or layered availability")
	}
	now = created.Add(181 * time.Second)
	inventory[0].Updated = now.Format(time.RFC3339)
	if err := s.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.last(availability) != "offline" {
		t.Error("repeated old sample remained available")
	}
	if p.last(state.hostRoot(system.ID)+"/connectivity/availability") != "offline" {
		t.Error("stale system still claimed connectivity")
	}
	fail = true
	s.poll(context.Background())
	if p.last(state.root()+"/hub/availability") != "offline" || len(state.Topics) != initialTopics {
		t.Error("Hub outage failed to mark unavailable or deleted entities")
	}
	fail = false
	inventory = []System{}
	if err := s.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(state.Topics) != initialTopics {
		t.Error("temporary absence immediately deleted devices")
	}
	if p.last(state.hostRoot(system.ID)+"/system_status/availability") != "offline" {
		t.Error("missing system status remained available")
	}
	now = now.Add(301 * time.Second)
	if err := s.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.last(configTopic) != "" || len(state.Topics) != 7 {
		t.Error("confirmed removal did not clean only system discovery")
	}
	if err := state.clearEntity(p, "homeassistant/sensor/unrelated/config"); err == nil {
		t.Error("cleanup accepted unrelated topics")
	}
}

type countingPublisher struct {
	recordingPublisher
	limit int
}

func (p *countingPublisher) publish(topic string, payload any, retain bool) error {
	if p.limit > 0 && len(p.messages) >= p.limit {
		return errors.New("MQTT unavailable")
	}
	return p.recordingPublisher.publish(topic, payload, retain)
}

func TestDiscoveryCleanupWritesTheManifestOnlyWhenInterrupted(t *testing.T) {
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "ssh-ed25519 stable"}, "homeassistant", "tcp://broker:1883")
	definition := entityDefinition{Name: "Reading", Domain: "sensor", Expiry: 180}
	for i := 0; i < 40; i++ {
		metric := fmt.Sprintf("memory_%02d", i)
		state.Topics[state.discoveryTopic("sensor", "sys000000000001", metric)] = ownedEntity{System: "sys000000000001", Metric: metric, Family: "memory", Definition: &definition}
	}
	if err := state.save(dir); err != nil {
		t.Fatal(err)
	}
	saved := func() int {
		t.Helper()
		persisted, err := loadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(persisted.Topics)
	}
	// Each entity clears its discovery and availability. Stop inside the eleventh.
	interrupted := &countingPublisher{limit: 21}
	if err := state.clearEntities(context.Background(), interrupted, dir); err == nil {
		t.Fatal("interrupted cleanup reported success")
	}
	if len(state.Topics) != 30 || saved() != 30 {
		t.Fatal("interrupted cleanup did not record its progress", len(state.Topics), saved())
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	retry := &countingPublisher{}
	if err := state.clearEntities(cancelled, retry, dir); err == nil || len(retry.messages) != 0 {
		t.Fatal("cancelled cleanup continued publishing")
	}
	if err := state.clearEntities(context.Background(), retry, dir); err != nil {
		t.Fatal(err)
	}
	// The caller deletes the manifest, so a completed pass leaves it untouched.
	if len(state.Topics) != 0 || len(retry.messages) != 60 || saved() != 30 {
		t.Fatal("retry did not clear only the remaining entities", len(state.Topics), len(retry.messages), saved())
	}
	for _, message := range retry.messages {
		if message.value != "" || !message.retain {
			t.Fatal("cleanup published something other than a retained removal", message)
		}
	}
}

// manifestWatcher counts how often the manifest changes between publications.
type manifestWatcher struct {
	recordingPublisher
	filename string
	last     []byte
	writes   int
}

func (w *manifestWatcher) check() {
	if data, _ := os.ReadFile(w.filename); !bytes.Equal(data, w.last) {
		w.last = data
		w.writes++
	}
}

func (w *manifestWatcher) publish(topic string, payload any, retain bool) error {
	w.check()
	return w.recordingPublisher.publish(topic, payload, retain)
}

func TestRemovingEntitiesWritesTheManifestOnce(t *testing.T) {
	now := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	system := System{ID: "sys000000000001", Name: "Server", Status: "up"}
	readings := func(components int, cfg Config) *telemetry {
		b := newTelemetry(cfg, system, now)
		b.scope("network", true)
		for i := 0; i < components; i++ {
			b.gauge("network", fmt.Sprintf("eth%d", i), "receive", fmt.Sprintf("Network eth%d receive", i), 1, true, "B/s", "data_rate", now, 180, false, map[string]any{"interface": fmt.Sprintf("eth%d", i)})
		}
		return b
	}
	for name, remove := range map[string]func(*service) error{
		"profile change": func(s *service) error {
			s.cfg.Profile = "essentials"
			return s.reconcile(map[string]bool{system.ID: true}, now, true)
		},
		"name filter": func(s *service) error {
			s.cfg.ComponentFilters = map[string]componentFilter{"network": {Exclude: []string{"eth*"}}}
			return s.publishTelemetry(system, readings(40, s.cfg))
		},
		"missing components": func(s *service) error {
			if err := s.publishTelemetry(system, readings(0, s.cfg)); err != nil {
				return err
			}
			now = now.Add(6 * time.Minute)
			return s.publishTelemetry(system, readings(0, s.cfg))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := telemetryService(t, readings(0, testConfig()))
			if err := s.publishTelemetry(system, readings(40, s.cfg)); err != nil {
				t.Fatal(err)
			}
			if len(s.state.Topics) != 80 {
				t.Fatal("fixture did not discover its entities", len(s.state.Topics))
			}
			watcher := &manifestWatcher{filename: filepath.Join(s.dir, "bridge-state.json")}
			watcher.last, _ = os.ReadFile(watcher.filename)
			s.pub = watcher
			if err := remove(s); err != nil {
				t.Fatal(err)
			}
			watcher.check()
			persisted, err := loadState(s.dir)
			if err != nil || len(s.state.Topics) != 0 || len(persisted.Topics) != 0 {
				t.Fatal("entities remain in the manifest", len(s.state.Topics), len(persisted.Topics), err)
			}
			// Missing components also record the start of their grace period.
			if watcher.writes > 2 {
				t.Fatalf("removing 80 entities rewrote the manifest %d times", watcher.writes)
			}
		})
	}
}

func TestLivenessDoesNotDependOnHubReadiness(t *testing.T) {
	h := &health{status: healthStatus{Alive: true, Error: "Hub unavailable"}}
	response := httptest.NewRecorder()
	h.serve(response, httptest.NewRequest("GET", "/health", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"alive":true`) {
		t.Error("upstream outage would restart a healthy Bridge")
	}
}
