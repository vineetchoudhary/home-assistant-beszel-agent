package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testBroker speaks enough MQTT 3.1.1 for the collector's real client: it
// checks the password, acknowledges QoS 1 publications and records them.
type testBroker struct {
	listener net.Listener
	mu       sync.Mutex
	password string
	accepted int
	messages []publication
	conns    map[net.Conn]bool
}

func newTestBroker(t *testing.T, password string) *testBroker {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &testBroker{listener: listener, password: password, conns: map[net.Conn]bool{}}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go b.serve(connection)
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); b.disconnectClients() })
	return b
}

func (b *testBroker) address() (string, int) {
	host, port, _ := net.SplitHostPort(b.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	return host, number
}

func (b *testBroker) disconnectClients() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for connection := range b.conns {
		_ = connection.Close()
	}
}

func (b *testBroker) setPassword(password string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.password = password
}

func (b *testBroker) snapshot() (int, []publication) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.accepted, append([]publication{}, b.messages...)
}

func (b *testBroker) serve(connection net.Conn) {
	defer connection.Close()
	defer func() { b.mu.Lock(); delete(b.conns, connection); b.mu.Unlock() }()
	reader := bufio.NewReader(connection)
	var writing sync.Mutex
	write := func(packet ...byte) { writing.Lock(); _, _ = connection.Write(packet); writing.Unlock() }
	for {
		header, err := reader.ReadByte()
		if err != nil {
			return
		}
		length := 0
		for shift := 0; ; shift += 7 {
			digit, err := reader.ReadByte()
			if err != nil {
				return
			}
			length |= int(digit&0x7f) << shift
			if digit&0x80 == 0 {
				break
			}
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			return
		}
		field := func() string {
			size := int(body[0])<<8 | int(body[1])
			value := string(body[2 : 2+size])
			body = body[2+size:]
			return value
		}
		switch header >> 4 {
		case 1: // CONNECT
			field() // Protocol name.
			flags := body[1]
			body = body[4:]
			field() // Client identifier.
			if flags&0x04 != 0 {
				field() // Will topic.
				field() // Will message.
			}
			password := ""
			if flags&0x80 != 0 {
				field() // Username.
			}
			if flags&0x40 != 0 {
				password = field()
			}
			b.mu.Lock()
			authorized := password == b.password
			if authorized {
				b.accepted++
				b.conns[connection] = true
			}
			b.mu.Unlock()
			if !authorized {
				write(0x20, 0x02, 0x00, 0x05)
				return
			}
			write(0x20, 0x02, 0x00, 0x00)
		case 3: // PUBLISH
			topic := field()
			if (header>>1)&3 == 1 {
				write(0x40, 0x02, body[0], body[1])
				body = body[2:]
			}
			b.mu.Lock()
			b.messages = append(b.messages, publication{topic, string(body), header&1 == 1})
			b.mu.Unlock()
		case 8: // SUBSCRIBE
			write(0x90, 0x03, body[0], body[1], 0x01)
		case 12: // PINGREQ
			write(0xD0, 0x00)
		case 14: // DISCONNECT
			return
		}
	}
}

// collectorHub serves one healthy system with a current sample.
func collectorHub(t *testing.T) *httptest.Server {
	t.Helper()
	system := fixture[page[json.RawMessage]](t, "0.21.0", "systems.json").Items[0]
	var identity struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(system, &identity); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/auth-with-password"):
			respond(w, map[string]string{"token": "test-session"})
		case strings.HasSuffix(r.URL.Path, "/api/beszel/info"):
			respond(w, HubInfo{Key: "ssh-ed25519 collector-test", Version: "0.21.0"})
		case strings.HasSuffix(r.URL.Path, "/systems/records"):
			respond(w, map[string]any{"page": 1, "totalPages": 1, "totalItems": 1, "items": []json.RawMessage{system}})
		case strings.HasSuffix(r.URL.Path, "/system_stats/records"):
			record := sampleObject(t, identity.ID)
			record["created"] = time.Now().UTC().Format("2006-01-02 15:04:05.000Z")
			if strings.Contains(r.URL.Query().Get("filter"), "10m") {
				record["type"] = "10m"
			}
			respond(w, map[string]any{"page": 1, "totalPages": 1, "totalItems": 1, "items": []any{record}})
		default:
			respond(w, map[string]any{"page": 1, "totalPages": 0, "totalItems": 0, "items": []any{}})
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}

