package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

//go:embed web/*
var webFiles embed.FS

func (a *application) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'")
	if r.URL.Path == "/health" || r.URL.Path == "/status" {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/status" {
			// The loopback exemption serves the `bridge status` command. A proxy
			// in the same network namespace also arrives from loopback, so a
			// forwarded request needs the usual authorization.
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			local := net.ParseIP(host).IsLoopback() && !forwardedRequest(r)
			if !local && !a.statusAuthorized(r) {
				writeError(w, &actionError{403, "request_rejected", "Open the Bridge web interface to view connection status."})
				return
			}
		}
		a.health.serve(w, r)
		return
	}
	if a.access != nil {
		if a.access.serveAuthentication(w, r, a.csrf) {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && !a.access.authenticated(r) {
			writeError(w, &actionError{401, "login_required", "Sign in to Beszel Bridge."})
			return
		}
	} else if !a.trusted(r) {
		http.Error(w, "Open Beszel Bridge through Home Assistant's Open Web UI button.", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/api/auth" {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"mode": "ingress", "authenticated": true})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !a.csrfValid(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, &actionError{403, "request_rejected", "Reload the interface before making changes."})
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		a.api(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" && r.URL.Path != "/app.js" && r.URL.Path != "/app.css" && r.URL.Path != "/InterVariable.woff2" && r.URL.Path != "/favicon.svg" {
		http.NotFound(w, r)
		return
	}
	assets, _ := fs.Sub(webFiles, "web")
	http.FileServer(http.FS(assets)).ServeHTTP(w, r)
}

func forwardedRequest(r *http.Request) bool {
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip"} {
		if r.Header.Get(header) != "" {
			return true
		}
	}
	return false
}

func (a *application) statusAuthorized(r *http.Request) bool {
	if a.access != nil {
		return a.access.authenticated(r)
	}
	return a.trusted(r)
}

func writeJSON(w http.ResponseWriter, value any) {
	// Encode first. A value that cannot be encoded must not become an empty
	// success, which the interface reads as an unreachable Bridge.
	data, err := json.Marshal(value)
	if err != nil {
		writeError(w, errors.New("the Bridge could not prepare this response"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(append(data, '\n'))
}

func writeError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "operation_failed"
	var action *actionError
	if errors.As(err, &action) {
		status, code = action.Status, action.Code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]any{"error": err.Error(), "code": code}
	var form *formError
	if errors.As(err, &form) {
		body["fields"] = form.Fields
	}
	_ = json.NewEncoder(w).Encode(body)
}

func decodeRequest(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return requestDecodeError(err)
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return requestDecodeError(io.EOF)
	}
	if data[0] != '{' {
		return &actionError{400, "invalid_request", "The request must be a JSON object containing the form fields."}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return requestDecodeError(err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return &actionError{400, "invalid_request", "Send one form object at a time, without extra content after it."}
	}
	return nil
}

func (a *application) settingsView() any {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := cloneConfig(a.settings.Config)
	hubPasswordSet, mqttPasswordSet, haTokenSet := c.HubPassword != "", c.MQTTPassword != "", c.HomeAssistantToken != ""
	c.HubPassword, c.MQTTPassword, c.HomeAssistantToken = "", "", ""
	return map[string]any{"revision": a.settings.Revision, "config": c, "hub_password_set": hubPasswordSet, "mqtt_password_set": mqttPasswordSet, "home_assistant_token_set": haTokenSet}
}

func (a *application) api(w http.ResponseWriter, r *http.Request) {
	method := func(expected string) bool {
		if r.Method == expected {
			return true
		}
		w.Header().Set("Allow", expected)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	switch r.URL.Path {
	case "/api/session":
		if !method(http.MethodGet) {
			return
		}
		type selection struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		families := []selection{}
		for family := range metricFamilies {
			families = append(families, selection{family, familyName(family)})
		}
		sort.Slice(families, func(i, j int) bool { return families[i].Name < families[j].Name })
		metrics := []selection{}
		for _, key := range sortedMetricKeys() {
			metrics = append(metrics, selection{key, metricDefinitions[key].Name})
		}
		writeJSON(w, map[string]any{"csrf": a.csrf, "version": version, "profiles": profiles, "families": families, "metrics": metrics})
	case "/api/settings":
		if r.Method == http.MethodGet {
			writeJSON(w, a.settingsView())
			return
		}
		if !method(http.MethodPut) {
			return
		}
		var request settingsRequest
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		if err := a.apply(ctx, request); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, a.settingsView())
	case "/api/state":
		if !method(http.MethodGet) {
			return
		}
		a.mu.Lock()
		c, paused, revision, notice := cloneConfig(a.settings.Config), a.settings.Paused, a.settings.Revision, a.settings.Notice
		a.mu.Unlock()
		validation := c.validate()
		validationText := ""
		if validation != nil {
			validationText = validation.Error()
		}
		a.health.mu.Lock()
		h := a.health.status
		a.health.mu.Unlock()
		writeJSON(w, map[string]any{"configured": validation == nil, "paused": paused, "revision": revision, "notice": notice, "validation_error": validationText, "health": h, "systems": a.monitor.snapshot(h, validation == nil, paused)})
	case "/api/test":
		if !method(http.MethodPost) {
			return
		}
		var request settingsRequest
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		a.mu.Lock()
		if request.Revision != a.settings.Revision {
			a.mu.Unlock()
			writeError(w, &actionError{409, "revision_conflict", "Settings changed in another session. Reload before testing connections."})
			return
		}
		c := a.candidateLocked(request)
		a.mu.Unlock()
		if err := c.validate(); err != nil {
			writeError(w, invalidSettings(err))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		writeJSON(w, testConnections(ctx, c))
	case "/api/maintenance":
		if !method(http.MethodPost) {
			return
		}
		var request struct {
			Revision uint64 `json:"revision"`
			Action   string `json:"action"`
		}
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		if err := a.maintenance(ctx, request.Revision, request.Action); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/diagnostics":
		if !method(http.MethodGet) {
			return
		}
		// Deliberately omit configuration, identifiers, names, values, raw errors
		// and exact timestamps. The download is safe to attach to a public issue.
		a.health.mu.Lock()
		h := a.health.status
		a.health.mu.Unlock()
		a.mu.Lock()
		c, paused := cloneConfig(a.settings.Config), a.settings.Paused
		a.mu.Unlock()
		configured := c.validate() == nil
		counts := map[string]int{}
		systems := a.monitor.snapshot(h, configured, paused)
		for _, system := range systems {
			for _, entity := range system.Entities {
				counts[entity.Code]++
			}
		}
		w.Header().Set("Content-Disposition", `attachment; filename="beszel-bridge-diagnostics.json"`)
		writeJSON(w, map[string]any{"version": version, "configured": configured, "paused": paused, "hub_connected": h.HubConnected, "mqtt_connected": h.MQTTConnected, "visible_systems": len(systems), "degraded_systems": h.DegradedSystems, "inventory_incomplete": h.InventoryIncomplete, "reading_reasons": counts, "profile": profileName(c), "publish_only_changes": c.PublishOnlyChanges, "poll_interval": c.PollInterval})
	default:
		http.NotFound(w, r)
	}
}

type connectionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func testConnections(ctx context.Context, c Config) map[string]connectionResult {
	hubResult, mqttResult := make(chan connectionResult, 1), make(chan connectionResult, 1)
	go func() {
		hub, err := newHub(c)
		if err == nil {
			defer hub.client.CloseIdleConnections()
		}
		var info HubInfo
		var inventory Inventory
		if err == nil {
			info, err = hub.info(ctx)
		}
		if err == nil {
			inventory, err = hub.systems(ctx)
		}
		if err != nil {
			hubResult <- connectionResult{false, err.Error()}
			return
		}
		hubResult <- connectionResult{true, fmt.Sprintf("Hub %s connected. %d systems visible.", info.Version, len(inventory.Systems))}
	}()
	go func() {
		resolved, err := resolveMQTT(ctx, c)
		if err == nil {
			err = testMQTT(resolved)
		}
		if err != nil {
			mqttResult <- connectionResult{false, err.Error()}
			return
		}
		mqttResult <- connectionResult{true, "MQTT broker connected. No test messages were published."}
	}()
	var haResult chan connectionResult
	if c.HomeAssistantURL != "" {
		haResult = make(chan connectionResult, 1)
		go func() {
			// An empty ownership set reads the registry without changing entities.
			_, err := manageConfiguredEntities(ctx, c, map[string]bool{}, false, 0)
			if err != nil {
				haResult <- connectionResult{false, err.Error()}
				return
			}
			haResult <- connectionResult{true, "Home Assistant API connected. No entities were changed."}
		}()
	}
	results := map[string]connectionResult{"hub": <-hubResult, "mqtt": <-mqttResult}
	if haResult != nil {
		results["home_assistant"] = <-haResult
	}
	return results
}

func testMQTT(c Config) error {
	tls, err := tlsConfig(c.MQTTCAFile)
	if err != nil {
		return err
	}
	// Never reuse the running Bridge's client ID or set a retained will during
	// a connection test. Testing must not disconnect or alter the collector.
	options := mqtt.NewClientOptions().AddBroker(brokerAddress(c)).SetClientID(fmt.Sprintf("beszel_test_%d", time.Now().UnixNano())).SetUsername(c.MQTTUsername).SetPassword(c.MQTTPassword).SetTLSConfig(tls).SetConnectTimeout(8 * time.Second).SetAutoReconnect(false).SetConnectRetry(false).SetCleanSession(true)
	client := mqtt.NewClient(options)
	token := client.Connect()
	if !token.WaitTimeout(10 * time.Second) {
		client.Disconnect(0)
		return errors.New("MQTT connection timed out")
	}
	if token.Error() != nil {
		client.Disconnect(0)
		return errors.New("MQTT connection failed. Check the broker address, credentials and TLS settings.")
	}
	client.Disconnect(100)
	return nil
}
