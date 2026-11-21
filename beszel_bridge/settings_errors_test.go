package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMalformedFormRequestsExplainTheProblemWithoutValues(t *testing.T) {
	for _, tc := range []struct {
		name, body, message, field string
		status                     int
	}{
		{"port text", `{"config":{"mqtt_port":"private-secret-value"}}`, "MQTT port must be a whole number", "mqtt_port", 400},
		{"fractional interval", `{"config":{"poll_interval":15.5}}`, "Update interval must be a whole number", "poll_interval", 400},
		{"boolean text", `{"config":{"publish_only_changes":"private-secret-value"}}`, "Publish only changed readings must be on or off", "publish_only_changes", 400},
		{"list shape", `{"config":{"metrics":"private-secret-value"}}`, "Monitoring readings must be a list", "metrics", 400},
		{"wrong flag location", `{"config":{"clear_home_assistant_token":false}}`, "Clear saved Home Assistant token is not supported in this request", "clear_home_assistant_token", 400},
		{"unknown setting", `{"private-secret-value":true}`, "unrecognized setting", "", 400},
		{"syntax", `{"config":{"hub_password":"private-secret-value",}}`, "invalid JSON near character", "", 400},
		{"incomplete", `{"config":{"hub_password":"private-secret-value"`, "incomplete", "", 400},
		{"empty", ``, "empty or incomplete", "", 400},
		{"null", `null`, "must be a JSON object", "", 400},
		{"multiple objects", `{} {"private-secret-value":true}`, "one form object", "", 400},
		{"too large", `{"config":{"hub_password":"` + strings.Repeat("x", 1<<20) + `"}}`, "too large", "", 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/test", strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			var request settingsRequest
			err := decodeRequest(w, r, &request)
			if err == nil {
				t.Fatal("invalid form accepted")
			}
			writeError(w, err)
			var result struct {
				Error  string            `json:"error"`
				Fields map[string]string `json:"fields"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatal("invalid error response")
			}
			if w.Code != tc.status || !strings.Contains(result.Error, tc.message) {
				t.Fatalf("expected %d and %q, got %d %q", tc.status, tc.message, w.Code, result.Error)
			}
			if tc.field != "" && result.Fields[tc.field] == "" {
				t.Fatal("missing field information", result.Fields)
			}
			if strings.Contains(w.Body.String(), "private-secret-value") || strings.Contains(w.Body.String(), "valid Bridge settings") {
				t.Fatal("private value or ambiguous message returned")
			}
		})
	}
}

func TestSemanticValidationIdentifiesTheSetting(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		change      func(*Config)
	}{
		{"Hub URL", "hub_url", func(c *Config) { c.HubURL = "invalid" }},
		{"Hub email", "hub_email", func(c *Config) { c.HubEmail = "" }},
		{"Hub password", "hub_password", func(c *Config) { c.HubPassword = "" }},
		{"poll interval", "poll_interval", func(c *Config) { c.PollInterval = 5 }},
		{"expiry depends on interval", "stale_after", func(c *Config) { c.PollInterval = 300; c.StaleAfter = 180 }},
		{"retention", "history_retention_days", func(c *Config) { c.HistoryRetentionDays = 366 }},
		{"port", "mqtt_port", func(c *Config) { c.MQTTSource = "manual"; c.MQTTHost = "broker"; c.MQTTPort = 70000 }},
		{"port in host", "mqtt_host", func(c *Config) { c.MQTTHost = "broker:1883" }},
		{"certificate", "hub_ca_file", func(c *Config) { c.HubCAFile = "ca.pem" }},
		{"API token", "home_assistant_token", func(c *Config) { c.HomeAssistantURL = "http://ha:8123" }},
		{"profile", "profile", func(c *Config) { c.Profile = "unsupported" }},
		{"filters", "component_filters.containers.include", func(c *Config) {
			c.ComponentFilters = map[string]componentFilter{"containers": {Include: []string{"["}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			tc.change(&c)
			err := c.validate()
			if err == nil {
				t.Fatal("invalid setting accepted")
			}
			w := httptest.NewRecorder()
			writeError(w, invalidSettings(err))
			var result struct {
				Fields map[string]string `json:"fields"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Fields[tc.field] == "" || w.Code != 400 {
				t.Fatal("setting was not identified", w.Body.String())
			}
		})
	}
}

func TestSignInRequestErrorsNameTheCredentialField(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"username":[],"password":"private-secret-value"}`))
	w := httptest.NewRecorder()
	var request struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	err := decodeRequest(w, r, &request)
	if err == nil || !strings.Contains(err.Error(), "Username must be text") || strings.Contains(err.Error(), "private-secret-value") {
		t.Fatal("incorrect credential validation", err)
	}
}
