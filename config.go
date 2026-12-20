package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultPort        = 8443
	defaultBrowserPort = 8080
)

type serverConfig struct {
	Port           int    `json:"port"`
	BrowserPort    int    `json:"browserPort"`
	DeviceName     string `json:"deviceName"`
	AutoStart      bool   `json:"autoStart"`
	MinimizeToTray bool   `json:"minimizeToTray"`
}

func defaultServerConfig() serverConfig {
	name, _ := os.Hostname()
	name = strings.TrimSpace(name)
	if name == "" {
		name = "LanMic"
	}
	return serverConfig{
		Port:           defaultPort,
		BrowserPort:    defaultBrowserPort,
		DeviceName:     name,
		AutoStart:      true,
		MinimizeToTray: true,
	}
}

func (c *serverConfig) validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("LAN 端口必须在 1-65535 之间")
	}
	if c.BrowserPort < 1 || c.BrowserPort > 65535 {
		return fmt.Errorf("浏览器端口必须在 1-65535 之间")
	}
	if c.Port == c.BrowserPort {
		return fmt.Errorf("LAN 端口和浏览器端口不能相同")
	}
	c.DeviceName = strings.TrimSpace(c.DeviceName)
	if c.DeviceName == "" {
		c.DeviceName = "LanMic"
	}
	return nil
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lanmic", "config.json"), nil
}

func loadConfig() serverConfig {
	cfg := defaultServerConfig()
	path, err := configPath()
	if err != nil {
		return cfg
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return defaultServerConfig()
	}
	if err := cfg.validate(); err != nil {
		return defaultServerConfig()
	}
	return cfg
}

func saveConfig(cfg serverConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
