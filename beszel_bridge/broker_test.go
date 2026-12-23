package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// close stops accepting connections, like a broker that was uninstalled.
func (b *testBroker) close() {
	_ = b.listener.Close()
	b.disconnectClients()
}

func (b *testBroker) discovered() map[string]string {
	_, messages := b.snapshot()
	topics := map[string]string{}
	for _, message := range messages {
		if strings.HasSuffix(message.topic, "/config") && message.value != "" {
			topics[message.topic] = message.value
		}
	}
	return topics
}

func supervisorBroker(t *testing.T) func(*testBroker) {
	t.Helper()
	var mu sync.Mutex
	var host string
	var port int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		respond(w, map[string]any{"result": "ok", "data": map[string]any{"host": host, "port": port, "username": "bridge", "password": "", "ssl": false}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("SUPERVISOR_TOKEN", "private-supervisor-token")
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", server.URL)
	return func(b *testBroker) {
		mu.Lock()
		defer mu.Unlock()
		host, port = b.address()
	}
}

func TestCollectorMovesToAReplacedSupervisorBroker(t *testing.T) {
	delay := mqttResolveAfter
	mqttResolveAfter = 20 * time.Millisecond
	t.Cleanup(func() { mqttResolveAfter = delay })
	first, second := newTestBroker(t, ""), newTestBroker(t, "")
	provide := supervisorBroker(t)
	provide(first)
	c := testConfig()
	c.HubURL, c.MQTTSource, c.MQTTHost, c.PollInterval = collectorHub(t).URL, "supervisor", "", 1
	dir := t.TempDir()
	h := &health{status: healthStatus{Alive: true}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runCollector(ctx, c, dir, h, &runtimeMonitor{}, nil, nil) }()
	synced := func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.status.MQTTConnected && h.status.LastSync != "" && h.status.Error == ""
	}
	eventually(t, "the first broker's sync", synced)
	before := first.discovered()
	if len(before) < 10 {
		t.Fatal("first broker received no discovery", len(before))
	}
	// The broker app was replaced by another one, for example Mosquitto by EMQX.
	provide(second)
	first.close()
	eventually(t, "the same discovery on the new broker", func() bool { return len(second.discovered()) == len(before) && synced() })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The same discovery keeps the IDs, so Home Assistant keeps its entities.
	for topic, payload := range second.discovered() {
		if before[topic] != payload {
			t.Fatal("broker change altered an entity", topic)
		}
	}
	host, port := second.address()
	if state, err := loadState(dir); err != nil || state.Broker != brokerAddress(Config{MQTTHost: host, MQTTPort: port}) || len(state.Topics) != len(before) {
		t.Fatal("manifest does not follow the new broker", err)
	}
	// A paused Bridge can also remove its discovery after such a change.
	third := newTestBroker(t, "")
	provide(third)
	if err := cleanup(context.Background(), c, dir); err != nil {
		t.Fatal("replaced broker blocks discovery cleanup", err)
	}
	if state, _ := loadState(dir); state.Namespace != "" {
		t.Fatal("cleanup kept its manifest")
	}
}

func TestLeavingAnUnreachableBroker(t *testing.T) {
	t.Setenv("SUPERVISOR_TOKEN", "")
	hub := collectorHub(t)
	unused, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := unused.Addr().(*net.TCPAddr).Port
	_ = unused.Close()
	for name, hubKey := range map[string]string{"same Hub": "ssh-ed25519 collector-test", "another Hub": "ssh-ed25519 previous"} {
		t.Run(name, func(t *testing.T) {
			c := testConfig()
			c.HubURL, c.MQTTHost, c.MQTTPort = hub.URL, "127.0.0.1", deadPort
			dir := t.TempDir()
			state, _ := loadState(dir)
			if err := state.initialize(HubInfo{Key: hubKey}, c.DiscoveryPrefix, brokerAddress(c)); err != nil {
				t.Fatal(err)
			}
			state.Topics[state.discoveryTopic("sensor", "bridge", "hub_version")] = ownedEntity{Metric: "hub_version"}
			state.Containers["sys000000000001/aaaaaaaaaaaa"] = containerOwner{Name: "plex", ID: "bbbbbbbbbbbb"}
			state.HistoryKeepDays = 7
			if err := state.save(dir); err != nil {
				t.Fatal(err)
			}
			a := newApplication(context.Background(), dir, managedSettings{Version: 1, Revision: 1, Config: c})
			a.mu.Lock()
			a.startLocked()
			a.mu.Unlock()
			defer func() { a.mu.Lock(); a.stopLocked(); a.mu.Unlock() }()
			broker := newTestBroker(t, "")
			next := cloneConfig(c)
			next.MQTTHost, next.MQTTPort = broker.address()
			refusal := ""
			save := func(flags string) (int, string) {
				t.Helper()
				config, _ := json.Marshal(next)
				w := webRequest(a, http.MethodPut, "/api/settings", `{"revision":1,"config":`+string(config)+flags+`}`, "172.30.32.2:1234", a.csrf)
				var result struct{ Code, Error string }
				_ = json.Unmarshal(w.Body.Bytes(), &result)
				refusal = result.Error
				if strings.Contains(result.Error, "127.0.0.1") {
					t.Fatal("refusal contains a broker address", result.Error)
				}
				return w.Code, result.Code
			}
			for _, step := range []struct{ flags, code string }{
				{"", "cleanup_required"},
				{`,"cleanup_previous":true`, "previous_broker_unavailable"},
			} {
				if status, code := save(step.flags); status != http.StatusConflict || code != step.code {
					t.Fatalf("%q: got %d %s, want %s", step.flags, status, code, step.code)
				}
				if step.code == "previous_broker_unavailable" {
					// A broker that only moved is still in use by Home Assistant.
					moved := strings.Contains(refusal, "has a new address")
					if sameHub := hubKey == "ssh-ed25519 collector-test"; moved != sameHub || strings.Contains(refusal, "no longer uses") == sameHub {
						t.Fatal("refusal gives the wrong advice", refusal)
					}
				}
				if a.settings.Revision != 1 || a.settings.Config.MQTTPort != deadPort {
					t.Fatal("refused change was saved")
				}
				if kept, _ := loadState(dir); kept.Namespace != state.Namespace || len(kept.Topics) != 1 {
					t.Fatal("refused change lost discovery ownership")
				}
			}
			if status, code := save(`,"cleanup_previous":true,"forget_previous":true`); status != http.StatusOK {
				t.Fatal("cannot leave an unreachable broker", status, code)
			}
			eventually(t, "discovery on the new broker", func() bool { return len(broker.discovered()) > 10 })
			moved, err := loadState(dir)
			if err != nil {
				t.Fatal(err)
			}
			sameHub := hubKey == "ssh-ed25519 collector-test"
			if moved.Broker != brokerAddress(next) || (moved.Namespace == state.Namespace) != sameHub || (moved.HistoryKeepDays == 7) != sameHub {
				t.Fatalf("unexpected manifest after leaving the broker: %+v", moved)
			}
			if owner := moved.Containers["sys000000000001/aaaaaaaaaaaa"]; owner.Name != "plex" {
				t.Fatal("leaving the broker lost a container identity")
			}
		})
	}
}

func TestReachablePreviousBrokerIsStillCleanedUp(t *testing.T) {
	t.Setenv("SUPERVISOR_TOKEN", "")
	previous, broker := newTestBroker(t, ""), newTestBroker(t, "")
	c := testConfig()
	c.HubURL = collectorHub(t).URL
	c.MQTTHost, c.MQTTPort = previous.address()
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "ssh-ed25519 collector-test"}, c.DiscoveryPrefix, brokerAddress(c))
	topic := state.discoveryTopic("sensor", "bridge", "hub_version")
	state.Topics[topic] = ownedEntity{Metric: "hub_version"}
	_ = state.save(dir)
	a := newApplication(context.Background(), dir, managedSettings{Version: 1, Revision: 1, Config: c, Paused: true})
	next := cloneConfig(c)
	next.MQTTHost, next.MQTTPort = broker.address()
	if err := a.apply(context.Background(), settingsRequest{Revision: 1, Config: next, CleanupPrevious: true}); err != nil {
		t.Fatal(err)
	}
	_, messages := previous.snapshot()
	removed := false
	for _, message := range messages {
		removed = removed || (message.topic == topic && message.value == "" && message.retain)
	}
	if !removed || a.settings.Revision != 2 {
		t.Fatal("previous broker kept the Bridge's discovery")
	}
}
