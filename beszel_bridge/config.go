package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	Cleanup              bool                       `json:"cleanup"`
	HubURL               string                     `json:"hub_url"`
	HubEmail             string                     `json:"hub_email"`
	HubPassword          string                     `json:"hub_password"`
	HubCAFile            string                     `json:"hub_ca_file"`
	MQTTSource           string                     `json:"mqtt_source"`
	MQTTHost             string                     `json:"mqtt_host"`
	MQTTPort             int                        `json:"mqtt_port"`
	MQTTUsername         string                     `json:"mqtt_username"`
	MQTTPassword         string                     `json:"mqtt_password"`
	MQTTTLS              bool                       `json:"mqtt_tls"`
	MQTTCAFile           string                     `json:"mqtt_ca_file"`
	HomeAssistantURL     string                     `json:"home_assistant_url"`
	HomeAssistantToken   string                     `json:"home_assistant_token"`
	HomeAssistantCAFile  string                     `json:"home_assistant_ca_file"`
	IncludeSystems       []string                   `json:"include_systems"`
	ExcludeSystems       []string                   `json:"exclude_systems"`
	Metrics              []string                   `json:"metrics"`
	GroupEntities        bool                       `json:"group_entities"`
	EnableAllEntities    bool                       `json:"enable_all_entities"`
	HistoryRetentionDays int                        `json:"history_retention_days"`
	PublishOnlyChanges   bool                       `json:"publish_only_changes"`
	PollInterval         int                        `json:"poll_interval"`
	StaleAfter           int                        `json:"stale_after"`
	DetailStaleAfter     int                        `json:"detail_stale_after"`
	DiskAggregateExclude []diskExclusion            `json:"disk_aggregate_exclude"`
	DiscoveryPrefix      string                     `json:"discovery_prefix"`
	HAStatusTopic        string                     `json:"ha_status_topic"`
	Profile              string                     `json:"profile,omitempty"`
	Grouping             map[string]bool            `json:"grouping,omitempty"`
	ComponentFilters     map[string]componentFilter `json:"component_filters,omitempty"`
	SystemRules          map[string]systemRule      `json:"system_rules,omitempty"`
	excludedComponents   []string
}

type diskExclusion struct {
	System     string `json:"system"`
	Filesystem string `json:"filesystem"`
}

var topicPart = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var recordID = regexp.MustCompile(`^[a-z0-9]{15}$`)

func defaultConfig() Config {
	return Config{MQTTSource: "supervisor", MQTTPort: 1883, PollInterval: 30, PublishOnlyChanges: true,
		DetailStaleAfter: 172800, DiscoveryPrefix: "homeassistant", HAStatusTopic: "homeassistant/status"}
}

func loadConfig(filename string) (Config, error) {
	c := defaultConfig()
	data, err := os.ReadFile(filename)
	if err != nil {
		return c, errors.New("cannot read configuration file")
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, errors.New("configuration must be valid JSON")
	}
	err = c.validate()
	return c, err
}

