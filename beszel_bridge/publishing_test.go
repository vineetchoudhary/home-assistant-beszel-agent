package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPublishOnlyChangesConfiguration(t *testing.T) {
	for _, value := range []any{nil, false, true, "true", 1} {
		data, _ := json.Marshal(testConfig())
		options := map[string]any{}
		_ = json.Unmarshal(data, &options)
		delete(options, "publish_only_changes")
		if value != nil {
			options["publish_only_changes"] = value
		}
		data, _ = json.Marshal(options)
		filename := filepath.Join(t.TempDir(), "options.json")
		if err := os.WriteFile(filename, data, 0600); err != nil {
			t.Fatal(err)
		}
		config, err := loadConfig(filename)
		valid := value == nil || value == false || value == true
		if (err == nil) != valid || (valid && config.PublishOnlyChanges != (value != false)) {
			t.Fatalf("publish_only_changes=%v: enabled=%v error=%v", value, config.PublishOnlyChanges, err)
		}
	}
}

type publicationLab struct {
	s      *service
	p      *recordingPublisher
	now    time.Time
	source time.Time
	system System
}

func newPublicationLab(t *testing.T) *publicationLab {
	t.Helper()
	now := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	lab := &publicationLab{now: now, source: now, system: System{ID: "sys000000000001", Name: "Server", Status: "up"}}
	b := newTelemetry(testConfig(), lab.system, now)
	lab.s, lab.p = telemetryService(t, b)
	lab.s.now = func() time.Time { return lab.now }
	return lab
}

func (l *publicationLab) telemetry(value float64, attrs map[string]any) *telemetry {
	b := newTelemetry(l.s.cfg, l.system, l.now)
	b.gauge("memory", "", "total", "Memory total", value, true, "B", "data_size", l.source, 180, false, attrs)
	return b
}

func (l *publicationLab) publish(t *testing.T, value float64, attrs map[string]any) {
	t.Helper()
	if err := l.s.publishTelemetry(l.system, l.telemetry(value, attrs)); err != nil {
		t.Fatal(err)
	}
}

func (l *publicationLab) advance(seconds int) {
	l.now = l.now.Add(time.Duration(seconds) * time.Second)
	l.source = l.now
}

func TestUnchangedPublicationsAndRefreshes(t *testing.T) {
	l := newPublicationLab(t)
	l.publish(t, 1024, nil)
	root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
	originalAttrs := l.p.last(root + "/attributes")
	originalCount := len(l.p.messages)
	l.advance(30)
	l.publish(t, 1024, nil)
	if len(l.p.messages) != originalCount {
		t.Fatal("identical reading with a newer source timestamp was republished")
	}
	l.advance(30)
	l.publish(t, 1024, nil)
	updates := &recordingPublisher{messages: l.p.messages[originalCount:]}
	if len(updates.messages) != 4 || updates.last(root) != "1024" || updates.last(root+"/attributes") != originalAttrs || updates.last(root+"/availability") != "" {
		t.Fatal("refresh must resend the two current states and identical attribute snapshots only", updates.messages)
	}
	l.advance(15)
	l.publish(t, 2048, nil)
	if l.p.last(root) != "2048" || l.p.last(root+"_readable") != "2.05 KB" || l.p.last(root+"/attributes") == originalAttrs {
		t.Fatal("changed values did not immediately carry their latest metadata")
	}
	for _, message := range l.p.messages {
		if (message.topic == root || message.topic == root+"/attributes") && message.retain {
			t.Fatal("live readings were retained")
		}
	}
}

func TestAttributeChangesAreNotLost(t *testing.T) {
	l := newPublicationLab(t)
	l.publish(t, 1024, map[string]any{"model": "old"})
	before := len(l.p.messages)
	l.advance(10)
	l.publish(t, 1024, map[string]any{"model": "new"})
	root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
	updates := &recordingPublisher{messages: l.p.messages[before:]}
	attrs := obj(json.RawMessage(updates.last(root + "/attributes")))
	if len(updates.messages) != 2 || attrs.text("model") != "new" || attrs.text("source_timestamp") != l.source.Format(time.RFC3339Nano) || updates.last(root) != "" {
		t.Fatal("meaningful metadata changes were suppressed or republished an unchanged state", updates.messages)
	}
}

