package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

type config struct {
	Listen    string   `json:"listen"`
	Algorithm string   `json:"algorithm"`
	Retries   int      `json:"retries"`
	Backends  []string `json:"backends"`
	Health    struct {
		Path     string   `json:"path"`
		Interval duration `json:"interval"`
		Timeout  duration `json:"timeout"`
	} `json:"health"`

	urls []*url.URL // Backends, parsed during validation
}

// duration reads a Go duration string such as "5s" from JSON.
type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string like \"5s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	*d = duration(v)
	return err
}

func loadConfig(path string) (*config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseConfig(data)
}

func parseConfig(data []byte) (*config, error) {
	var c config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // catch typos like "retrys"
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	var errs []error
	if c.Listen == "" {
		errs = append(errs, errors.New("listen is required"))
	}
	if c.Algorithm != "round-robin" && c.Algorithm != "least-conn" {
		errs = append(errs, fmt.Errorf("algorithm %q: want round-robin or least-conn", c.Algorithm))
	}
	if c.Retries < 0 {
		errs = append(errs, errors.New("retries must be >= 0"))
	}
	if len(c.Backends) == 0 {
		errs = append(errs, errors.New("at least one backend is required"))
	}
	for _, raw := range c.Backends {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("backend %q: want an absolute http(s) URL", raw))
			continue
		}
		c.urls = append(c.urls, u)
	}
	if !strings.HasPrefix(c.Health.Path, "/") {
		errs = append(errs, errors.New("health.path must start with /"))
	}
	if c.Health.Interval <= 0 {
		errs = append(errs, errors.New("health.interval must be > 0"))
	}
	if c.Health.Timeout <= 0 {
		errs = append(errs, errors.New("health.timeout must be > 0"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &c, nil
}
