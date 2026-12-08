package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Location struct {
	Name    string  `json:"name"`
	Country string  `json:"country"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
}

func (l Location) Key() string { return fmt.Sprintf("%.3f,%.3f", l.Lat, l.Lon) }

func (l Location) Label() string {
	if l.Country == "" {
		return l.Name
	}
	return l.Name + ", " + l.Country
}

type Config struct {
	Locations []Location `json:"locations"`
	Metric    bool       `json:"metric"`
	Backend   string     `json:"backend"`
	Model     string     `json:"model"`
}

func defaultConfig() Config {
	return Config{
		Locations: []Location{{Name: "Tokyo", Country: "Japan", Lat: 35.6895, Lon: 139.69171}},
		Metric:    true,
		Backend:   "aichat",
		Model:     "deepseek:deepseek-chat",
	}
}

// configPath honours WX_CONFIG, then XDG_CONFIG_HOME, then ~/.config.
func configPath() string {
	if p := os.Getenv("WX_CONFIG"); p != "" {
		return p
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "weather-tui", "config.json")
}

func loadConfig() Config {
	cfg := defaultConfig()
	b, err := os.ReadFile(configPath())
	if err != nil {
		return cfg
	}
	c := defaultConfig()
	c.Locations = nil // a saved empty list stays empty
	if json.Unmarshal(b, &c) != nil {
		return cfg
	}
	if _, ok := backends[c.Backend]; !ok {
		c.Backend = cfg.Backend
	}
	return c
}

func (c Config) save() error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, b, 0o644)
}
