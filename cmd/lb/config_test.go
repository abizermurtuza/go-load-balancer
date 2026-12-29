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

const withRateLimit = `{
  "listen": ":8080",
  "algorithm": "round-robin",
  "retries": 2,
  "backends": ["http://localhost:9001"],
  "health": {"path": "/health", "interval": "5s", "timeout": "2s"},
  "ratelimit": {
    "limiters": ["http://localhost:9200"],
    "rule": "default",
    "timeout": "50ms",
    "fallback": {"rate": 5, "burst": 10},
    "batch": 4,
    "trusted_proxies": ["10.0.0.0/8"]
  }
}`

func TestParseConfigRateLimit(t *testing.T) {
	c, err := parseConfig([]byte(withRateLimit))
	if err != nil {
		t.Fatal(err)
	}
	if rl := c.RateLimit; rl == nil || len(rl.trusted) != 1 || rl.Fallback.Burst != 10 || rl.Batch != 4 || time.Duration(rl.Timeout) != 50*time.Millisecond {
		t.Fatalf("ratelimit = %+v", c.RateLimit)
	}
	if c, _ := parseConfig([]byte(valid)); c.RateLimit != nil {
		t.Fatal("without the block, rate limiting must be off")
	}

	tests := map[string]struct{ from, to, wantErr string }{
		"no limiters":      {`["http://localhost:9200"]`, `[]`, "at least one limiter"},
		"limiter no URL":   {`http://localhost:9200`, `localhost:9200`, "absolute http(s) URL"},
		"no rule":          {`"rule": "default"`, `"rule": ""`, "ratelimit.rule"},
		"zero fallback":    {`"rate": 5`, `"rate": 0`, "ratelimit.fallback"},
		"unknown field":    {`"burst": 10`, `"brust": 10`, "unknown field"},
		"bare proxy IP":    {`10.0.0.0/8`, `10.0.0.1`, "want CIDR"},
		"negative timeout": {`"50ms"`, `"-1s"`, "ratelimit.timeout"},
		"negative batch":   {`"batch": 4`, `"batch": -1`, "ratelimit.batch"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseConfig([]byte(strings.Replace(withRateLimit, tc.from, tc.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}
