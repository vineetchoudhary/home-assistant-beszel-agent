package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func standaloneApp(t *testing.T) *application {
	t.Helper()
	t.Setenv("BESZEL_BRIDGE_WEB_MODE", "standalone")
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD", "test-private-password")
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD_FILE", "")
	t.Setenv("BESZEL_BRIDGE_WEB_USERNAME", "admin")
	access, err := loadWebAccess()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	settings, err := loadSettings(dir, filepath.Join(dir, "options.json"))
	if err != nil {
		t.Fatal(err)
	}
	if settings.Config.MQTTSource != "manual" {
		t.Fatal("standalone defaults require Supervisor")
	}
	a := newApplication(context.Background(), dir, settings)
	a.access = access
	return a
}

func authRequest(a *application, method, path, body, csrf string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://bridge"+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrf)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestStandaloneAuthenticationAndSessions(t *testing.T) {
	a := standaloneApp(t)
	for _, path := range []string{"/api/session", "/api/settings", "/api/state", "/api/diagnostics", "/api/maintenance", "/api/test"} {
		if w := authRequest(a, "GET", path, "", "", nil, ""); w.Code != 401 {
			t.Fatalf("unauthenticated access to %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/", "/app.js", "/app.css", "/api/auth", "/health"} {
		if w := authRequest(a, "GET", path, "", "", nil, ""); w.Code != 200 {
			t.Fatalf("sign-in or health unavailable: %s", path)
		}
	}
	login := `{"username":"admin","password":"test-private-password"}`
	for _, tc := range []struct {
		body, csrf, origin string
		status             int
	}{
		{login, "", "", 403}, {login, "login", "https://other.example", 403},
		{`{"username":"admin","password":"incorrect"}`, "login", "", 401},
		{`{"username":"other","password":"test-private-password"}`, "login", "", 401},
	} {
		if w := authRequest(a, "POST", "/api/login", tc.body, tc.csrf, nil, tc.origin); w.Code != tc.status {
			t.Fatalf("invalid login accepted: %d", w.Code)
		}
	}
	w := authRequest(a, "POST", "/api/login", login, "login", nil, "http://bridge")
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatal("sign-in failed", w.Code)
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.MaxAge != 43200 {
		t.Fatal("session cookie lacks protections")
	}
	if w := authRequest(a, "GET", "/api/session", "", "", cookie, ""); w.Code != 200 || !strings.Contains(w.Body.String(), a.csrf) {
		t.Fatal("session cannot access UI")
	}
	a.health.update(func(status *healthStatus) { status.Error = "private-hub-address" })
	if w := authRequest(a, "GET", "/health", "", "", nil, ""); w.Code != 200 || strings.Contains(w.Body.String(), "private-hub-address") {
		t.Fatal("the public liveness route exposed private diagnostics")
	}
	if w := authRequest(a, "GET", "/status", "", "", nil, ""); w.Code != 403 {
		t.Fatal("the standalone status route skipped sign-in", w.Code)
	}
	if w := authRequest(a, "GET", "/status", "", "", cookie, ""); w.Code != 200 {
		t.Fatal("the signed-in client could not read its status", w.Code)
	}
	if w := authRequest(a, "PUT", "/api/settings", `{}`, "wrong", cookie, ""); w.Code != 403 {
		t.Fatal("authenticated mutation skipped CSRF")
	}
	if w := authRequest(a, "POST", "/api/logout", `{}`, "wrong", cookie, ""); w.Code != 403 {
		t.Fatal("logout skipped CSRF")
	}
	if w := authRequest(a, "POST", "/api/logout", `{}`, a.csrf, cookie, "http://bridge"); w.Code != 200 || w.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("logout failed")
	}
	if w := authRequest(a, "GET", "/api/settings", "", "", cookie, ""); w.Code != 401 {
		t.Fatal("logout left an active session")
	}
	w = authRequest(a, "POST", "/api/login", login, "login", nil, "")
	cookie = w.Result().Cookies()[0]
	now := time.Now().Add(webSessionLifetime + time.Second)
	a.access.now = func() time.Time { return now }
	if w := authRequest(a, "GET", "/api/settings", "", "", cookie, ""); w.Code != 401 {
		t.Fatal("expired session accepted")
	}
}

func TestStandaloneLoginRateLimit(t *testing.T) {
	a := standaloneApp(t)
	now := time.Now()
	a.access.now = func() time.Time { return now }
	for range 10 {
		if w := authRequest(a, "POST", "/api/login", `{"username":"admin","password":"wrong"}`, "login", nil, ""); w.Code != 401 {
			t.Fatal("unexpected login response", w.Code)
		}
	}
	login := `{"username":"admin","password":"test-private-password"}`
	if w := authRequest(a, "POST", "/api/login", login, "login", nil, ""); w.Code != 429 {
		t.Fatal("sign-in rate limit missing")
	}
	now = now.Add(time.Minute + time.Second)
	if w := authRequest(a, "POST", "/api/login", login, "login", nil, ""); w.Code != 200 {
		t.Fatal("sign-in limit did not expire")
	}
}

func TestStandaloneBootstrapRequiresCredentials(t *testing.T) {
	t.Setenv("BESZEL_BRIDGE_WEB_MODE", "standalone")
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD_FILE", "")
	for _, password := range []string{"", "short"} {
		t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD", password)
		if _, err := loadWebAccess(); err == nil {
			t.Fatal("standalone started without a usable password")
		}
	}
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD", "")
	file := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(file, []byte("test-private-password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD_FILE", file)
	if _, err := loadWebAccess(); err != nil {
		t.Fatal("password file rejected", err)
	}
	t.Setenv("BESZEL_BRIDGE_WEB_PASSWORD", "test-private-password")
	if _, err := loadWebAccess(); err == nil {
		t.Fatal("ambiguous bootstrap credentials accepted")
	}
	t.Setenv("BESZEL_BRIDGE_WEB_MODE", "invalid")
	if _, err := loadWebAccess(); err == nil {
		t.Fatal("unknown access mode accepted")
	}
	t.Setenv("BESZEL_BRIDGE_WEB_MODE", "ingress")
	if access, err := loadWebAccess(); err != nil || access != nil {
		t.Fatal("app access mode changed")
	}
}

func TestHomeAssistantSettingsTokenPrivacy(t *testing.T) {
	a := standaloneApp(t)
	a.settings.Config = testConfig()
	a.settings.Config.HomeAssistantURL, a.settings.Config.HomeAssistantToken = "http://ha:8123", "private-ha-token"
	data, _ := json.Marshal(a.settingsView())
	if strings.Contains(string(data), "private-ha-token") || !strings.Contains(string(data), `"home_assistant_token_set":true`) {
		t.Fatal("API token exposed or missing marker")
	}
	c := cloneConfig(a.settings.Config)
	c.HomeAssistantToken = ""
	request := settingsRequest{Config: c}
	if a.candidateLocked(request).HomeAssistantToken != "private-ha-token" {
		t.Fatal("blank token did not preserve saved value")
	}
	request.ClearHomeAssistantToken = true
	if a.candidateLocked(request).HomeAssistantToken != "" {
		t.Fatal("explicit token clear ignored")
	}
	for _, address := range []string{"ftp://ha", "http://token@ha", "http://ha?token=secret", "http://ha/../api", "http://ha/api/hassio_ingress/token/"} {
		c.HomeAssistantURL, c.HomeAssistantToken = address, "secret"
		if c.validate() == nil {
			t.Fatal("unsafe Home Assistant URL accepted")
		}
	}
	c.HomeAssistantURL, c.HomeAssistantToken = "http://ha:8123", ""
	if c.validate() == nil {
		t.Fatal("URL without access token accepted")
	}
}
