package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
)

type componentFilter struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

type systemRule struct {
	Enabled            *bool                      `json:"enabled,omitempty"`
	Profile            string                     `json:"profile,omitempty"`
	Metrics            []string                   `json:"metrics,omitempty"`
	Grouping           map[string]bool            `json:"grouping,omitempty"`
	ComponentFilters   map[string]componentFilter `json:"component_filters,omitempty"`
	ExcludedComponents []string                   `json:"excluded_components,omitempty"`
}

type profileDefinition struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Metrics     []string `json:"metrics"`
}

var essentialMetrics = []string{"cpu_usage", "memory", "filesystems", "network_receive", "network_transmit", "uptime", "uptime_human", "last_sample"}

var profiles = []profileDefinition{
	{"essentials", "Essentials", "CPU usage, memory, storage, traffic and uptime.", essentialMetrics},
	{"storage", "Storage", "Essential readings plus disk I/O, SMART, swap and storage pools.", append(append([]string{}, essentialMetrics...), "disk_io", "smart", "storage_pools", "swap")},
	{"network", "Network", "Essential readings plus interfaces, traffic totals, Wi-Fi and network monitors.", append(append([]string{}, essentialMetrics...), "network", "network_monitors", "wifi")},
	{"full", "Full monitoring", "Every supported metric family. Optional Home Assistant entities keep their enable settings.", []string{}},
	{"custom", "Custom", "Choose exactly which metric families and original readings to publish.", []string{}},
}

var familyLabels = map[string]string{
	"cpu": "CPU", "memory": "Memory", "swap": "Swap", "filesystems": "Filesystems", "disk_io": "Disk I/O", "network": "Network interfaces",
	"temperatures": "Temperatures", "fans": "Fans", "gpus": "GPUs", "batteries": "Batteries", "wifi": "Wi-Fi", "smart": "SMART disks",
	"smart_attributes": "SMART attributes", "containers": "Containers", "services": "System services", "storage_pools": "Storage pools",
	"network_monitors": "Network monitors", "package_updates": "Package updates", "alerts": "Alerts", "system_info": "System information", "uptime_human": "Readable uptime",
}

