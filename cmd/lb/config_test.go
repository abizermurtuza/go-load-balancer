package main

import (
	"strings"
	"testing"
	"time"
)

const valid = `{
  "listen": ":8080",
  "algorithm": "round-robin",
  "retries": 2,
  "backends": ["http://localhost:9001", "https://example.com"],
  "health": {"path": "/health", "interval": "5s", "timeout": "2s"}
}`

func TestParseConfigValid(t *testing.T) {
	c, err := parseConfig([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.urls) != 2 || c.urls[1].Host != "example.com" {
		t.Fatalf("urls = %v", c.urls)
	}
	if time.Duration(c.Health.Interval) != 5*time.Second {
		t.Fatalf("interval = %v", c.Health.Interval)
	}
}

func TestParseConfigInvalid(t *testing.T) {
	tests := map[string]struct{ from, to, wantErr string }{
		"bad json":          {`"listen": ":8080"`, `"listen": `, "parse config"},
		"unknown field":     {`"retries"`, `"retrys"`, "unknown field"},
		"no listen":         {`":8080"`, `""`, "listen is required"},
		"bad algorithm":     {`round-robin`, `random`, "algorithm"},
		"negative retries":  {`"retries": 2`, `"retries": -1`, "retries"},
		"no backends":       {`["http://localhost:9001", "https://example.com"]`, `[]`, "at least one backend"},
		"backend no scheme": {`http://localhost:9001`, `localhost:9001`, "absolute http(s) URL"},
		"backend ftp":       {`http://localhost:9001`, `ftp://localhost:9001`, "absolute http(s) URL"},
		"health path":       {`"/health"`, `"health"`, "health.path"},
		"bad duration":      {`"5s"`, `"five"`, "parse config"},
		"zero interval":     {`"5s"`, `"0s"`, "health.interval"},
		"numeric timeout":   {`"2s"`, `2`, "duration must be a string"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			in := strings.Replace(valid, tc.from, tc.to, 1)
			if in == valid {
				t.Fatalf("test case did not change the config")
			}
			_, err := parseConfig([]byte(in))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}