func TestSavingSettingsKeepsEntitiesAvailable(t *testing.T) {
	t.Setenv("SUPERVISOR_TOKEN", "")
	broker := newTestBroker(t, "")
	c := testConfig()
	c.HubURL, c.Profile = collectorHub(t).URL, "full"
	c.MQTTHost, c.MQTTPort = broker.address()
	dir := t.TempDir()
	a := newApplication(context.Background(), dir, managedSettings{Version: 1, Revision: 1, Config: c})
	a.mu.Lock()
	a.startLocked()
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.stopLocked(); a.mu.Unlock() }()
	synced := func() bool {
		a.health.mu.Lock()
		defer a.health.mu.Unlock()
		return a.health.status.LastSync != "" && a.health.status.MQTTConnected && a.health.status.Systems == 1
	}
	eventually(t, "the first sync", synced)
	save := func(change func(*Config)) int {
		t.Helper()
		var view settingsRequest
		if err := json.Unmarshal(webRequest(a, "GET", "/api/settings", "", "172.30.32.2:1", "").Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		change(&view.Config)
		body, _ := json.Marshal(view)
		return webRequest(a, "PUT", "/api/settings", string(body), "172.30.32.2:1", a.csrf).Code
	}
	removed := func(messages []publication, key string) bool {
		for _, message := range messages {
			if strings.HasSuffix(message.topic, "_"+key+"/config") && message.value == "" && message.retain {
				return true
			}
		}
		return false
	}
	connections, before := broker.snapshot()
	if removed(before, "memory_usage") {
		t.Fatal("full profile did not discover memory usage")
	}
	// Narrowing the selection needs no new Hub or MQTT session.
	if code := save(func(c *Config) { c.Profile, c.Metrics, c.PollInterval = "custom", []string{"cpu_usage"}, 45 }); code != 200 {
		t.Fatal("settings were rejected", code)
	}
	eventually(t, "the narrowed selection", func() bool {
		_, messages := broker.snapshot()
		return removed(messages[len(before):], "memory_usage")
	})
	after, messages := broker.snapshot()
	if after != connections {
		t.Fatal("saving an unrelated setting opened a new MQTT session")
	}
	for _, message := range messages[len(before):] {
		if strings.HasSuffix(message.topic, "/availability") && message.value == "offline" && strings.Count(message.topic, "/") <= 3 {
			t.Fatal("saving an unrelated setting marked the Bridge or Hub unavailable", message.topic)
		}
		if strings.HasSuffix(message.topic, "_cpu_usage/config") {
			t.Fatal("unchanged discovery was republished", message.topic)
		}
	}
	saved, err := loadSettings(dir, "")
	if err != nil || saved.Revision != 2 || saved.Config.Profile != "custom" || saved.Config.PollInterval != 45 {
		t.Fatalf("applied settings were not persisted: %v %+v", err, saved)
	}
	// A different MQTT session is a new connection, as before.
	if code := save(func(c *Config) { c.HAStatusTopic = "custom/status" }); code != 200 {
		t.Fatal("connection settings were rejected", code)
	}
	eventually(t, "the replacement MQTT session", func() bool {
		count, _ := broker.snapshot()
		return count == connections+1 && synced()
	})
}

