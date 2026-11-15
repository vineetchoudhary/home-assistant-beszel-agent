package main

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectHomeAssistantAPIUsesVerifiedTLSAndExactScope(t *testing.T) {
	address, requests := registryServer(t, []map[string]any{
		{"entity_id": "sensor.owned", "unique_id": "owned", "platform": "mqtt", "disabled_by": "integration"},
		{"entity_id": "sensor.foreign", "unique_id": "foreign", "platform": "mqtt", "disabled_by": "integration"},
	}, "")
	target, _ := url.Parse("http" + strings.TrimPrefix(address, "ws"))
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Director = func(r *http.Request) {
		if r.URL.Path != "/ha/api/websocket" {
			t.Errorf("incorrect direct API base path: %s", r.URL.Path)
		}
		r.URL.Scheme, r.URL.Host, r.URL.Path = target.Scheme, target.Host, "/core/websocket"
	}
	server := httptest.NewTLSServer(proxy)
	defer server.Close()
	c := testConfig()
	c.HomeAssistantURL, c.HomeAssistantToken = server.URL+"/ha", "secret-test-token"
	if _, err := manageConfiguredEntities(context.Background(), c, map[string]bool{"owned": true}, true, 0); err == nil {
		t.Fatal("untrusted API certificate accepted")
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	c.HomeAssistantCAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(c.HomeAssistantCAFile, cert, 0600); err != nil {
		t.Fatal(err)
	}
	count, err := manageConfiguredEntities(context.Background(), c, map[string]bool{"owned": true}, true, 0)
	if err != nil || count != 1 {
		t.Fatal("direct API failed with trusted certificate", err)
	}
	updates := <-requests
	if len(updates) != 1 || updates[0]["entity_id"] != "sensor.owned" {
		t.Fatal("direct API changed unrelated entity")
	}
	if _, err := manageConfiguredEntities(context.Background(), c, map[string]bool{}, false, 0); err != nil {
		t.Fatal("read-only connection test failed", err)
	}
	if len(<-requests) != 0 {
		t.Fatal("connection test changed entities")
	}
	if count, err := manageConfiguredEntities(context.Background(), c, map[string]bool{"owned": true}, false, 2); err != nil || count != 1 {
		t.Fatal("direct history cleanup failed", err)
	}
	updates = <-requests
	if len(updates) != 1 || updates[0]["type"] != "call_service" {
		t.Fatal("incorrect retention API request")
	}
}

func TestDirectHomeAssistantAPIPreservesSupervisorFallback(t *testing.T) {
	t.Setenv("BESZEL_BRIDGE_SUPERVISOR_URL", "https://supervisor.example")
	t.Setenv("SUPERVISOR_TOKEN", "supervisor-test-token")
	address, token := homeAssistantAPI(Config{})
	if address != "wss://supervisor.example/core/websocket" || token != "supervisor-test-token" {
		t.Fatal("Supervisor fallback changed")
	}
	address, token = homeAssistantAPI(Config{HomeAssistantURL: "https://ha.example/prefix/", HomeAssistantToken: "direct-test-token"})
	if address != "wss://ha.example/prefix/api/websocket" || token != "direct-test-token" {
		t.Fatal("direct API did not override Supervisor")
	}
}