func TestPublicationFreshnessRecoveryAndCacheReset(t *testing.T) {
	l := newPublicationLab(t)
	l.publish(t, 1024, nil)
	root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
	source := l.source
	for _, age := range []int{60, 120, 180, 181} {
		l.now = source.Add(time.Duration(age) * time.Second)
		before := len(l.p.messages)
		l.publish(t, 1024, nil)
		if age == 181 {
			updates := &recordingPublisher{messages: l.p.messages[before:]}
			if updates.last(root+"/availability") != "offline" || updates.last(root) != "" || updates.last(root+"/attributes") != "" {
				t.Fatal("refresh replayed an expired source sample", updates.messages)
			}
		} else if l.p.last(root+"/availability") != "online" {
			t.Fatal("valid unchanged reading expired")
		}
	}
	l.source = l.now
	before := len(l.p.messages)
	l.publish(t, 1024, nil)
	updates := &recordingPublisher{messages: l.p.messages[before:]}
	if updates.last(root) != "1024" || updates.last(root+"/attributes") == "" || updates.last(root+"/availability") != "online" {
		t.Fatal("identical reading did not recover with a fresh snapshot")
	}
	l.s.resetPublicationCache() // MQTT reconnect or Home Assistant birth.
	before = len(l.p.messages)
	l.publish(t, 1024, nil)
	updates = &recordingPublisher{messages: l.p.messages[before:]}
	if len(updates.messages) != 8 || updates.last(root) != "1024" || updates.last(root+"/availability") != "online" {
		t.Fatal("reconnect did not resend discovery, values, attributes and availability")
	}
	// A reset must not republish data without a current, valid observation.
	l.s.resetPublicationCache()
	l.now = l.now.Add(181 * time.Second)
	before = len(l.p.messages)
	l.publish(t, 1024, nil)
	updates = &recordingPublisher{messages: l.p.messages[before:]}
	if updates.last(root) != "" || updates.last(root+"/availability") != "offline" {
		t.Fatal("reconnect replayed cached values for stale data")
	}
}

type interruptedPublisher struct {
	*recordingPublisher
	fail string
}

func (p *interruptedPublisher) publish(topic string, value any, retain bool) error {
	if topic == p.fail {
		return errors.New("test publish failed")
	}
	return p.recordingPublisher.publish(topic, value, retain)
}

func TestFailedPublicationsAreRetried(t *testing.T) {
	for _, suffix := range []string{"", "/attributes", "/availability"} {
		t.Run(suffix, func(t *testing.T) {
			l := newPublicationLab(t)
			root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
			p := &interruptedPublisher{recordingPublisher: l.p, fail: root + suffix}
			l.s.pub = p
			if err := l.s.publishTelemetry(l.system, l.telemetry(1024, nil)); err == nil {
				t.Fatal("publication failure was hidden")
			}
			before := len(l.p.messages)
			p.fail = ""
			if err := l.s.publishTelemetry(l.system, l.telemetry(1024, nil)); err != nil {
				t.Fatal(err)
			}
			updates := &recordingPublisher{messages: l.p.messages[before:]}
			if updates.last(root+suffix) == "" || l.p.last(root) != "1024" || l.p.last(root+"/availability") != "online" {
				t.Fatal("failed outgoing topic was cached instead of retried")
			}
		})
	}
}

func TestDiscoveryChangesAndRemovalRefreshReadings(t *testing.T) {
	l := newPublicationLab(t)
	l.publish(t, 1024, nil)
	root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
	before := len(l.p.messages)
	l.system.Name = "Renamed server"
	l.publish(t, 1024, nil)
	updates := &recordingPublisher{messages: l.p.messages[before:]}
	if updates.last(root) != "1024" || updates.last(root+"/attributes") == "" {
		t.Fatal("changed discovery did not refresh a potentially reloaded entity")
	}
	topic := l.s.state.discoveryTopic("sensor", l.system.ID, "memory_total")
	if err := l.s.removeEntity(topic); err != nil {
		t.Fatal(err)
	}
	before = len(l.p.messages)
	l.publish(t, 1024, nil)
	updates = &recordingPublisher{messages: l.p.messages[before:]}
	if updates.last(topic) == "" || updates.last(root) != "1024" || updates.last(root+"/attributes") == "" || updates.last(root+"/availability") != "online" {
		t.Fatal("reappearing entity reused obsolete publication cache")
	}
}