func TestCollectorFollowsChangedSupervisorBrokerSettings(t *testing.T) {
	delay := mqttResolveAfter
	mqttResolveAfter = 20 * time.Millisecond
	t.Cleanup(func() { mqttResolveAfter = delay })
	broker := newTestBroker(t, "first-password")
	host, port := broker.address()
	var mu sync.Mutex
	password := "first-password"
	supervisor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		respond(w, map[string]any{"result": "ok", "data": map[string]any{"host": host, "port": port, "username": "bridge", "password": password, "ssl": false}})
	}))
	defer supervisor.Close()
	t.Setenv("SUPERVISOR_TOKEN", "private-supervisor-token")
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", supervisor.URL)
	c := testConfig()
	c.HubURL, c.MQTTSource, c.MQTTHost, c.PollInterval = collectorHub(t).URL, "supervisor", "", 1
	h := &health{status: healthStatus{Alive: true}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runCollector(ctx, c, t.TempDir(), h, &runtimeMonitor{}, nil, nil) }()
	connected := func(sessions int) func() bool {
		return func() bool {
			accepted, _ := broker.snapshot()
			h.mu.Lock()
			defer h.mu.Unlock()
			return accepted == sessions && h.status.MQTTConnected && h.status.LastSync != ""
		}
	}
	eventually(t, "the first MQTT session", connected(1))
	// The broker app is reinstalled: Supervisor now reports another password.
	mu.Lock()
	password = "second-password"
	mu.Unlock()
	broker.setPassword("second-password")
	broker.disconnectClients()
	eventually(t, "a session with the new Supervisor credentials", connected(2))
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not stop")
	}
}

func TestEntityEnablingFollowsChangesThenRunsOccasionally(t *testing.T) {
	data, b, _ := expandedFixture(t)
	b.smartMetrics(expandedRecords(data, "smart_devices"))
	s, _ := telemetryService(t, b)
	now := b.now
	s.now = func() time.Time { return now }
	s.cfg.EnableAllEntities = true
	if err := s.publishTelemetry(b.system, b); err != nil {
		t.Fatal(err)
	}
	address, requests := registryServer(t, nil, "")
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", "http"+strings.TrimSuffix(strings.TrimPrefix(address, "ws"), "/core/websocket"))
	t.Setenv("SUPERVISOR_TOKEN", "secret-test-token")
	checked := func() bool {
		t.Helper()
		s.enableEntities(context.Background())
		select {
		case <-requests:
			return true
		case <-time.After(100 * time.Millisecond):
			return false
		}
	}
	// Home Assistant registers entities after discovery arrives, so the polls
	// that follow a change each check the registry.
	for pass := 1; pass <= entityEnablePassesAfterChange; pass++ {
		now = now.Add(30 * time.Second)
		if !checked() {
			t.Fatal("registry was not checked after new discovery, pass", pass)
		}
	}
	for poll := 0; poll < 5; poll++ {
		now = now.Add(30 * time.Second)
		if checked() {
			t.Fatal("an idle poll read the whole entity registry")
		}
	}
	now = now.Add(entityEnableInterval)
	if !checked() {
		t.Fatal("the occasional registry check never ran")
	}
	now = now.Add(30 * time.Second)
	if checked() {
		t.Fatal("the occasional check repeated on the next poll")
	}
	// Renamed discovery reloads the entity in Home Assistant.
	b.system.Name = "Renamed server"
	if err := s.publishTelemetry(b.system, b); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second)
	if !checked() {
		t.Fatal("changed discovery did not prompt a registry check")
	}
	// A failed check is repeated on the next poll.
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", "http://127.0.0.1:1")
	s.entityEnablePasses = 0
	now = now.Add(entityEnableInterval)
	s.enableEntities(context.Background())
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", "http"+strings.TrimSuffix(strings.TrimPrefix(address, "ws"), "/core/websocket"))
	now = now.Add(30 * time.Second)
	if !checked() {
		t.Fatal("failed registry check was not retried")
	}
}
