package main

import (
	"maps"
	"reflect"
	"sort"
	"time"
)

func (s *State) telemetryDiscovery(c Config, system System, entity ownedEntity) map[string]any {
	d := entity.Definition
	id := s.Namespace + "_" + system.ID + "_" + entity.Metric
	root := s.hostRoot(system.ID) + "/" + entity.Metric
	payload := map[string]any{
		"name": d.Name, "unique_id": id, "default_entity_id": d.Domain + "." + id,
		"state_topic": root, "json_attributes_topic": root + "/attributes", "device": s.device(system),
		"enabled_by_default": c.EnableAllEntities || d.Enabled, "expire_after": d.Expiry,
		"availability":      []map[string]string{{"topic": s.root() + "/availability"}, {"topic": s.root() + "/hub/availability"}, {"topic": root + "/availability"}},
		"availability_mode": "all", "payload_available": "online", "payload_not_available": "offline",
		"origin": map[string]string{"name": "Beszel Bridge", "sw_version": version, "support_url": "https://github.com/vineetchoudhary/home-assistant-beszel-agent"},
	}
	if d.Unit != "" {
		payload["unit_of_measurement"] = d.Unit
	}
	if d.DeviceClass != "" {
		payload["device_class"] = d.DeviceClass
	}
	if d.StateClass != "" && d.Domain == "sensor" {
		payload["state_class"] = d.StateClass
	}
	if d.Diagnostic {
		payload["entity_category"] = "diagnostic"
	}
	if d.Domain == "binary_sensor" {
		payload["payload_on"] = "ON"
		payload["payload_off"] = "OFF"
	}
	return payload
}

func (s *service) publishTelemetry(system System, b *telemetry) error {
	b.descriptions = b.describeComponents(s.state)
	b.excludedReadings = map[string]reading{}
	b.observedReadings = map[string]reading{}
	for key, r := range b.readings {
		b.observedReadings[key] = r
		if !b.componentAllowed(r.Family, r.Component) {
			b.excludedReadings[key] = r
			delete(b.readings, key)
		}
	}
	b.groupReadings()
	if s.state.ComponentMissing == nil {
		s.state.ComponentMissing = map[string]time.Time{}
	}
	var updatedTopics map[string]ownedEntity
	// Persist ownership of the entire new batch before publishing any retained
	// discovery. This avoids both orphan topics and one flash write per sensor.
	for _, r := range b.readings {
		definition := r.Definition
		entity := ownedEntity{System: system.ID, Metric: r.Key, Family: r.Family, Component: r.Component, Definition: &definition}
		topic := s.state.discoveryTopic(definition.Domain, system.ID, r.Key)
		if previous, exists := s.state.Topics[topic]; !exists || !reflect.DeepEqual(previous, entity) {
			if updatedTopics == nil {
				updatedTopics = maps.Clone(s.state.Topics)
			}
			updatedTopics[topic] = entity
		}
	}
	if updatedTopics != nil {
		previous := s.state.Topics
		s.state.Topics = updatedTopics
		if err := s.state.save(s.dir); err != nil {
			s.state.Topics = previous
			return err
		}
	}
	topics := []string{}
	for topic, entity := range s.state.Topics {
		if entity.System == system.ID && entity.Definition != nil {
			topics = append(topics, topic)
		}
	}
	sort.Strings(topics)
	groupedReady := map[string]bool{}
	for _, topic := range topics {
		entity := s.state.Topics[topic]
		if !b.componentAllowed(entity.Family, entity.Component) && b.filterDecided(entity) {
			if err := s.removeEntity(topic); err != nil {
				return err
			}
			continue
		}
		if !s.cfg.enabled(entity.Family) && entity.Family != "diagnostics" {
			continue
		}
		if _, primary, grouped := groupedPrimary(entity.Family, entity.Component); s.cfg.grouped(entity.Family) && grouped && entity.Metric != primary {
			continue
		}
		if err := s.configMessage(topic, s.state.telemetryDiscovery(s.cfg, system, entity), entity); err != nil {
			return err
		}
		root := s.state.hostRoot(system.ID) + "/" + entity.Metric
		r, present := b.readings[entity.Metric]
		available := "offline"
		validTime := !r.Source.IsZero() && !r.Source.After(b.now.Add(30*time.Second))
		validStatus := system.Status == "up" || !(system.Status == "down" || system.Status == "paused" || system.Status == "pending")
		if present && validTime && (r.Snapshot || (validStatus && fresh(r.Source, b.now, r.Definition.Expiry))) {
			if err := s.publishReading(root, r); err != nil {
				return err
			}
			available = "online"
		}
		if err := s.publishAvailability(root, available); err != nil {
			return err
		}
		groupedReady[entity.Metric] = available == "online"
	}
	for _, topic := range topics {
		entity := s.state.Topics[topic]
		_, primary, grouped := groupedPrimary(entity.Family, entity.Component)
		if !s.cfg.grouped(entity.Family) || !grouped || entity.Metric == primary || !groupedReady[primary] || !b.complete[entity.Family] {
			continue
		}
		// Remove only this Bridge's replaced discovery after its summary was
		// successfully published from a complete, fresh inventory.
		if err := s.removeEntity(topic); err != nil {
			return err
		}
	}
	return s.reconcileComponents(system.ID, b)
}

func (s *service) reconcileComponents(system string, b *telemetry) error {
	components := map[string]string{}
	for _, entity := range s.state.Topics {
		if entity.System == system && entity.Component != "" {
			components[entity.Component] = entity.Family
		}
	}
	remove := map[string]bool{}
	for component, family := range components {
		key := system + "/" + component
		if b.components[component] || !b.complete[family] {
			delete(s.state.ComponentMissing, key)
			continue
		}
		since, exists := s.state.ComponentMissing[key]
		if !exists {
			since = b.now
			s.state.ComponentMissing[key] = since
		}
		remove[component] = b.now.Sub(since) >= 5*time.Minute
	}
	for topic, entity := range s.state.Topics {
		if entity.System == system && remove[entity.Component] {
			if err := s.removeEntity(topic); err != nil {
				return err
			}
		}
	}
	for component, removed := range remove {
		if removed {
			delete(s.state.ComponentMissing, system+"/"+component)
		}
	}
	return s.state.save(s.dir)
}
