package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// settings are the choices that outlive a window: the volume the wheel
// left, mute, and whether a video plays again at its end. Every window
// reads them when it starts and writes them when it closes.
type settings struct {
	Volume float64 `json:"volume"`
	Muted  bool    `json:"muted"`
	Loop   bool    `json:"loop"`
}

func defaultSettings() settings { return settings{Volume: 1, Loop: true} }

// settingsPath is %LOCALAPPDATA%\Cupbox\settings.json, beside the logs.
func settingsPath() string {
	root, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "Cupbox", "settings.json")
}

// loadSettings reads path, keeping the defaults for anything missing or
// out of range: a broken file never stops a video from opening.
func loadSettings(path string) settings {
	s := defaultSettings()
	if path == "" {
		return s
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var f struct {
		Volume *float64 `json:"volume"`
		Muted  *bool    `json:"muted"`
		Loop   *bool    `json:"loop"`
	}
	if json.Unmarshal(data, &f) != nil {
		return s
	}
	if f.Volume != nil && *f.Volume >= 0 && *f.Volume <= 1 {
		s.Volume = *f.Volume
	}
	if f.Muted != nil {
		s.Muted = *f.Muted
	}
	if f.Loop != nil {
		s.Loop = *f.Loop
	}
	return s
}

// saveSettings writes s to path through a temporary file, so that two
// windows closing together never leave half a file.
func saveSettings(path string, s settings) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(s)
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
