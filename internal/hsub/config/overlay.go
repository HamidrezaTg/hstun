package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Overlay holds the settings the web panel can change. It lives in its own JSON file (settings_file), so panel.toml, with its comments, is
// never rewritten by the panel. A key that is present here wins over panel.toml.
type Overlay struct {
	PublicBase    *string           `json:"public_base,omitempty"`
	DefaultTitle  *string           `json:"default_title,omitempty"`
	DefaultPeriod *int              `json:"default_interval,omitempty"`
	Announce      *string           `json:"announce,omitempty"`
	AnnounceURL   *string           `json:"announce_url,omitempty"`
	AnnounceLang  map[string]string `json:"announce_lang,omitempty"`
	Mirrors       []string          `json:"mirrors,omitempty"`
}

// ReadOverlay loads the file; a missing file is an empty overlay.
func ReadOverlay(path string) (*Overlay, error) {
	var o Overlay
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(b) == 0) {
		return &o, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &o, nil
}

// Apply returns a copy of c with the overlay on top, validated.
func (o *Overlay) Apply(c *Config) (*Config, error) {
	n := *c
	if o.PublicBase != nil {
		n.PublicBase = *o.PublicBase
	}
	if o.DefaultTitle != nil {
		n.DefaultTitle = *o.DefaultTitle
	}
	if o.DefaultPeriod != nil {
		n.DefaultPeriod = *o.DefaultPeriod
	}
	if o.Announce != nil {
		n.Announce = *o.Announce
	}
	if o.AnnounceURL != nil {
		n.AnnounceURL = *o.AnnounceURL
	}
	if o.AnnounceLang != nil {
		n.AnnounceLang = o.AnnounceLang
	}
	if o.Mirrors != nil {
		n.Mirrors = o.Mirrors
	}
	return &n, n.validateServing()
}

// Write replaces the file atomically (mode 0600).
func (o *Overlay) Write(path string) error {
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Effective loads the config file and puts the overlay of settings_file on top.
func Effective(path string) (*Config, error) {
	c, err := Load(path)
	if err != nil {
		return nil, err
	}
	o, err := ReadOverlay(c.SettingsFile)
	if err != nil {
		return nil, err
	}
	return o.Apply(c)
}
