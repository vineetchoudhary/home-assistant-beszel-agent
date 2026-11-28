package main

import (
	"sort"
	"strings"
	"sync"
	"time"
)

type familyIssue struct {
	Family     string `json:"family"`
	Collection string `json:"collection"`
	Code       string `json:"code"`
	Message    string `json:"message"`
}

type entityView struct {
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	Family    string    `json:"family"`
	Component string    `json:"component,omitempty"`
	Unit      string    `json:"unit,omitempty"`
	Value     string    `json:"value,omitempty"`
	Source    time.Time `json:"source_timestamp,omitempty"`
	Expiry    int       `json:"expiry"`
	Available bool      `json:"available"`
	Code      string    `json:"code"`
	Reason    string    `json:"reason"`
	Optional  bool      `json:"optional"`
	Related   string    `json:"related,omitempty"`
}

type systemView struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name"`
	Status     string                 `json:"status"`
	Enabled    bool                   `json:"enabled"`
	Profile    string                 `json:"profile"`
	Sample     time.Time              `json:"sample_timestamp,omitempty"`
	Observed   time.Time              `json:"observed_at,omitempty"`
	Entities   []entityView           `json:"entities"`
	Components []componentDescription `json:"components"`
	Issues     []familyIssue          `json:"issues"`
}

type runtimeMonitor struct {
	mu      sync.RWMutex
	systems map[string]systemView
}

func (m *runtimeMonitor) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.systems = nil
}

func (m *runtimeMonitor) pruneMissing(owned map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, system := range m.systems {
		if system.Status == "missing" && !owned[id] {
			delete(m.systems, id)
		}
	}
}

func profileName(c Config) string {
	if c.Profile != "" {
		return c.Profile
	}
	if len(c.Metrics) > 0 {
		return "custom"
	}
	return "full"
}

func (m *runtimeMonitor) inventory(systems []System, cfg Config, complete bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.systems == nil {
		m.systems = map[string]systemView{}
	}
	present := map[string]bool{}
	for _, system := range systems {
		present[system.ID] = true
		v := m.systems[system.ID]
		v.ID, v.Name, v.Status, v.Enabled, v.Profile = system.ID, system.Name, system.Status, cfg.selected(system.ID), profileName(cfg.forSystem(system.ID))
		if !v.Enabled {
			for i := range v.Entities {
				v.Entities[i].Available, v.Entities[i].Code, v.Entities[i].Reason = false, "system_filtered", "This system is excluded from monitoring."
			}
		}
		m.systems[system.ID] = v
	}
	if complete {
		for id, v := range m.systems {
			if present[id] {
				continue
			}
			v.Status = "missing"
			for i := range v.Entities {
				v.Entities[i].Available, v.Entities[i].Code, v.Entities[i].Reason = false, "system_missing", "This system is no longer in the Hub's complete visible inventory. Discovery is removed after the missing-system grace period."
			}
			m.systems[id] = v
		}
	}
}