func TestDiscoveryWaitsForManifestOnEveryAttempt(t *testing.T) {
	l := newPublicationLab(t)
	s := l.s
	dir := s.dir
	blocked := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.dir = blocked
	topic := s.state.discoveryTopic("sensor", "bridge", "hub_version")
	for range 2 {
		if err := s.configMessage(topic, map[string]string{"name": "Hub version"}, ownedEntity{Metric: "hub_version"}); err == nil {
			t.Fatal("diagnostic discovery bypassed a failed ownership write")
		}
		if err := s.publishTelemetry(l.system, l.telemetry(1024, nil)); err == nil {
			t.Fatal("telemetry discovery bypassed a failed ownership write")
		}
		if len(s.state.Topics) != 0 || len(l.p.messages) != 0 {
			t.Fatal("failed persist left a partial manifest or published a message")
		}
	}
	s.dir = dir
	l.publish(t, 1024, nil)
	stored, err := loadState(dir)
	if err != nil || len(stored.Topics) != 2 || len(l.p.messages) == 0 {
		t.Fatal("recovery did not persist and publish both new readings", err)
	}
}

func TestPublishingEveryPollOptOutAndReduction(t *testing.T) {
	counts := map[bool]int{}
	for _, enabled := range []bool{false, true} {
		l := newPublicationLab(t)
		l.s.cfg.PublishOnlyChanges = enabled
		l.publish(t, 1024, nil)
		before := len(l.p.messages)
		for i := 0; i < 6; i++ {
			l.advance(30)
			l.publish(t, 1024, nil)
		}
		counts[enabled] = len(l.p.messages) - before
		if !enabled {
			root := l.s.state.hostRoot(l.system.ID) + "/memory_total"
			attrs := obj(json.RawMessage(l.p.last(root + "/attributes")))
			if attrs.text("source_timestamp") != l.source.Format(time.RFC3339Nano) {
				t.Fatal("legacy mode no longer publishes the latest timestamp every poll")
			}
		}
	}
	if counts[true] != 12 || counts[false] != 36 {
		t.Fatal("unexpected message counts for six unchanged polls", counts)
	}
	t.Logf("Two unchanged byte sensors over six polls: %d -> %d MQTT messages", counts[false], counts[true])
}

func TestGroupedTimestampOnlyChangesAreSuppressed(t *testing.T) {
	l := newPublicationLab(t)
	l.s.cfg.GroupEntities = true
	publish := func(memory int) {
		b := newTelemetry(l.s.cfg, l.system, l.now)
		b.text("containers", "web", "status", "Web status", "Up", l.source, 180, true, false, nil)
		b.gauge("containers", "web", "memory", "Web memory", float64(memory), true, "B", "data_size", l.source.Add(-time.Second), 180, false, nil)
		b.timestamp("containers", "web", "last_updated", "Web updated", l.source, false)
		if err := l.s.publishTelemetry(l.system, b); err != nil {
			t.Fatal(err)
		}
	}
	publish(1024)
	before := len(l.p.messages)
	l.advance(30)
	publish(1024)
	if len(l.p.messages) != before {
		t.Fatal("grouped source timestamps alone changed the published snapshot")
	}
	l.advance(10)
	publish(2048)
	root := l.s.state.hostRoot(l.system.ID) + "/" + metricKey("containers", "web", "status")
	attrs := obj(json.RawMessage(l.p.last(root + "/attributes")))
	if string(attrs["memory_bytes"]) != "2048" || attrs.text("memory_readable") != "2.05 KB" || attrs.text("last_updated") != l.source.Format(time.RFC3339Nano) {
		t.Fatal("grouped value changes lost their latest timestamps or values", attrs)
	}
}
