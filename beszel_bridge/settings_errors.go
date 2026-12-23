package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
)

// Keep validation tied to a setting so the UI can open the right section.
// Messages describe the expected input and never include submitted values.
type settingValidationError struct {
	Field string
	Text  string
}

func (e *settingValidationError) Error() string { return e.Text }

func invalidSetting(field, text string) error {
	return &settingValidationError{Field: field, Text: text}
}

type formError struct {
	*actionError
	Fields map[string]string
}

func (e *formError) Unwrap() error { return e.actionError }

func invalidForm(status int, code, field, message string) error {
	return &formError{actionError: &actionError{status, code, message}, Fields: map[string]string{field: message}}
}

func invalidSettings(err error) error {
	var invalid *settingValidationError
	if errors.As(err, &invalid) {
		return invalidForm(400, "invalid_settings", invalid.Field, invalid.Text)
	}
	return &actionError{400, "invalid_settings", err.Error()}
}

var settingLabels = map[string]string{
	"hub_url": "Hub URL", "hub_email": "Hub email", "hub_password": "Hub password", "hub_ca_file": "Hub CA certificate",
	"mqtt_source": "MQTT connection source", "mqtt_host": "MQTT host", "mqtt_port": "MQTT port", "mqtt_username": "MQTT username", "mqtt_password": "MQTT password", "mqtt_tls": "MQTT TLS", "mqtt_ca_file": "MQTT CA certificate",
	"home_assistant_url": "Home Assistant URL", "home_assistant_token": "Home Assistant access token", "home_assistant_ca_file": "Home Assistant CA certificate",
	"include_systems": "Included systems", "exclude_systems": "Excluded systems", "metrics": "Monitoring readings", "profile": "Monitoring profile",
	"group_entities": "Detail grouping", "grouping": "Detail grouping", "component_filters": "Component filters", "system_rules": "System settings",
	"enable_all_entities": "Enable optional entities", "history_retention_days": "History retention", "publish_only_changes": "Publish only changed readings",
	"poll_interval": "Update interval", "stale_after": "Reading expiry", "detail_stale_after": "Detail expiry", "disk_aggregate_exclude": "Combined disk exclusions",
	"discovery_prefix": "Discovery prefix", "ha_status_topic": "Home Assistant status topic", "revision": "Settings version",
	"clear_mqtt_password": "Clear saved MQTT password", "clear_home_assistant_token": "Clear saved Home Assistant token", "cleanup_previous": "Previous discovery cleanup", "forget_previous": "Previous broker",
	"username": "Username", "password": "Password", "action": "Maintenance action", "config": "Settings", "cleanup": "Discovery cleanup",
}

func requestDecodeError(err error) error {
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		return &actionError{413, "invalid_request", "The form is too large. Use fewer filters or system rules."}
	}
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		field := strings.TrimPrefix(mismatch.Field, "config.")
		// Decoder field paths contain schema properties, not submitted values.
		// Use the top-level label for nested collections and rules.
		root, _, _ := strings.Cut(field, ".")
		label, known := settingLabels[root]
		if !known {
			return &actionError{400, "invalid_request", "The request must be a JSON object containing the form fields."}
		}
		kind := mismatch.Type.Kind()
		if kind == reflect.Pointer {
			kind = mismatch.Type.Elem().Kind()
		}
		expected := "a valid value"
		switch kind {
		case reflect.Int, reflect.Int64, reflect.Uint64:
			expected = "a whole number"
		case reflect.Bool:
			expected = "on or off"
		case reflect.String:
			expected = "text"
		case reflect.Slice:
			expected = "a list"
		case reflect.Map, reflect.Struct:
			expected = "an object"
		}
		return invalidForm(400, "invalid_request", field, label+" must be "+expected+".")
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return &actionError{400, "invalid_request", fmt.Sprintf("The form contains invalid JSON near character %d. Reload the interface and try again.", syntax.Offset)}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &actionError{400, "invalid_request", "The form request is empty or incomplete. Reload the interface and try again."}
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		field, unquoteErr := strconv.Unquote(name)
		if label, known := settingLabels[field]; unquoteErr == nil && known {
			return invalidForm(400, "unsupported_setting", field, label+" is not supported in this request. Reload the interface to load a compatible form.")
		}
		return &actionError{400, "unsupported_setting", "The form includes an unrecognized setting. Reload the interface to load a compatible form."}
	}
	return &actionError{400, "invalid_request", "The form could not be read. Reload the interface and try again."}
}