func (m *runtimeMonitor) record(system System, legacy map[string]string, source time.Time, sample *Sample, b *telemetry, state *State, publishErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.systems == nil {
		m.systems = map[string]systemView{}
	}
	old := m.systems[system.ID]
	entities := map[string]entityView{}
	discovered := map[string]bool{}
	for _, owned := range state.Topics {
		if owned.System == system.ID {
			discovered[owned.Metric] = true
		}
	}
	for _, entity := range old.Entities {
		// Forget a component once the Hub's complete inventory no longer lists
		// it and its discovery is gone. Recreated containers and replaced disks
		// would otherwise remain as permanent "Not reported" rows.
		_, identity, _ := strings.Cut(entity.Component, ":")
		if identity != "" && !discovered[entity.Key] && !b.components[entity.Component] && b.complete[entity.Family] {
			continue
		}
		entities[entity.Key] = entity
	}
	for _, owned := range state.Topics {
		if owned.System != system.ID {
			continue
		}
		if def, known := metricDefinitions[owned.Metric]; known {
			entities[owned.Metric] = entityView{Key: owned.Metric, Name: def.Name, Family: owned.Metric, Unit: def.Unit, Expiry: b.cfg.StaleAfter}
		}
		if owned.Definition != nil {
			d := owned.Definition
			entities[owned.Metric] = entityView{Key: owned.Metric, Name: d.Name, Family: owned.Family, Component: owned.Component, Unit: d.Unit, Expiry: d.Expiry, Optional: !d.Enabled}
		}
	}
	for key, def := range metricDefinitions {
		_, exists := legacy[key]
		_, known := entities[key]
		if exists || known || key != "temperature" {
			entities[key] = entityView{Key: key, Name: def.Name, Family: key, Unit: def.Unit, Expiry: b.cfg.StaleAfter}
		}
	}
	for _, key := range []string{"system_status", "connectivity"} {
		name := "System status"
		if key == "connectivity" {
			name = "Connectivity"
		}
		entities[key] = entityView{Key: key, Name: name, Family: "diagnostics", Expiry: b.cfg.StaleAfter}
	}
	for _, readings := range []map[string]reading{b.readings, b.observedReadings, b.excludedReadings} {
		for key, r := range readings {
			entities[key] = entityView{Key: key, Name: r.Definition.Name, Family: r.Family, Component: r.Component, Unit: r.Definition.Unit, Expiry: r.Definition.Expiry, Optional: !r.Definition.Enabled}
		}
	}
	for key, v := range entities {
		v.Available, v.Code, v.Reason, v.Value, v.Related = false, "not_reported", "This reading is missing or invalid in the latest Hub response.", "", ""
		if r, ok := b.observedReadings[key]; ok {
			v.Source = r.Source
		}
		if key == "system_status" {
			v.Value, v.Source = system.Status, source
			v.Available = system.Status == "up" || system.Status == "down" || system.Status == "paused" || system.Status == "pending"
			if v.Available {
				v.Code, v.Reason = "available", "The Hub is reporting this system's status."
			}
		} else if key == "connectivity" {
			v.Value, v.Source = system.Status, source
			v.Available = system.Status == "down" || (system.Status == "up" && fresh(source, b.now, b.cfg.StaleAfter))
			if v.Available {
				v.Code, v.Reason = "available", "The Hub is reporting this system's connectivity."
			}
		} else if !b.cfg.enabled(v.Family) && v.Family != "diagnostics" {
			v.Code, v.Reason = "profile_filtered", "This reading is not selected by this system's monitoring profile."
		} else if !b.cfg.originalComponentAllowed(key) || (!b.componentAllowed(v.Family, v.Component) && b.filterDecided(ownedEntity{Family: v.Family, Component: v.Component})) {
			v.Code, v.Reason = "component_filtered", "This component is excluded by an include/exclude rule."
		} else if _, primary, grouped := groupedPrimary(v.Family, v.Component); b.cfg.grouped(v.Family) && grouped && key != primary {
			v.Code, v.Reason, v.Related = "grouped", "This reading is an attribute of the component's status entity.", primary
			r, observed := b.observedReadings[key]
			_, summary := b.readings[primary]
			switch {
			case strings.HasSuffix(key, "_update_age") || strings.HasSuffix(key, "_updated_human"):
				v.Reason = "Grouped mode omits this changing age reading. Use the status entity's last_updated attribute to calculate its age."
			case !observed || !summary:
				v.Code, v.Reason = "not_reported", "This grouped property or its parent status is missing or invalid in the latest Hub response."
			case r.Source.IsZero() || r.Source.After(b.now.Add(30*time.Second)):
				v.Code, v.Reason = "invalid_timestamp", "This grouped property has an invalid source timestamp and is omitted from the status attributes."
			case !r.Snapshot && !fresh(r.Source, b.now, r.Definition.Expiry):
				v.Code, v.Reason = "stale", "This grouped property's source is stale. It is omitted from the status attributes until valid data returns."
			}
		} else {
			r, present := b.readings[key]
			if value, exists := legacy[key]; exists {
				r = reading{Value: value, Source: source, Definition: entityDefinition{Expiry: b.cfg.StaleAfter}}
				present = true
			}
			if present {
				v.Value, v.Source = r.Value, r.Source
				switch {
				case r.Source.IsZero() || r.Source.After(b.now.Add(30*time.Second)):
					v.Code, v.Reason = "invalid_timestamp", "The Hub did not provide a valid source timestamp."
				case !r.Snapshot && (system.Status == "down" || system.Status == "paused" || system.Status == "pending"):
					v.Code, v.Reason = "system_offline", "The Hub reports this system as "+system.Status+"."
				case !r.Snapshot && !fresh(r.Source, b.now, r.Definition.Expiry):
					v.Code, v.Reason = "stale", "The latest source reading is older than its configured freshness limit."
				default:
					v.Available, v.Code, v.Reason = true, "available", "The Hub is providing a valid reading."
				}
			} else if source.IsZero() && sample != nil {
				v.Code, v.Reason = "invalid_timestamp", "The latest sample does not have a valid timestamp."
			} else {
				for _, issue := range b.familyIssues {
					if issue.Family == v.Family || issue.Family == legacyFamilies[v.Family] {
						v.Code, v.Reason = issue.Code, issue.Message
						break
					}
				}
			}
			if publishErr != nil && v.Available {
				v.Available, v.Code, v.Reason = false, "publish_failed", "The reading was received, but MQTT publication failed."
			}
		}
		entities[key] = v
	}
	result := systemView{ID: system.ID, Name: system.Name, Status: system.Status, Enabled: true, Profile: profileName(b.cfg), Sample: source, Observed: b.now, Issues: append([]familyIssue{}, b.familyIssues...)}
	for _, v := range entities {
		result.Entities = append(result.Entities, v)
	}
	sort.Slice(result.Entities, func(i, j int) bool { return result.Entities[i].Name < result.Entities[j].Name })
	for _, component := range b.descriptions {
		if component.Identity != "" {
			component.Aliases = nil
			result.Components = append(result.Components, component)
		}
	}
	sort.Slice(result.Components, func(i, j int) bool {
		return result.Components[i].Family+result.Components[i].Name < result.Components[j].Family+result.Components[j].Name
	})
	m.systems[system.ID] = result
}

func (m *runtimeMonitor) snapshot(h healthStatus, configured, paused bool) []systemView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]systemView, 0, len(m.systems))
	for _, saved := range m.systems {
		v := saved
		v.Entities = append([]entityView{}, saved.Entities...)
		for i := range v.Entities {
			e := &v.Entities[i]
			if !v.Enabled || e.Code == "profile_filtered" || e.Code == "component_filtered" || e.Code == "grouped" {
				continue
			}
			switch {
			case paused:
				e.Available, e.Code, e.Reason = false, "paused", "Monitoring is paused."
			case !configured:
				e.Available, e.Code, e.Reason = false, "setup_required", "Complete the connection setup to start monitoring."
			case !h.MQTTConnected:
				e.Available, e.Code, e.Reason = false, "mqtt_disconnected", "The Bridge is not connected to the MQTT broker."
			case !h.HubConnected:
				e.Available, e.Code, e.Reason = false, "hub_disconnected", "The Bridge cannot currently read the Hub."
			}
		}
		result = append(result, v)
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	return result
}
