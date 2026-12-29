// Package client checks rate limits against a set of limiterd nodes. Each key is owned by
// one node, picked by rendezvous hashing over the nodes that are healthy, so every caller
// that lists the same node URLs sends a key to the same node.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abizermurtuza/go-rate-limiter/limiter"
)

type Config struct {
	Nodes          []string      // limiterd base URLs; every caller must spell them the same way
	Rule           string        // rule name defined in limiterd's rules file
	Timeout        time.Duration // per check and per health probe; 0 means 50 ms
	HealthInterval time.Duration // how often dead nodes are probed; 0 means 1 s
	Fallback       limiter.Rule  // applied in-process when no node answers
}

// Source says who made a decision.
type Source int

const (
	Remote   Source = iota // the node that owns the key
	Cached                 // a denial remembered from that node, still in force
	Fallback               // the local limiter, because no node answered
)

func (s Source) String() string { return [...]string{"limiter", "cache", "fallback"}[s] }

type node struct {
	url   string
	seed  uint64 // hash of url, mixed into every key's score
	alive atomic.Bool
}

type Client struct {
	cfg   Config
	nodes []*node
	http  *http.Client
	local *limiter.Limiter

	mu     sync.Mutex
	denied map[string]time.Time // key -> when the owner node's denial runs out
}

// New validates cfg and starts health checks that run until ctx is done.
func New(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 50 * time.Millisecond
	}
	if cfg.HealthInterval <= 0 {
		cfg.HealthInterval = time.Second
	}
	var errs []error
	if len(cfg.Nodes) == 0 {
		errs = append(errs, errors.New("at least one limiter node is required"))
	}
	if cfg.Rule == "" {
		errs = append(errs, errors.New("rule is required"))
	}
	if err := cfg.Fallback.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("fallback: %w", err))
	}
	c := &Client{
		cfg:    cfg,
		local:  limiter.New(),
		denied: map[string]time.Time{},
		http: &http.Client{Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 64,
			IdleConnTimeout:     90 * time.Second,
		}},
	}
	for _, raw := range cfg.Nodes {
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("limiter node %q: want an absolute http(s) URL", raw))
			continue
		}
		n := &node{url: raw, seed: hash(0xcbf29ce484222325, raw)}
		n.alive.Store(true)
		c.nodes = append(c.nodes, n)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	go c.healthLoop(ctx)
	go c.local.SweepEvery(ctx, 10*time.Second)
	return c, nil
}

// Allow decides one request for key. It never fails: if no node answers, the local
// fallback rule decides, so an outage of the limiter degrades limits instead of removing them.
func (c *Client) Allow(ctx context.Context, key string) (limiter.Result, Source) {
	if left, ok := c.cachedDenial(key); ok {
		return limiter.Result{RetryAfter: left}, Cached
	}
	if n := c.owner(key); n != nil {
		res, err := c.check(ctx, n, key)
		if err == nil {
			if !res.Allowed {
				c.mu.Lock()
				c.denied[key] = time.Now().Add(res.RetryAfter)
				c.mu.Unlock()
			}
			return res, Remote
		}
		// a timeout or error takes the node out until a health probe passes: its keys move to
		// the next node, and later requests don't each wait out the timeout
		if ctx.Err() == nil && n.alive.CompareAndSwap(true, false) {
			slog.Warn("limiter node marked dead", "node", n.url, "err", err)
		}
	}
	return c.local.Allow(key, c.cfg.Fallback), Fallback
}

// NodeState is a node's URL and whether checks are sent to it.
type NodeState struct {
	URL   string
	Alive bool
}

func (c *Client) Nodes() []NodeState {
	s := make([]NodeState, len(c.nodes))
	for i, n := range c.nodes {
		s[i] = NodeState{n.url, n.alive.Load()}
	}
	return s
}

func (c *Client) cachedDenial(key string) (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.denied[key]
	if !ok {
		return 0, false
	}
	if left := time.Until(until); left > 0 {
		return left, true
	}
	delete(c.denied, key)
	return 0, false
}

// owner returns the healthy node with the highest score for key, or nil if none is healthy.
// Taking a node out moves only the keys it owned.
func (c *Client) owner(key string) *node {
	kh := hash(0xcbf29ce484222325, key)
	var best *node
	var bestScore uint64
	for _, n := range c.nodes {
		if !n.alive.Load() {
			continue
		}
		if s := mix(n.seed ^ kh); best == nil || s > bestScore {
			best, bestScore = n, s
		}
	}
	return best
}

// hash is FNV-1a. It must be the same in every process, which rules out hash/maphash.
func hash(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 0x100000001b3
	}
	return h
}

// mix is the splitmix64 finalizer, so scores spread evenly even for similar inputs.
func mix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

type checkRequest struct {
	Key  string `json:"key"`
	Rule string `json:"rule"`
}

type checkResponse struct {
	Allowed      bool  `json:"allowed"`
	Remaining    int   `json:"remaining"`
	RetryAfterMs int64 `json:"retry_after_ms"`
}

func (c *Client) check(ctx context.Context, n *node, key string) (limiter.Result, error) {
	body, err := json.Marshal(checkRequest{Key: key, Rule: c.cfg.Rule})
	if err != nil {
		return limiter.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url+"/check", bytes.NewReader(body))
	if err != nil {
		return limiter.Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return limiter.Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return limiter.Result{}, fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	var cr checkResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return limiter.Result{}, err
	}
	_, _ = io.Copy(io.Discard, resp.Body) // read to the end so the connection is reused
	return limiter.Result{Allowed: cr.Allowed, Remaining: cr.Remaining, RetryAfter: time.Duration(cr.RetryAfterMs) * time.Millisecond}, nil
}

// healthLoop probes dead nodes so they rejoin, and drops expired denials so the cache stays small.
func (c *Client) healthLoop(ctx context.Context) {
	t := time.NewTicker(c.cfg.HealthInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, n := range c.nodes {
			if !n.alive.Load() && c.probe(ctx, n) {
				n.alive.Store(true)
				slog.Info("limiter node back", "node", n.url)
			}
		}
		now := time.Now()
		c.mu.Lock()
		for k, until := range c.denied {
			if !until.After(now) {
				delete(c.denied, k)
			}
		}
		c.mu.Unlock()
	}
}

func (c *Client) probe(ctx context.Context, n *node) bool {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.url+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
