package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type healthStatus struct {
	Alive               bool   `json:"alive"`
	HubConnected        bool   `json:"hub_connected"`
	MQTTConnected       bool   `json:"mqtt_connected"`
	Systems             int    `json:"systems"`
	LastSync            string `json:"last_sync,omitempty"`
	Error               string `json:"error,omitempty"`
	DegradedSystems     int    `json:"degraded_systems,omitempty"`
	InventoryIncomplete bool   `json:"inventory_incomplete,omitempty"`
}
type health struct {
	mu     sync.Mutex
	status healthStatus
}

func (h *health) update(f func(*healthStatus)) { h.mu.Lock(); defer h.mu.Unlock(); f(&h.status) }
func (h *health) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.URL.Path == "/health" {
		writeJSON(w, map[string]bool{"alive": h.status.Alive})
		return
	}
	writeJSON(w, h.status)
}

type service struct {
	cfg                 Config
	dir                 string
	hub                 *Hub
	state               *State
	pub                 publisher
	health              *health
	now                 func() time.Time
	published           map[string]string
	messages            map[string]publishedMessage
	warnings            map[string]string
	collections         map[string]collectionResult
	entityEnableWarning string
	entityEnablePasses  int
	entityEnabledAt     time.Time
	historyPurgeWarning string
	monitor             *runtimeMonitor
}

func (s *service) diagnostics(info HubInfo) error {
	device := map[string]any{"identifiers": []string{s.state.Namespace}, "name": "Beszel Bridge", "manufacturer": "Beszel", "model": "Home Assistant MQTT bridge", "sw_version": version}
	for _, key := range []string{"bridge_connected", "hub_connected", "last_sync", "hub_version", "monitored_systems", "degraded_systems", "inventory_incomplete"} {
		domain := "sensor"
		name := map[string]string{"bridge_connected": "Bridge connected", "hub_connected": "Hub connected", "last_sync": "Last successful sync", "hub_version": "Hub version", "monitored_systems": "Monitored systems", "degraded_systems": "Degraded systems", "inventory_incomplete": "Inventory incomplete"}[key]
		stateTopic := s.state.root() + "/" + key
		if key == "bridge_connected" {
			domain = "binary_sensor"
			stateTopic = s.state.root() + "/availability"
		}
		if key == "hub_connected" {
			domain = "binary_sensor"
			stateTopic = s.state.root() + "/hub/availability"
		}
		if key == "inventory_incomplete" {
			domain = "binary_sensor"
		}
		topic := s.state.discoveryTopic(domain, "bridge", key)
		payload := map[string]any{"name": name, "unique_id": s.state.Namespace + "_bridge_" + key, "default_entity_id": domain + "." + s.state.Namespace + "_bridge_" + key,
			"device": device, "entity_category": "diagnostic", "state_topic": stateTopic}
		if domain == "binary_sensor" {
			payload["device_class"] = "connectivity"
			payload["payload_on"] = "online"
			payload["payload_off"] = "offline"
		}
		if key == "inventory_incomplete" {
			payload["device_class"] = "problem"
			payload["payload_on"] = "ON"
			payload["payload_off"] = "OFF"
		}
		if key == "monitored_systems" || key == "degraded_systems" {
			payload["state_class"] = "measurement"
		}
		if key != "bridge_connected" {
			payload["availability_topic"] = s.state.root() + "/availability"
		}
		if key == "last_sync" {
			payload["device_class"] = "timestamp"
		}
		if err := s.configMessage(topic, payload, ownedEntity{Metric: key}); err != nil {
			return err
		}
	}
	return s.publishValue(s.state.root()+"/hub_version", info.Version, 0)
}

func (s *service) configMessage(topic string, payload any, entity ownedEntity) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if s.published[topic] == string(data) {
		return nil
	}
	if _, ok := s.state.Topics[topic]; !ok {
		s.state.Topics[topic] = entity
		if err = s.state.save(s.dir); err != nil {
			delete(s.state.Topics, topic)
			return err
		}
	}
	if err = s.pub.publish(topic, data, true); err != nil {
		return err
	}
	s.published[topic] = string(data)
	// Home Assistant registers new or changed discovery asynchronously.
	s.entityEnablePasses = entityEnablePassesAfterChange
	if entity.System != "" {
		// Discovery updates may reload the MQTT entity. Follow them with a full
		// current snapshot even if the reading has not changed.
		root := s.state.hostRoot(entity.System) + "/" + entity.Metric
		delete(s.messages, root)
		delete(s.messages, root+"/attributes")
		delete(s.messages, root+"/availability")
	}
	return nil
}

