package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"
)

type application struct {
	mu       sync.Mutex // Serializes settings mutations and collector lifetimes.
	settings managedSettings
	dir      string
	ctx      context.Context
	health   *health
	monitor  *runtimeMonitor
	cancel   context.CancelFunc
	done     chan struct{}
	refresh  chan struct{}
	reload   chan Config
	csrf     string
	peer     string
	access   *webAccess
}

type settingsRequest struct {
	Revision                uint64 `json:"revision"`
	Config                  Config `json:"config"`
	ClearMQTTPassword       bool   `json:"clear_mqtt_password"`
	ClearHomeAssistantToken bool   `json:"clear_home_assistant_token"`
	CleanupPrevious         bool   `json:"cleanup_previous"`
	ForgetPrevious          bool   `json:"forget_previous"`
}

type actionError struct {
	Status int
	Code   string
	Text   string
}

func (e *actionError) Error() string { return e.Text }

func runApplication(ctx context.Context, legacy, dir, address string) error {
	access, err := loadWebAccess()
	if err != nil {
		return err
	}
	settings, err := loadSettings(dir, legacy)
	if err != nil {
		return err
	}
	// Preserve the old one-shot maintenance mode for existing scripts/upgrades.
	if settings.Config.Cleanup {
		c := settings.Config
		cleanupErr := c.validate()
		if cleanupErr == nil {
			cleanupErr = cleanup(ctx, c, dir)
		}
		settings.Config.Cleanup, settings.Paused = false, true
		settings.Revision++
		if cleanupErr != nil {
			settings.Notice = "The previous cleanup could not complete. Monitoring is paused. Review Connections and retry Remove Bridge discovery under Advanced."
		}
		if err := settings.save(dir); err != nil {
			return err
		}
		// Keep the web interface running so the owner can retry or resume.
	}
	a := newApplication(ctx, dir, settings)
	a.access = access
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return errors.New("cannot bind Bridge web interface")
	}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	defer server.Close()
	a.mu.Lock()
	a.startLocked()
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.stopLocked(); a.mu.Unlock() }()
	slog.Info("Bridge web interface ready", "version", version)
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		return nil
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("Bridge web interface stopped unexpectedly")
	}
}

func newApplication(ctx context.Context, dir string, settings managedSettings) *application {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic("cannot initialize web request protection")
	}
	peer := "172.30.32.2"
	// A host-only override supports an isolated ingress proxy in development.
	// It never trusts X-Forwarded-For or a client-supplied Ingress header.
	if override := os.Getenv("BESZEL_BRIDGE_INGRESS_PEER"); net.ParseIP(override) != nil {
		peer = override
	}
	return &application{settings: settings, dir: dir, ctx: ctx, health: &health{status: healthStatus{Alive: true}}, monitor: &runtimeMonitor{}, csrf: hex.EncodeToString(secret), peer: peer}
}

