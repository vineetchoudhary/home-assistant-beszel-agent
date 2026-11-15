package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const settingsVersion = 1

// Settings, including secrets, belong to the app's private persistent data.
// Supervisor options are only an import source on the first managed start.
type managedSettings struct {
	Version        int    `json:"version"`
	Revision       uint64 `json:"revision"`
	Config         Config `json:"config"`
	Paused         bool   `json:"paused"`
	LegacyImported bool   `json:"legacy_imported"`
	Notice         string `json:"notice,omitempty"`
}

func loadSettings(dir, legacy string) (managedSettings, error) {
	settings := managedSettings{Version: settingsVersion, Revision: 1, Config: defaultConfig()}
	filename := filepath.Join(dir, "bridge-settings.json")
	data, err := os.ReadFile(filename)
	if err == nil {
		decoded := managedSettings{Config: defaultConfig()}
		var envelope map[string]json.RawMessage
		if json.Unmarshal(data, &decoded) != nil || json.Unmarshal(data, &envelope) != nil || decoded.Version != settingsVersion || decoded.Revision == 0 || len(envelope["config"]) == 0 || envelope["config"][0] != '{' {
			return settings, errors.New("saved Bridge settings are invalid or from an unsupported version; restore the app backup")
		}
		settings = decoded
		if os.Chmod(filename, 0600) != nil {
			return settings, errors.New("cannot protect Bridge settings")
		}
		return settings, nil
	}
	if !os.IsNotExist(err) {
		return settings, errors.New("cannot read Bridge settings")
	}
	data, err = os.ReadFile(legacy)
	if err != nil && !os.IsNotExist(err) {
		return settings, errors.New("cannot read legacy configuration for import")
	}
	var options map[string]json.RawMessage
	if len(data) > 0 && (json.Unmarshal(data, &options) != nil || options == nil) {
		// Keep the original file intact and make recovery possible in the UI.
		settings.Notice = "The previous configuration could not be imported. It is preserved in options.json. Complete setup here."
	} else if len(options) > 0 {
		importErr := json.Unmarshal(data, &settings.Config)
		settings.LegacyImported = true
		settings.Notice = "Your existing settings were imported. Manage all Bridge settings here from now on."
		if importErr != nil {
			settings.Notice = "The previous configuration contained invalid value types. Valid settings were imported and options.json is preserved. Review the settings here before connecting."
		}
		settings.Config.Profile = profileName(settings.Config)
	} else {
		settings.Config.Profile = "essentials"
		if os.Getenv("BESZEL_BRIDGE_WEB_MODE") == "standalone" {
			settings.Config.MQTTSource = "manual"
		}
	}
	return settings, settings.save(dir)
}

func (s managedSettings) save(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("cannot create private settings directory")
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return errors.New("cannot encode Bridge settings")
	}
	file, err := os.CreateTemp(dir, ".bridge-settings-*")
	if err != nil {
		return errors.New("cannot create private settings file")
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(append(data, '\n'))
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(file.Name(), filepath.Join(dir, "bridge-settings.json"))
	}
	if err == nil {
		// Ensure the rename survives a host power loss before acknowledging Save.
		if directory, openErr := os.Open(dir); openErr == nil {
			err = directory.Sync()
			_ = directory.Close()
		} else {
			err = openErr
		}
	}
	if err != nil {
		return errors.New("cannot persist Bridge settings")
	}
	return nil
}

func cloneConfig(c Config) Config {
	data, _ := json.Marshal(c)
	var result Config
	_ = json.Unmarshal(data, &result)
	return result
}

func loadEffectiveConfig(dir, legacy string) (Config, error) {
	if _, err := os.Stat(filepath.Join(dir, "bridge-settings.json")); os.IsNotExist(err) {
		return loadConfig(legacy)
	}
	s, err := loadSettings(dir, legacy)
	if err != nil {
		return Config{}, err
	}
	c := cloneConfig(s.Config)
	err = c.validate()
	return c, err
}