func (s *service) sync(ctx context.Context) error {
	info, err := s.hub.info(ctx)
	if err != nil {
		return err
	}
	if err = s.state.initialize(info, s.cfg.DiscoveryPrefix, s.state.Broker); err != nil {
		return err
	}
	inventory, err := s.hub.systems(ctx)
	if err != nil {
		return err
	}
	if s.monitor != nil {
		s.monitor.inventory(inventory.Systems, s.cfg, inventory.Complete)
	}
	if err = s.diagnostics(info); err != nil {
		return err
	}
	present := map[string]bool{}
	count, degraded := 0, 0
	var clock *clockError
	now := s.now()
	for _, system := range inventory.Systems {
		if err = ctx.Err(); err != nil {
			return err
		}
		present[system.ID] = true
		if !s.cfg.selected(system.ID) {
			continue
		}
		count++
		err = s.syncSystem(ctx, system)
		var dataErr *readingError
		if err != nil && !errors.As(err, &dataErr) {
			return err
		}
		if dataErr != nil {
			degraded++
			errors.As(dataErr.error, &clock)
		}
		s.noteIssue(system.ID, err)
	}
	var inventoryErr error
	if !inventory.Complete {
		inventoryErr = errors.New(strings.Join(inventory.Issues, "\n"))
	}
	s.noteIssue("inventory", inventoryErr)
	if err = s.reconcile(present, now, inventory.Complete); err != nil {
		return err
	}
	if err = s.publishMessage(s.state.root()+"/hub/availability", "online", true, 0, false); err != nil {
		return err
	}
	if err = s.publishValue(s.state.root()+"/last_sync", now.UTC().Format(time.RFC3339), 0); err != nil {
		return err
	}
	for key, value := range map[string]any{"monitored_systems": count, "degraded_systems": degraded, "inventory_incomplete": map[bool]string{true: "ON", false: "OFF"}[!inventory.Complete]} {
		if err = s.publishValue(s.state.root()+"/"+key, fmt.Sprint(value), 0); err != nil {
			return err
		}
	}
	s.health.mu.Lock()
	announce := s.health.status.LastSync == "" || !s.health.status.HubConnected || s.health.status.Systems != count || s.health.status.DegradedSystems != degraded
	s.health.mu.Unlock()
	if announce {
		slog.Info("Bridge synchronized", "systems", count, "hub_version", info.Version)
	}
	s.health.update(func(h *healthStatus) {
		h.HubConnected = true
		h.MQTTConnected = true
		h.Systems = count
		h.LastSync = now.UTC().Format(time.RFC3339)
		h.DegradedSystems = degraded
		h.InventoryIncomplete = !inventory.Complete
		h.Error = ""
		if degraded > 0 {
			h.Error = fmt.Sprintf("%d systems have unavailable or invalid readings", degraded)
		}
		if clock != nil {
			h.Error += ": " + clock.Error()
		}
		if !inventory.Complete {
			h.Error = strings.TrimSpace(h.Error + " incomplete Hub inventory")
		}
	})
	for id := range s.warnings {
		if id != "inventory" && !present[id] && inventory.Complete {
			delete(s.warnings, id)
		}
	}
	s.enableEntities(ctx)
	s.applyHistoryRetention(ctx)
	return nil
}

type readingError struct{ error }

// Only log a changed issue set or a recovery, without API bodies or raw values.
func (s *service) noteIssue(scope string, err error) {
	if s.warnings == nil {
		s.warnings = map[string]string{}
	}
	if err == nil {
		if _, exists := s.warnings[scope]; exists {
			delete(s.warnings, scope)
			slog.Info("Hub data recovered", "scope", scope)
		}
		return
	}
	unique := map[string]bool{}
	for _, issue := range strings.Split(err.Error(), "\n") {
		unique[issue] = true
	}
	issues := make([]string, 0, len(unique))
	for issue := range unique {
		issues = append(issues, issue)
	}
	sort.Strings(issues)
	message := strings.Join(issues, "; ")
	if s.warnings[scope] != message {
		s.warnings[scope] = message
		slog.Warn("Some Hub data is unavailable", "scope", scope, "reason", message)
	}
}

