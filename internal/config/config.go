// Package config keeps the settings in a file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/regulator"
)

type Config struct {
	PWI4       string             `json:"pwi4"`
	Listen     string             `json:"listen"`
	Regulation regulator.Settings `json:"regulation"`
}

// Default reads without ordering anything until it is switched on.
func Default() Config {
	return Config{
		PWI4: "http://localhost:8220", Listen: "127.0.0.1:8231",
		Regulation: regulator.Settings{Mirrors: map[pwi4.Mirror]*regulator.MirrorSettings{
			pwi4.M1: {Enabled: true, Offset: 0.5, MaxPower: 60, Kp: 60, Ki: 2, Kd: 60, CutAbove: 3, CutBackplate: 5},
			pwi4.M2: {Enabled: true, Offset: 0.5, MaxPower: 30, Kp: 12, Ki: 1.2, Kd: 16, CutAbove: 3},
		}, Fans: regulator.FanSettings{Enabled: true, Over: 0.4, Under: 0.25}},
	}
}

func (c Config) Check() error {
	if u, err := url.Parse(c.PWI4); err != nil || u.Scheme != "http" || u.Host == "" {
		return fmt.Errorf("PWI4 address: %q is not an http address", c.PWI4)
	}
	if c.Regulation.Fans.Over <= 0 || c.Regulation.Fans.Under < 0 {
		return fmt.Errorf("fans: they must start above the wanted temperature")
	}
	for _, m := range []pwi4.Mirror{pwi4.M1, pwi4.M2} {
		s := c.Regulation.Mirrors[m]
		switch {
		case s == nil:
			return fmt.Errorf("%s: settings missing", m)
		case s.MaxPower < 0 || s.MaxPower > 100:
			return fmt.Errorf("%s: power goes from 0 to 100", m)
		case s.Kp < 0 || s.Ki < 0 || s.Kd < 0 || s.CutBackplate < 0:
			return fmt.Errorf("%s: a negative setting", m)
		case s.CutAbove <= s.Offset:
			return fmt.Errorf("%s: heating would stop below the wanted temperature", m)
		}
	}
	return nil
}

// Load gives the defaults when the file does not exist yet.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.Check()
}

// Save replaces the file in one move.
func Save(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