func (c *Config) validate() error {
	if err := c.validateSelections(); err != nil {
		return err
	}
	u, err := url.Parse(c.HubURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return invalidSetting("hub_url", "Enter an HTTP or HTTPS Hub URL, including its port if needed.")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return invalidSetting("hub_url", "Hub URL must contain only an address and optional base path, without embedded credentials, query or fragment.")
	}
	if strings.Contains(u.Path, "..") || strings.Contains(u.Path, "/api/hassio_ingress/") {
		return invalidSetting("hub_url", "Use the direct Hub URL, including its base path, rather than a Home Assistant Ingress URL.")
	}
	c.HubURL = strings.TrimRight(c.HubURL, "/")
	if c.HomeAssistantURL != "" {
		ha, err := url.Parse(c.HomeAssistantURL)
		if err != nil || ha.Hostname() == "" || (ha.Scheme != "http" && ha.Scheme != "https") || ha.User != nil || ha.RawQuery != "" || ha.Fragment != "" || ha.RawPath != "" || strings.Contains(ha.Path, "..") || strings.Contains(ha.Path, "/api/hassio_ingress/") {
			return invalidSetting("home_assistant_url", "Enter a direct HTTP or HTTPS Home Assistant URL, without embedded credentials, query, fragment or Ingress path.")
		}
		// The WebSocket address is derived from this text, so keep the scheme in
		// the lower case that the check above accepted.
		c.HomeAssistantURL = ha.Scheme + strings.TrimRight(c.HomeAssistantURL, "/")[len(ha.Scheme):]
	}
	if (c.HomeAssistantURL == "") != (c.HomeAssistantToken == "") {
		field := "home_assistant_token"
		if c.HomeAssistantURL == "" {
			field = "home_assistant_url"
		}
		return invalidSetting(field, "Set both the Home Assistant URL and access token, or leave both blank.")
	}
	if c.HomeAssistantCAFile != "" && c.HomeAssistantURL == "" {
		return invalidSetting("home_assistant_url", "Enter a Home Assistant URL when using a Home Assistant CA certificate.")
	}
	if c.HubEmail == "" {
		return invalidSetting("hub_email", "Enter the Hub account email.")
	}
	if c.HubPassword == "" {
		return invalidSetting("hub_password", "Enter the Hub account password.")
	}
	if c.PollInterval < 15 || c.PollInterval > 300 {
		return invalidSetting("poll_interval", "Update interval must be between 15 and 300 seconds.")
	}
	if c.HistoryRetentionDays < 0 || c.HistoryRetentionDays > 365 {
		return invalidSetting("history_retention_days", "History retention must be 0 for Home Assistant’s default, or between 1 and 365 days.")
	}
	minimumStale := max(180, 3*c.PollInterval)
	if c.StaleAfter == 0 {
		c.StaleAfter = minimumStale
	}
	if c.StaleAfter < minimumStale || c.StaleAfter > 86400 {
		return invalidSetting("stale_after", fmt.Sprintf("Reading expiry must be 0 for automatic, or between %d and 86400 seconds for this update interval.", minimumStale))
	}
	if c.DetailStaleAfter == 0 {
		c.DetailStaleAfter = 172800
	}
	if c.DetailStaleAfter < 3600 || c.DetailStaleAfter > 31536000 {
		return invalidSetting("detail_stale_after", "Detail expiry must be between 3600 and 31536000 seconds.")
	}
	for _, exclusion := range c.DiskAggregateExclude {
		if !recordID.MatchString(exclusion.System) || exclusion.Filesystem == "" || len(exclusion.Filesystem) > 1024 {
			return invalidSetting("disk_aggregate_exclude", "Each combined disk exclusion needs a valid 15-character system ID and a filesystem source key.")
		}
	}
	if !topicPart.MatchString(c.DiscoveryPrefix) {
		return invalidSetting("discovery_prefix", "Discovery prefix must contain only letters, numbers, underscores or hyphens.")
	}
	if c.HAStatusTopic == "" || strings.ContainsAny(c.HAStatusTopic, "+#\x00") {
		return invalidSetting("ha_status_topic", "Home Assistant status topic must be a specific MQTT topic without wildcards.")
	}
	for field, ids := range map[string][]string{"include_systems": c.IncludeSystems, "exclude_systems": c.ExcludeSystems} {
		for _, id := range ids {
			if !recordID.MatchString(id) {
				return invalidSetting(field, "System lists must contain 15-character Beszel system IDs.")
			}
		}
	}
	for _, key := range c.Metrics {
		if _, ok := metricDefinitions[key]; !ok && !metricFamilies[key] {
			return invalidSetting("metrics", "Choose only supported monitoring readings.")
		}
	}
	for field, cert := range map[string]string{"hub_ca_file": c.HubCAFile, "mqtt_ca_file": c.MQTTCAFile, "home_assistant_ca_file": c.HomeAssistantCAFile} {
		if cert != "" && (!filepath.IsAbs(cert) || !strings.HasPrefix(filepath.Clean(cert), "/ssl/")) {
			return invalidSetting(field, "CA certificate files must use an absolute path under /ssl, such as /ssl/ca.pem.")
		}
	}
	if c.MQTTSource != "supervisor" && c.MQTTSource != "manual" {
		return invalidSetting("mqtt_source", "Choose the Home Assistant broker or enter broker details.")
	}
	if c.MQTTSource == "manual" {
		host := c.MQTTHost
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && strings.Contains(host, ":") {
			host = host[1 : len(host)-1]
		}
		if host == "" || strings.ContainsAny(host, "/@?#[]%\\\x00 \t\r\n") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) {
			return invalidSetting("mqtt_host", "Enter an MQTT hostname or IP address, without a scheme, path or port.")
		}
		c.MQTTHost = host
		if c.MQTTPort < 1 || c.MQTTPort > 65535 {
			return invalidSetting("mqtt_port", "MQTT port must be between 1 and 65535.")
		}
	}
	return nil
}

func (c Config) selected(id string) bool {
	if rule, ok := c.SystemRules[id]; ok && rule.Enabled != nil {
		return *rule.Enabled
	}
	for _, excluded := range c.ExcludeSystems {
		if id == excluded {
			return false
		}
	}
	if len(c.IncludeSystems) == 0 {
		return true
	}
	for _, included := range c.IncludeSystems {
		if id == included {
			return true
		}
	}
	return false
}

func (c Config) enabled(key string) bool {
	metrics := c.metricSelection()
	if len(metrics) == 0 {
		return c.Profile != "custom"
	}
	for _, metric := range metrics {
		if metric == key || metric == legacyFamilies[key] {
			return true
		}
		// Grouped raw SMART attributes live on the disk's status entity.
		if c.grouped("smart") && key == "smart" && metric == "smart_attributes" {
			return true
		}
	}
	return false
}

func (c Config) detailExpiry() int {
	if c.DetailStaleAfter == 0 {
		return 172800
	}
	return c.DetailStaleAfter
}

func (c Config) aggregateIncludes(system, filesystem string) bool {
	for _, exclusion := range c.DiskAggregateExclude {
		if exclusion.System == system && exclusion.Filesystem == filesystem {
			return false
		}
	}
	return true
}

func tlsConfig(caFile string) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, errors.New("cannot read configured CA file")
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("configured CA file contains no valid PEM certificates")
		}
		c.RootCAs = pool
	}
	return c, nil
}

func httpClient(caFile string) (*http.Client, error) {
	tlsSettings, err := tlsConfig(caFile)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig: tlsSettings, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConnsPerHost: 4,
	}}, nil
}