func (s *service) syncSystem(ctx context.Context, system System) error {
	globalConfig := s.cfg
	s.cfg = globalConfig.forSystem(system.ID)
	defer func() { s.cfg = globalConfig }()
	for _, key := range []string{"system_status", "connectivity"} {
		domain := "sensor"
		if key == "connectivity" {
			domain = "binary_sensor"
		}
		if err := s.configMessage(s.state.discoveryTopic(domain, system.ID, key), s.state.discovery(s.cfg, system, key), ownedEntity{System: system.ID, Metric: key}); err != nil {
			return err
		}
	}
	var issues []error
	for _, issue := range system.Issues {
		issues = append(issues, errors.New(issue))
	}
	validStatus := system.Status == "up" || system.Status == "down" || system.Status == "paused" || system.Status == "pending"
	statusAvailability := "offline"
	if validStatus {
		if err := s.publishValue(s.state.hostRoot(system.ID)+"/system_status", system.Status, s.cfg.StaleAfter); err != nil {
			return err
		}
		statusAvailability = "online"
	} else {
		issues = append(issues, errors.New("missing or unsupported system status"))
	}
	if err := s.publishAvailability(s.state.hostRoot(system.ID)+"/system_status", statusAvailability); err != nil {
		return err
	}
	sample, err := s.hub.latestSample(ctx, system.ID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		issues = append(issues, err)
	}
	values, created, valueErr := metricValues(system, sample)
	if valueErr != nil {
		issues = append(issues, valueErr)
	}
	if clock := clockDifference(created, s.now(), s.hub.clockAhead(), s.cfg.StaleAfter); clock != nil {
		issues = append(issues, clock)
	}
	isFresh := (system.Status == "up" || !validStatus) && fresh(created, s.now(), s.cfg.StaleAfter)
	connection := ""
	if system.Status == "up" && isFresh {
		connection = "ON"
	} else if system.Status == "down" {
		connection = "OFF"
	}
	connectivityAvailability := "offline"
	if connection != "" {
		if err = s.publishValue(s.state.hostRoot(system.ID)+"/connectivity", connection, s.cfg.StaleAfter); err != nil {
			return err
		}
		connectivityAvailability = "online"
	}
	if err = s.publishAvailability(s.state.hostRoot(system.ID)+"/connectivity", connectivityAvailability); err != nil {
		return err
	}
	for _, key := range sortedMetricKeys() {
		if !s.cfg.enabled(key) {
			continue
		}
		value, exists := values[key]
		topic := s.state.discoveryTopic("sensor", system.ID, key)
		if !s.cfg.originalComponentAllowed(key) {
			if _, known := s.state.Topics[topic]; known {
				if err = s.dropEntity(topic); err != nil {
					return err
				}
			}
			continue
		}
		// Optional readings are discovered only after actual capability evidence.
		_, known := s.state.Topics[topic]
		if !exists && !known {
			continue
		}
		if err = s.configMessage(topic, s.state.discovery(s.cfg, system, key), ownedEntity{System: system.ID, Metric: key}); err != nil {
			return err
		}
		available := "offline"
		if exists && isFresh {
			if err = s.publishValue(s.state.hostRoot(system.ID)+"/"+key, value, s.cfg.StaleAfter); err != nil {
				return err
			}
			available = "online"
		}
		if err = s.publishAvailability(s.state.hostRoot(system.ID)+"/"+key, available); err != nil {
			return err
		}
	}
	expanded := s.expandedTelemetry(ctx, system, sample)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	err = s.publishTelemetry(system, expanded)
	if s.monitor != nil {
		s.monitor.record(system, values, created, sample, expanded, s.state, err)
	}
	if err != nil {
		return err
	}
	issues = append(issues, expanded.issues...)
	if issue := errors.Join(issues...); issue != nil {
		return &readingError{issue}
	}
	return nil
}

func (s *service) reconcile(present map[string]bool, now time.Time, complete bool) error {
	for topic, entity := range s.state.Topics {
		if entity.System == "" {
			continue
		}
		selector := entity.Metric
		config := s.cfg.forSystem(entity.System)
		if entity.Family != "" {
			selector = entity.Family
		}
		remove := !s.cfg.selected(entity.System) || !config.originalComponentAllowed(entity.Metric) || (entity.Metric != "system_status" && entity.Metric != "connectivity" && selector != "diagnostics" && !config.enabled(selector))
		if present[entity.System] {
			delete(s.state.MissingSince, entity.System)
		} else {
			since, ok := s.state.MissingSince[entity.System]
			if !complete {
				delete(s.state.MissingSince, entity.System)
			} else {
				if !ok {
					since = now
					s.state.MissingSince[entity.System] = now
				}
				remove = remove || now.Sub(since) >= 5*time.Minute
			}
			if err := s.publishAvailability(s.state.hostRoot(entity.System)+"/"+entity.Metric, "offline"); err != nil {
				return err
			}
		}
		if remove {
			if err := s.dropEntity(topic); err != nil {
				return err
			}
		}
	}
	remaining := map[string]bool{}
	for _, entity := range s.state.Topics {
		if entity.System != "" {
			remaining[entity.System] = true
		}
	}
	for key := range s.state.ComponentMissing {
		system, _, _ := strings.Cut(key, "/")
		if !remaining[system] {
			delete(s.state.ComponentMissing, key)
		}
	}
	for key := range s.collections {
		system, _, _ := strings.Cut(key, ":")
		if !s.cfg.selected(system) || (!present[system] && !remaining[system]) {
			delete(s.collections, key)
		}
	}
	for id := range s.state.MissingSince {
		if !remaining[id] {
			delete(s.state.MissingSince, id)
		}
	}
	for key, owner := range s.state.Containers {
		if system, _, _ := strings.Cut(key, "/"); complete && !present[system] {
			s.state.missContainer(key, owner, remaining[system], now)
		}
	}
	if err := s.state.save(s.dir); err != nil {
		return err
	}
	if s.monitor != nil && complete {
		s.monitor.pruneMissing(remaining)
	}
	return nil
}

