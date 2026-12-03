package discovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	UserAgent        = "OportunidadesBot/1.0 (+https://oportunidades.social/bot)"
	requestTimeout   = 15 * time.Second
	maxResponseBytes = 2 * 1024 * 1024
	maxRequests      = 200
	hostInterval     = time.Second
	maxRedirects     = 5
)

var (
	ErrHostNotAllowed  = errors.New("discovery: host not allowed")
	ErrNotHTTPS        = errors.New("discovery: only https is allowed")
	ErrTooLarge        = errors.New("discovery: response too large")
	ErrBudgetExhausted = errors.New("discovery: request budget for this run used up")
	ErrRobotsDisallow  = errors.New("discovery: path disallowed by robots.txt")
)

// Fetcher reads pages for one source in one run. Every request and every redirect
// must stay on the source's allowed hosts, over HTTPS, within the size, time and
// request limits, and at most one request per second per host.
type Fetcher struct {
	client   *http.Client
	allowed  []string
	budget   int
	sleep    func(time.Duration)
	mu       sync.Mutex
	lastHit  map[string]time.Time
	requests int
	robots   *Robots
}

// NewFetcher wraps base (nil means a default client) with the source's limits.
func NewFetcher(base *http.Client, allowedHosts []string) *Fetcher {
	client := &http.Client{Timeout: requestTimeout}
	if base != nil {
		copied := *base
		client = &copied
		client.Timeout = requestTimeout
	}
	f := &Fetcher{client: client, allowed: allowedHosts, budget: maxRequests, sleep: time.Sleep, lastHit: map[string]time.Time{}}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("discovery: too many redirects")
		}
		return f.checkURL(req.URL)
	}
	return f
}

func (f *Fetcher) Requests() int { return f.requests }

// LoadRobots reads /robots.txt for the base URL. A 404 means everything is allowed.
func (f *Fetcher) LoadRobots(ctx context.Context, baseURL string) error {
	robotsURL := strings.TrimRight(baseURL, "/") + "/robots.txt"
	body, status, err := f.get(ctx, robotsURL, false)
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusOK:
		parsed := ParseRobots(string(body))
		f.robots = &parsed
	case status >= 400 && status < 500:
		f.robots = &Robots{}
	default:
		return fmt.Errorf("discovery: robots.txt returned %d", status)
	}
	return nil
}

// Get fetches a page the robots rules allow and returns its body for status 200.
func (f *Fetcher) Get(ctx context.Context, rawURL string) ([]byte, error) {
	body, status, err := f.get(ctx, rawURL, true)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("discovery: %s returned %d", rawURL, status)
	}
	return body, nil
}

func (f *Fetcher) get(ctx context.Context, rawURL string, checkRobots bool) ([]byte, int, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	if err := f.checkURL(parsed); err != nil {
		return nil, 0, err
	}
	if checkRobots {
		if f.robots == nil {
			return nil, 0, errors.New("discovery: robots.txt not loaded")
		}
		if !f.robots.Allowed(parsed.EscapedPath() + queryPart(parsed)) {
			return nil, 0, ErrRobotsDisallow
		}
	}
	if err := f.take(ctx, parsed.Hostname()); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxResponseBytes {
		return nil, resp.StatusCode, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > maxResponseBytes {
		return nil, resp.StatusCode, ErrTooLarge
	}
	return body, resp.StatusCode, nil
}

func (f *Fetcher) checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return ErrNotHTTPS
	}
	if !slices.Contains(f.allowed, strings.ToLower(u.Hostname())) {
		return fmt.Errorf("%w: %s", ErrHostNotAllowed, u.Hostname())
	}
	return nil
}

// take counts the request against the budget and waits for the per-host interval.
func (f *Fetcher) take(ctx context.Context, host string) error {
	f.mu.Lock()
	if f.requests >= f.budget {
		f.mu.Unlock()
		return ErrBudgetExhausted
	}
	f.requests++
	wait := time.Until(f.lastHit[host].Add(hostInterval))
	f.lastHit[host] = time.Now().Add(max(wait, 0))
	f.mu.Unlock()
	if wait > 0 {
		f.sleep(wait)
	}
	return ctx.Err()
}

func queryPart(u *url.URL) string {
	if u.RawQuery == "" {
		return ""
	}
	return "?" + u.RawQuery
}