func (a *application) startLocked() {
	c := cloneConfig(a.settings.Config)
	a.health.update(func(h *healthStatus) { *h = healthStatus{Alive: true} })
	if err := c.validate(); err != nil {
		a.health.update(func(h *healthStatus) { h.Error = err.Error() })
		return
	}
	if a.settings.Paused {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel, a.done, a.refresh, a.reload = cancel, make(chan struct{}), make(chan struct{}, 1), make(chan Config, 1)
	done, refresh, reload := a.done, a.refresh, a.reload
	go func() {
		defer close(done)
		if err := runCollector(ctx, c, a.dir, a.health, a.monitor, refresh, reload); err != nil && ctx.Err() == nil {
			a.health.update(func(h *healthStatus) { h.Error = err.Error() })
			slog.Error("Bridge monitoring stopped", "reason", err)
		}
	}()
}

func (a *application) stopLocked() {
	if a.cancel != nil {
		a.cancel()
		<-a.done
		a.cancel, a.done, a.refresh, a.reload = nil, nil, nil, nil
	}
}

func (a *application) collectingLocked() bool {
	if a.done == nil {
		return false
	}
	select {
	case <-a.done:
		return false
	default:
		return true
	}
}

// reconnects reports whether new settings need another Hub client, MQTT
// session or discovery identity. Everything else is read on each poll.
func reconnects(old, next Config) bool {
	return old.HubURL != next.HubURL || old.HubEmail != next.HubEmail || old.HubPassword != next.HubPassword || old.HubCAFile != next.HubCAFile ||
		old.MQTTSource != next.MQTTSource || old.MQTTHost != next.MQTTHost || old.MQTTPort != next.MQTTPort || old.MQTTUsername != next.MQTTUsername ||
		old.MQTTPassword != next.MQTTPassword || old.MQTTTLS != next.MQTTTLS || old.MQTTCAFile != next.MQTTCAFile ||
		old.DiscoveryPrefix != next.DiscoveryPrefix || old.HAStatusTopic != next.HAStatusTopic
}

func (a *application) candidateLocked(request settingsRequest) Config {
	c := cloneConfig(request.Config)
	c.Cleanup = false
	if c.HubPassword == "" {
		c.HubPassword = a.settings.Config.HubPassword
	}
	if c.MQTTPassword == "" && !request.ClearMQTTPassword {
		c.MQTTPassword = a.settings.Config.MQTTPassword
	}
	if c.HomeAssistantToken == "" && !request.ClearHomeAssistantToken {
		c.HomeAssistantToken = a.settings.Config.HomeAssistantToken
	}
	return c
}

func (a *application) apply(ctx context.Context, request settingsRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if request.Revision != a.settings.Revision {
		return &actionError{409, "revision_conflict", "Settings changed in another session. Reload before saving."}
	}
	candidate := a.candidateLocked(request)
	compiled := cloneConfig(candidate)
	if err := compiled.validate(); err != nil {
		return invalidSettings(err)
	}
	if reflect.DeepEqual(candidate, a.settings.Config) {
		return nil
	}
	if previous := cloneConfig(a.settings.Config); a.collectingLocked() && previous.validate() == nil && !reconnects(previous, compiled) {
		// Keep the Hub and MQTT sessions. A restart would mark every entity
		// unavailable and republish all discovery for an unrelated change.
		next := a.settings
		next.Config, next.Revision, next.Notice = candidate, next.Revision+1, ""
		if err := next.save(a.dir); err != nil {
			return err
		}
		a.settings = next
		select {
		case <-a.reload: // Replace settings the collector has not picked up yet.
		default:
		}
		a.reload <- compiled
		return nil
	}
	a.stopLocked()
	// A failed write or connection migration resumes the previous settings.
	defer a.startLocked()
	state, err := loadState(a.dir)
	if err != nil {
		return err
	}
	old := a.settings.Config
	identityChanged := old.HubURL != candidate.HubURL || old.DiscoveryPrefix != candidate.DiscoveryPrefix || old.MQTTSource != candidate.MQTTSource || old.MQTTHost != candidate.MQTTHost || old.MQTTPort != candidate.MQTTPort || old.MQTTTLS != candidate.MQTTTLS
	if identityChanged && state.Namespace != "" && len(state.Topics) == 0 {
		// Failed first-time setups can have an identity without any discovery.
		// They can move to a working broker without reaching the failed one.
		if err := state.removeManifest(a.dir); err != nil {
			return err
		}
	} else if identityChanged && state.Namespace != "" {
		// A different address can still be the same Hub and broker. Verify that
		// before requiring discovery cleanup, without changing the manifest.
		verification, sameHub := errors.New("connection identity could not be verified"), false
		if hub, hubErr := newHub(compiled); hubErr == nil {
			defer hub.client.CloseIdleConnections()
			if info, infoErr := hub.info(ctx); infoErr == nil {
				sameHub = state.initialize(info, compiled.DiscoveryPrefix, state.Broker) == nil
				if mqtt, mqttErr := resolveMQTT(ctx, compiled); mqttErr == nil {
					verification = state.initialize(info, compiled.DiscoveryPrefix, brokerAddress(mqtt))
				}
			}
		}
		switch {
		case verification == nil:
		case request.ForgetPrevious:
			// The collector moves an unchanged Hub's discovery to the new broker
			// and keeps its identities. Another Hub starts its own manifest.
			if !sameHub {
				if err := state.removeManifest(a.dir); err != nil {
					return err
				}
			}
		case !request.CleanupPrevious:
			return &actionError{409, "cleanup_required", "This connection may use a different Hub, MQTT broker or discovery prefix. Remove this Bridge's discovery from the previous broker before applying it. Recorded history is kept."}
		default:
			previous := cloneConfig(old)
			if err := previous.validate(); err != nil {
				return errors.New("the previous connection settings must be corrected before cleanup")
			}
			err := cleanup(ctx, previous, a.dir)
			var unavailable *brokerUnavailable
			if errors.As(err, &unavailable) {
				advice := "Continue only if Home Assistant no longer uses that broker."
				if sameHub {
					// The same discovery is published again, so nothing is orphaned.
					advice = "You can continue if that broker is gone or has a new address. Entities keep their IDs."
				}
				return &actionError{409, "previous_broker_unavailable", "The previous MQTT broker address could not be reached, so this Bridge's discovery was not removed there (" + strings.TrimSuffix(err.Error(), ".") + "). " + advice + " Recorded history is kept."}
			}
			if err != nil {
				return err
			}
		}
	}
	next := a.settings
	next.Config, next.Revision = candidate, next.Revision+1
	next.Notice = ""
	if err := next.save(a.dir); err != nil {
		return err
	}
	if identityChanged {
		a.monitor.clear()
	}
	a.settings = next
	return nil
}

func (a *application) maintenance(ctx context.Context, revision uint64, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if revision != a.settings.Revision {
		return &actionError{409, "revision_conflict", "Settings changed in another session. Reload before continuing."}
	}
	if action == "refresh" {
		if a.settings.Paused {
			return &actionError{409, "paused", "Monitoring is paused. Resume it before refreshing readings."}
		}
		if a.done != nil {
			select {
			case <-a.done:
				a.stopLocked()
				a.startLocked()
				return nil
			default:
			}
		}
		if a.refresh != nil {
			select {
			case a.refresh <- struct{}{}:
			default:
			}
		}
		return nil
	}
	if action != "pause" && action != "resume" && action != "cleanup" {
		return &actionError{400, "invalid_action", "Unsupported maintenance action."}
	}
	c := cloneConfig(a.settings.Config)
	if action != "pause" {
		if err := c.validate(); err != nil {
			return invalidSettings(err)
		}
	}
	a.stopLocked()
	defer a.startLocked()
	next := a.settings
	next.Paused, next.Revision = action != "resume", next.Revision+1
	// Persist paused state before destructive cleanup, so a power loss cannot
	// cause the collector to recreate the discovery the user just removed.
	if err := next.save(a.dir); err != nil {
		return err
	}
	a.settings = next
	if action == "cleanup" {
		state, err := loadState(a.dir)
		if err != nil {
			return err
		}
		if state.Namespace != "" {
			return cleanup(ctx, c, a.dir)
		}
	}
	return nil
}

func (a *application) trusted(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host) != nil && net.ParseIP(host).Equal(net.ParseIP(a.peer))
}

func (a *application) csrfValid(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(a.csrf)) == 1
}