// A broker that stays unreachable this long may have new Supervisor settings.
var mqttResolveAfter = time.Minute

func brokerSettingsChanged(a, b Config) bool {
	return brokerAddress(a) != brokerAddress(b) || a.MQTTUsername != b.MQTTUsername || a.MQTTPassword != b.MQTTPassword
}

// runCollector polls the Hub and publishes to MQTT until ctx ends. Settings
// that need no new Hub or MQTT connection arrive on reload and apply between
// polls, so saving them never takes entities offline.
func runCollector(ctx context.Context, c Config, dir string, h *health, monitor *runtimeMonitor, refresh <-chan struct{}, reload <-chan Config) error {
	var hub *Hub
	var state *State
	backoff := 5 * time.Second
	for {
		// A CA file that is not mounted yet can be corrected while running.
		// Returning here would leave a live app that never collects again.
		var err error
		if hub, err = newHub(c); err == nil {
			state, err = loadState(dir)
		}
		if err == nil {
			break
		}
		h.update(func(status *healthStatus) { status.Error = err.Error() })
		slog.Warn("Bridge setup is waiting", "reason", err)
		if !retryPause(ctx, backoff, refresh, reload, &c) {
			return nil
		}
		backoff = min(5*time.Minute, backoff*2)
	}
	defer hub.client.CloseIdleConnections()
	slog.Info("Starting Beszel Bridge", "version", version)
	backoff = 5 * time.Second
	for ctx.Err() == nil {
		info, attemptErr := hub.info(ctx)
		h.update(func(status *healthStatus) { status.HubConnected = attemptErr == nil })
		var mqttConfig Config
		if attemptErr == nil {
			mqttConfig, attemptErr = resolveMQTT(ctx, c)
		}
		if attemptErr == nil {
			state.followBroker(brokerAddress(mqttConfig))
			attemptErr = state.initialize(info, c.DiscoveryPrefix, brokerAddress(mqttConfig))
		}
		if attemptErr == nil {
			attemptErr = state.save(dir)
		}
		if attemptErr != nil {
			h.update(func(status *healthStatus) { status.Error = attemptErr.Error() })
			slog.Warn("Bridge setup is waiting", "reason", attemptErr)
			if !retryPause(ctx, backoff, refresh, reload, &c) {
				break
			}
			backoff = min(5*time.Minute, backoff*2)
			continue
		}
		events := make(chan bool, 1)
		client, attemptErr := connectMQTT(mqttConfig, state, events)
		if attemptErr != nil {
			h.update(func(status *healthStatus) { status.Error = attemptErr.Error() })
			slog.Warn("Bridge setup is waiting", "reason", attemptErr)
			if !retryPause(ctx, backoff, refresh, reload, &c) {
				break
			}
			backoff = min(5*time.Minute, backoff*2)
			continue
		}
		backoff = 5 * time.Second
		pub := mqttPublisher{client: client}
		s := &service{cfg: c, dir: dir, hub: hub, state: state, pub: pub, health: h, now: time.Now, published: map[string]string{}, monitor: monitor}
		ticker := time.NewTicker(time.Duration(c.PollInterval) * time.Second)
		var disconnected time.Time
		loop := true
		for loop {
			select {
			case <-ctx.Done():
				loop = false
			case next := <-reload:
				if next.PollInterval != c.PollInterval {
					ticker.Reset(time.Duration(next.PollInterval) * time.Second)
				}
				c, s.cfg = next, next
				s.entityEnablePasses = entityEnablePassesAfterChange
				if client.IsConnectionOpen() {
					s.poll(ctx)
				}
			case <-refresh:
				if client.IsConnectionOpen() {
					s.resetPublicationCache()
					s.poll(ctx)
				}
			case <-events:
				// Events coalesce while a sync is running. Read the current
				// connection so an older disconnect cannot hide a reconnect.
				online := client.IsConnectionOpen()
				h.update(func(status *healthStatus) { status.MQTTConnected = online })
				if !online {
					if disconnected.IsZero() {
						disconnected = time.Now()
					}
					continue
				}
				disconnected = time.Time{}
				s.resetPublicationCache()
				_ = s.publishMessage(state.root()+"/hub/availability", "offline", true, 0, false)
				_ = s.publishMessage(state.root()+"/availability", "online", true, 0, false)
				s.poll(ctx)
			case <-ticker.C:
				if client.IsConnectionOpen() {
					disconnected = time.Time{}
					h.update(func(status *healthStatus) { status.MQTTConnected = true })
					_ = s.publishMessage(state.root()+"/availability", "online", true, 0, false)
					s.poll(ctx)
					continue
				}
				if disconnected.IsZero() {
					disconnected = time.Now()
				}
				if c.MQTTSource != "supervisor" || time.Since(disconnected) < mqttResolveAfter {
					continue
				}
				// The client keeps retrying the settings it started with. A
				// replaced broker app or rotated credentials need a new client.
				disconnected = time.Now()
				if latest, err := resolveMQTT(ctx, c); err == nil && brokerSettingsChanged(latest, mqttConfig) {
					slog.Info("Supervisor MQTT settings changed; reconnecting")
					loop = false
				}
			}
		}
		ticker.Stop()
		_ = pub.publish(state.root()+"/availability", "offline", true)
		client.Disconnect(250)
	}
	return nil
}
func (s *service) poll(ctx context.Context) {
	if err := s.sync(ctx); err != nil {
		// Failed inventories cannot count toward automatic discovery removal.
		if len(s.state.MissingSince) > 0 {
			s.state.MissingSince = map[string]time.Time{}
			if saveErr := s.state.save(s.dir); saveErr != nil {
				slog.Warn("Cannot reset inventory removal grace", "reason", saveErr)
			}
		}
		if len(s.state.ComponentMissing) > 0 {
			s.state.ComponentMissing = map[string]time.Time{}
			if saveErr := s.state.save(s.dir); saveErr != nil {
				slog.Warn("Cannot reset component removal grace", "reason", saveErr)
			}
		}
		// Recovery must republish current data even when its values match those
		// observed before the outage. Cached readings are never replayed.
		s.invalidateReadings()
		_ = s.publishMessage(s.state.root()+"/hub/availability", "offline", true, 0, false)
		s.health.update(func(h *healthStatus) { h.HubConnected = false; h.Error = err.Error() })
		if ctx.Err() == nil {
			slog.Warn("Bridge sync is waiting", "reason", err)
		}
	}
}

