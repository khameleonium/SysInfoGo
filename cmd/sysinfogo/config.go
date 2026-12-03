package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Config struct {
	WebPort                  string `json:"web_port"`
	WatchInterval            int    `json:"watch_interval"`
	Units                    string `json:"units"`
	NoColor                  bool   `json:"no_color"`
	BackgroundNetworkHistory bool   `json:"background_network_history"`
}

func defaultConfig() *Config {
	return &Config{
		WebPort:                  "8080",
		WatchInterval:            2,
		Units:                    "auto",
		NoColor:                  false,
		BackgroundNetworkHistory: false,
	}
}

// loadConfig loads optional sysinfogo_config.json, checking the current working
// directory first and then the directory containing the executable.
func loadConfig() (*Config, error) {
	cfg := defaultConfig()

	candidates := []string{"sysinfogo_config.json"}
	if exePath, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "sysinfogo_config.json"))
	}

	var lastErr error
	for _, configPath := range candidates {
		data, err := os.ReadFile(configPath)
		if err != nil {
			if !os.IsNotExist(err) {
				lastErr = err
			}
			continue
		}
		if err := json.Unmarshal(data, cfg); err != nil {
			lastErr = err
			continue
		}
		return cfg, nil
	}

	return cfg, lastErr
}

func SaveDefaultConfig(path string) error {
	data, err := json.MarshalIndent(defaultConfig(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