func knownProfile(id string) bool {
	if id == "" {
		return true
	}
	for _, p := range profiles {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (c Config) metricSelection() []string {
	if c.Profile == "" || c.Profile == "custom" {
		return c.Metrics
	}
	for _, p := range profiles {
		if p.ID == c.Profile {
			return p.Metrics
		}
	}
	return c.Metrics
}

func groupFamily(family string) string {
	if family == "smart_attributes" {
		return "smart"
	}
	return family
}

func (c Config) grouped(family string) bool {
	family = groupFamily(family)
	if family != "smart" && family != "containers" && family != "services" {
		return false
	}
	if enabled, present := c.Grouping[family]; present {
		return enabled
	}
	return c.GroupEntities
}

func (c Config) forSystem(id string) Config {
	rule, ok := c.SystemRules[id]
	c.excludedComponents = rule.ExcludedComponents
	if !ok {
		return c
	}
	if rule.Profile != "" {
		c.Profile, c.Metrics = rule.Profile, rule.Metrics
	}
	if rule.Grouping != nil {
		grouping := map[string]bool{"smart": c.grouped("smart"), "containers": c.grouped("containers"), "services": c.grouped("services")}
		for family, enabled := range rule.Grouping {
			grouping[family] = enabled
		}
		c.Grouping = grouping
	}
	if rule.ComponentFilters != nil {
		filters := make(map[string]componentFilter, len(c.ComponentFilters)+len(rule.ComponentFilters))
		for family, filter := range c.ComponentFilters {
			filters[family] = filter
		}
		for family, filter := range rule.ComponentFilters {
			filters[family] = filter
		}
		c.ComponentFilters = filters
	}
	return c
}

func validateGrouping(grouping map[string]bool) error {
	for family := range grouping {
		if family != "smart" && family != "containers" && family != "services" {
			return errors.New("grouping supports SMART disks, containers and services")
		}
	}
	return nil
}

func validateComponentFilters(filters map[string]componentFilter) error {
	for family, filter := range filters {
		if !metricFamilies[family] || family == "smart_attributes" || family == "memory" || family == "swap" || family == "uptime_human" || family == "system_info" || family == "package_updates" || family == "alerts" {
			return invalidSetting("component_filters", "Choose a component family such as filesystems, network, SMART disks, containers or services.")
		}
		if len(filter.Include)+len(filter.Exclude) > 128 {
			return invalidSetting("component_filters."+family, "Use at most 128 include/exclude patterns per metric family.")
		}
		for side, patterns := range map[string][]string{"include": filter.Include, "exclude": filter.Exclude} {
			for index, pattern := range patterns {
				field := "component_filters." + family + "." + side
				if pattern == "" || len(pattern) > 1024 || strings.ContainsRune(pattern, '\x00') {
					return invalidSetting(field, fmt.Sprintf("%s %s filter on line %d must contain 1–1024 characters.", familyName(family), side, index+1))
				}
				if _, err := path.Match(pattern, ""); err != nil {
					return invalidSetting(field, fmt.Sprintf("%s %s filter on line %d is invalid. Use literal names, * or ?.", familyName(family), side, index+1))
				}
			}
		}
	}
	return nil
}

func (c Config) validateSelections() error {
	if !knownProfile(c.Profile) {
		return invalidSetting("profile", "Choose a supported monitoring profile.")
	}
	if err := validateGrouping(c.Grouping); err != nil {
		return invalidSetting("grouping", err.Error())
	}
	if err := validateComponentFilters(c.ComponentFilters); err != nil {
		return err
	}
	if len(c.SystemRules) > 4096 {
		return invalidSetting("system_rules", "Use at most 4096 system-specific rules.")
	}
	for id, rule := range c.SystemRules {
		if !recordID.MatchString(id) {
			return invalidSetting("system_rules", "System rules need a valid 15-character system ID.")
		}
		if !knownProfile(rule.Profile) {
			return invalidSetting("system_rules."+id+".profile", "Choose a supported system monitoring profile.")
		}
		for _, metric := range rule.Metrics {
			if _, ok := metricDefinitions[metric]; !ok && !metricFamilies[metric] {
				return invalidSetting("system_rules."+id+".metrics", "Choose only supported system readings.")
			}
		}
		if err := validateGrouping(rule.Grouping); err != nil {
			return invalidSetting("system_rules."+id+".grouping", err.Error())
		}
		if err := validateComponentFilters(rule.ComponentFilters); err != nil {
			var invalid *settingValidationError
			if errors.As(err, &invalid) {
				return invalidSetting("system_rules."+id+"."+invalid.Field, invalid.Text)
			}
			return invalidSetting("system_rules."+id+".component_filters", err.Error())
		}
		for _, component := range rule.ExcludedComponents {
			family, identity, _ := strings.Cut(component, ":")
			if !metricFamilies[family] || identity == "" || strings.ContainsRune(identity, '\x00') {
				return invalidSetting("system_rules."+id+".excluded_components", "Select components from the system's component list.")
			}
		}
	}
	return nil
}

type componentDescription struct {
	ID           string   `json:"id"`
	Family       string   `json:"family"`
	Identity     string   `json:"identity"`
	Name         string   `json:"name"`
	Aliases      []string `json:"-"`
	namePriority int
}

func componentDescriptionFor(family, component, name string, attrs map[string]any) componentDescription {
	_, identity, _ := strings.Cut(component, ":")
	family = groupFamily(family)
	// Filters match the source identity and names. The entity label is only
	// used below to recover a source name, since its own words ("Temperature",
	// "Container") would otherwise match patterns such as *temp* or C*.
	source := identity
	if family == "containers" {
		source = strings.TrimPrefix(identity, containerNamePrefix)
	}
	result := componentDescription{ID: family + ":" + identity, Family: family, Identity: identity, Name: source, Aliases: []string{source}}
	for _, field := range []string{"display_name", "name", "service", "device", "interface", "source_name", "filesystem", "target", "container_id"} {
		var value string
		switch raw := attrs[field].(type) {
		case string:
			value = raw
		case json.RawMessage:
			_ = json.Unmarshal(raw, &value)
		}
		if value != "" {
			result.Aliases = append(result.Aliases, value)
			if result.namePriority == 0 {
				result.Name = value
				result.namePriority = 2
			}
		}
	}
	if result.namePriority == 2 && source != identity {
		// A renamed container keeps its identity, but not the name inside it.
		result.Aliases = result.Aliases[1:]
	}
	if result.namePriority == 0 {
		for _, prefix := range []string{"SMART ", "Container ", "Service ", "Pool "} {
			if strings.HasPrefix(name, prefix) {
				for _, suffix := range []string{" status", " state", " health"} {
					if strings.HasSuffix(name, suffix) {
						result.Name = strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
						result.namePriority = 1
						result.Aliases = append(result.Aliases, result.Name)
					}
				}
			}
		}
	}
	return result
}

func (c Config) componentSelected(component componentDescription) bool {
	if component.Identity == "" {
		return true
	}
	if slices.Contains(c.excludedComponents, component.ID) {
		return false
	}
	filter := c.ComponentFilters[component.Family]
	matches := func(patterns []string) bool {
		for _, pattern := range patterns {
			for _, alias := range component.Aliases {
				// Match slash-separated device/mount names literally as well as
				// globs. A wildcard can span separators, unlike filesystem globs.
				if pattern == alias {
					return true
				}
				if ok, _ := path.Match(strings.ReplaceAll(pattern, "/", "\x01"), strings.ReplaceAll(alias, "/", "\x01")); ok {
					return true
				}
			}
		}
		return false
	}
	return (len(filter.Include) == 0 || matches(filter.Include)) && !matches(filter.Exclude)
}

func (c Config) originalComponentAllowed(key string) bool {
	if key != "disk_usage" {
		return true
	}
	return c.componentSelected(componentDescriptionFor("filesystems", "filesystems:root", "Primary disk", nil))
}

func (b *telemetry) describeComponents(state *State) map[string]componentDescription {
	result := map[string]componentDescription{}
	add := func(family, component, name string, attrs map[string]any) {
		description := componentDescriptionFor(family, component, name, attrs)
		if old, ok := result[description.ID]; ok {
			// A container's own record replaces names from its saved labels.
			reported := description.namePriority == 2 || old.namePriority == 2
			if family == "containers" && reported && description.namePriority != old.namePriority {
				if old.namePriority < description.namePriority {
					result[description.ID] = description
				}
				return
			}
			description.Aliases = append(description.Aliases, old.Aliases...)
			if old.namePriority > description.namePriority {
				description.Name = old.Name
				description.namePriority = old.namePriority
			}
		}
		result[description.ID] = description
	}
	for _, entity := range state.Topics {
		if entity.System == b.system.ID && entity.Definition != nil {
			add(entity.Family, entity.Component, entity.Definition.Name, nil)
		}
	}
	// Readings supersede saved labels and supply source names for pattern matching.
	readingKeys := make([]string, 0, len(b.readings))
	for key := range b.readings {
		readingKeys = append(readingKeys, key)
	}
	sort.Strings(readingKeys)
	for _, key := range readingKeys {
		r := b.readings[key]
		add(r.Family, r.Component, r.Definition.Name, r.Attributes)
	}
	return result
}

func (b *telemetry) componentAllowed(family, component string) bool {
	_, identity, _ := strings.Cut(component, ":")
	description, ok := b.descriptions[groupFamily(family)+":"+identity]
	if !ok {
		description = componentDescriptionFor(family, component, "", nil)
	}
	if family == "storage_pools" {
		if parent, _, child := strings.Cut(identity, "/"); child {
			if pool, present := b.descriptions[family+":"+parent]; present && !b.cfg.componentSelected(pool) {
				return false
			}
		}
	}
	return b.cfg.componentSelected(description)
}

// Name filters match source names that only the current Hub response supplies.
// After a failed or partial fetch, keep the entity unavailable and leave its
// removal to the missing-component grace. Exact exclusions need no names.
func (b *telemetry) filterDecided(entity ownedEntity) bool {
	_, identity, _ := strings.Cut(entity.Component, ":")
	return b.components[entity.Component] || slices.Contains(b.cfg.excludedComponents, groupFamily(entity.Family)+":"+identity)
}

func familyName(family string) string {
	if label := familyLabels[family]; label != "" {
		return label
	}
	if mapped := legacyFamilies[family]; mapped != "" {
		return familyLabels[mapped]
	}
	return fmt.Sprint(family)
}