// retryPause waits before another setup attempt. A manual refresh or newly
// saved settings end the wait early. The settings replace *c.
func retryPause(ctx context.Context, duration time.Duration, refresh <-chan struct{}, reload <-chan Config, c *Config) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-refresh:
		return ctx.Err() == nil
	case next := <-reload:
		*c = next
		return ctx.Err() == nil
	}
}

// brokerUnavailable marks a cleanup that never reached its MQTT broker.
type brokerUnavailable struct{ error }

func cleanup(ctx context.Context, c Config, dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	if state.Namespace == "" {
		return errors.New("no Bridge discovery manifest exists")
	}
	if len(state.Topics) == 0 {
		return state.removeManifest(dir)
	}
	mqttConfig, err := resolveMQTT(ctx, c)
	if err != nil {
		return &brokerUnavailable{err}
	}
	// The manifest may name a broker that Supervisor has since replaced. Clearing
	// this Bridge's own topics on the configured broker is safe in any case.
	client, err := connectMQTT(mqttConfig, state, make(chan bool, 1))
	if err != nil {
		return &brokerUnavailable{err}
	}
	defer client.Disconnect(250)
	pub := mqttPublisher{client: client}
	if err = pub.publish(state.root()+"/availability", "offline", true); err != nil {
		return err
	}
	if err = state.clearEntities(ctx, pub, dir); err != nil {
		return err
	}
	for _, topic := range []string{state.root() + "/availability", state.root() + "/hub/availability"} {
		if err = pub.publish(topic, "", true); err != nil {
			return err
		}
	}
	if err = state.removeManifest(dir); err != nil {
		return err
	}
	slog.Info("Removed this Bridge's discovery; next start will establish its Hub identity")
	return nil
}
