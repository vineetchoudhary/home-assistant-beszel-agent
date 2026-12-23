package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClockDifferenceIsNotMistakenForOldData(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		created time.Duration // Relative to this Bridge's clock.
		ahead   time.Duration // The Hub's clock, relative to this Bridge's.
		want    string
	}{
		"current":                         {-20 * time.Second, 0, ""},
		"small difference":                {20 * time.Second, 25 * time.Second, ""},
		"Hub ahead":                       {40 * time.Second, 60 * time.Second, "ahead"},
		"Hub ahead behind a proxy":        {40 * time.Second, 0, "ahead"},
		"Hub behind":                      {-10 * time.Minute, -9*time.Minute - 40*time.Second, "behind"},
		"Hub behind and data really old":  {-time.Hour, -10 * time.Minute, ""},
		"old data, clocks agree":          {-10 * time.Minute, 0, ""},
		"slightly behind, still accepted": {-2 * time.Minute, -100 * time.Second, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := clockDifference(now.Add(test.created), now, test.ahead, 180)
			if (got != nil) != (test.want != "") || (got != nil && !strings.Contains(got.Error(), "clock is "+test.want)) {
				t.Fatalf("got %v, want %q", got, test.want)
			}
		})
	}
	if clockDifference(time.Time{}, now, -time.Hour, 180) != nil {
		t.Fatal("missing timestamp was explained as a clock difference")
	}
}

func TestClockDifferenceReachesStatusAndReadings(t *testing.T) {
	system := fixture[page[json.RawMessage]](t, "0.21.0", "systems.json").Items[0]
	id := obj(system).text("id")
	for name, test := range map[string]struct {
		offset time.Duration
		status string
		reason string
	}{
		"ahead":  {45 * time.Second, "the Hub's clock is ahead of this Bridge", "seconds in the future"},
		"behind": {-10 * time.Minute, "the Hub's clock is behind this Bridge", "The Hub's clock is 10 mins behind this Bridge"},
		"agree":  {0, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hubTime := time.Now().Add(test.offset).UTC()
				w.Header().Set("Date", hubTime.Format(http.TimeFormat))
				switch {
				case strings.HasSuffix(r.URL.Path, "/api/beszel/info"):
					respond(w, HubInfo{Key: "ssh-ed25519 clock-test", Version: "0.21.0"})
				case strings.HasSuffix(r.URL.Path, "/systems/records"):
					respond(w, map[string]any{"page": 1, "totalPages": 1, "totalItems": 1, "items": []json.RawMessage{system}})
				case strings.HasSuffix(r.URL.Path, "/system_stats/records") && !strings.Contains(r.URL.Query().Get("filter"), "10m"):
					record := sampleObject(t, id)
					record["created"] = hubTime.Format("2006-01-02 15:04:05.000Z")
					respond(w, map[string]any{"page": 1, "totalPages": 1, "totalItems": 1, "items": []any{record}})
				default:
					respond(w, map[string]any{"page": 1, "totalPages": 0, "totalItems": 0, "items": []any{}})
				}
			}))
			defer server.Close()
			c := testConfig()
			c.HubURL = server.URL
			hub, _ := newHub(c)
			hub.token = "fixture"
			state, _ := loadState(t.TempDir())
			_ = state.initialize(HubInfo{Key: "ssh-ed25519 clock-test"}, c.DiscoveryPrefix, "tcp://broker:1883")
			p := &recordingPublisher{}
			s := &service{cfg: c, dir: t.TempDir(), hub: hub, state: state, pub: p, health: &health{}, now: time.Now, published: map[string]string{}, monitor: &runtimeMonitor{}}
			logged := ""
			for poll := 0; poll < 2; poll++ {
				if err := s.sync(context.Background()); err != nil {
					t.Fatal(err)
				}
				// A warning that changed with every poll would fill the log.
				if poll > 0 && s.warnings[id] != logged {
					t.Fatal("clock warning is not stable", logged, s.warnings[id])
				}
				logged = s.warnings[id]
			}
			if (test.status == "") != (s.health.status.Error == "") || !strings.Contains(s.health.status.Error, test.status) || !strings.Contains(logged, test.status) {
				t.Fatalf("status %q and log %q do not explain the clock", s.health.status.Error, logged)
			}
			for _, entity := range s.monitor.snapshot(healthStatus{HubConnected: true, MQTTConnected: true}, true, false)[0].Entities {
				if entity.Key != "cpu_usage" && entity.Key != "memory_total" && entity.Key != "connectivity" {
					continue
				}
				if entity.Available != (test.reason == "") || (test.reason != "" && (entity.Code != "clock_difference" || !strings.Contains(entity.Reason, test.reason))) {
					t.Fatalf("%s: %t %s %q", entity.Key, entity.Available, entity.Code, entity.Reason)
				}
			}
			if want := map[bool]string{true: "online", false: "offline"}[test.reason == ""]; p.last(state.hostRoot(id)+"/memory_total/availability") != want {
				t.Fatal("clock difference changed when readings are published")
			}
		})
	}
}
