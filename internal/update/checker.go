package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"signplex/internal/outbound"
)

const (
	CacheTTL          = time.Hour
	FailureTTL        = 15 * time.Minute
	RateLimitTTL      = 30 * time.Minute
	MaxRateLimitTTL   = 2 * time.Hour
	MinManualInterval = 5 * time.Second
	RequestTimeout    = 10 * time.Second
	MaxResponseBytes  = 512 << 10
	MaxBodyBytes      = 32 << 10
)

type Release struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name,omitempty"`
	Body        string `json:"body,omitempty"`
	PublishedAt int64  `json:"published_at,omitempty"`
	Prerelease  bool   `json:"prerelease"`
	HTMLURL     string `json:"html_url"`
}

type Status struct {
	CurrentVersion string   `json:"current_version"`
	RawVersion     string   `json:"raw_version"`
	StartedAt      int64    `json:"started_at"`
	RepositoryURL  string   `json:"repository_url"`
	AutoCheck      bool     `json:"auto_check"`
	Comparison     string   `json:"comparison"`
	HasUpdate      bool     `json:"has_update"`
	LastCheckedAt  int64    `json:"last_checked_at"`
	LastAttemptAt  int64    `json:"last_attempt_at"`
	NextCheckAt    int64    `json:"next_check_at"`
	ErrorCode      string   `json:"error_code,omitempty"`
	Release        *Release `json:"release"`
}

type Options struct {
	Version     string
	StartedAt   time.Time
	AutoCheck   bool
	Repository  string
	EndpointURL string
	Client      *http.Client
	Now         func() time.Time
}

type cachedSnapshot struct {
	release       *Release
	etag          string
	lastCheckedAt int64
	lastAttemptAt int64
	nextCheckAt   int64
	errorCode     string
}

// Checker fetches and caches GitHub releases for SignPlex.
type Checker struct {
	rawVersion        string
	currentVersion    string
	startedAt         int64
	autoCheck         bool
	includePrerelease bool
	repo              string
	endpointURL       string
	client            *http.Client
	now               func() time.Time

	mu      sync.RWMutex
	cache   cachedSnapshot
	flights singleflight.Group
}

func NewChecker(opts Options) *Checker {
	raw := strings.TrimSpace(opts.Version)
	if raw == "" {
		raw = "dev"
	}
	repo := strings.TrimSpace(opts.Repository)
	if repo == "" {
		repo = DefaultRepository
	}
	endpoint := strings.TrimSpace(opts.EndpointURL)
	if endpoint == "" {
		endpoint = "https://api.github.com/repos/" + repo + "/releases?per_page=30"
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	started := opts.StartedAt
	if started.IsZero() {
		started = nowFn()
	}
	client := opts.Client
	if client == nil {
		client = defaultHTTPClient(endpoint)
	}
	parsed, ok := ParseVersion(raw)
	return &Checker{
		rawVersion:        raw,
		currentVersion:    FormatDisplay(raw),
		startedAt:         started.Unix(),
		autoCheck:         opts.AutoCheck,
		includePrerelease: ok && parsed.Prerelease,
		repo:              repo,
		endpointURL:       endpoint,
		client:            client,
		now:               nowFn,
	}
}

func defaultHTTPClient(endpoint string) *http.Client {
	allowedHost := "api.github.com"
	if parsed, err := url.Parse(endpoint); err == nil && parsed.Hostname() != "" {
		allowedHost = strings.ToLower(parsed.Hostname())
	}
	// Leave Transport unset so Go applies HTTPS_PROXY and NO_PROXY.
	return &http.Client{
		Timeout: RequestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Hostname(), allowedHost) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// Get returns the current update status. When auto-check is enabled and the cache
// has expired, it refreshes from upstream once (coalesced across concurrent callers).
func (c *Checker) Get(ctx context.Context) Status {
	now := c.now().Unix()
	c.mu.RLock()
	snap := c.cache
	c.mu.RUnlock()
	if !c.autoCheck || snap.nextCheckAt > now {
		return c.buildStatus(snap)
	}
	return c.refresh(ctx, false)
}

// Check forces a fresh upstream check (subject to MinManualInterval anti-spam cooldown).
func (c *Checker) Check(ctx context.Context) Status {
	now := c.now().Unix()
	c.mu.RLock()
	snap := c.cache
	c.mu.RUnlock()
	if snap.lastAttemptAt > 0 && now-snap.lastAttemptAt < int64(MinManualInterval/time.Second) {
		return c.buildStatus(snap)
	}
	return c.refresh(ctx, true)
}

func (c *Checker) refresh(ctx context.Context, force bool) Status {
	flight := c.flights.DoChan("check", func() (any, error) {
		now := c.now().Unix()
		c.mu.RLock()
		snap := c.cache
		c.mu.RUnlock()
		if !force && snap.nextCheckAt > now {
			return snap, nil
		}
		// Decouple upstream fetch from an individual caller's cancellation so
		// shared work completes cleanly for other callers.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RequestTimeout)
		defer cancel()
		next := c.fetch(fetchCtx, snap)
		c.mu.Lock()
		c.cache = next
		c.mu.Unlock()
		return next, nil
	})
	select {
	case <-ctx.Done():
		c.mu.RLock()
		snap := c.cache
		c.mu.RUnlock()
		return c.buildStatus(snap)
	case res := <-flight:
		return c.buildStatus(res.Val.(cachedSnapshot))
	}
}

func (c *Checker) fetch(ctx context.Context, previous cachedSnapshot) cachedSnapshot {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpointURL, nil)
	if err != nil {
		return c.recordFailure(previous, "network", FailureTTL)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "SignPlex/"+c.rawVersion)
	if previous.etag != "" {
		req.Header.Set("If-None-Match", previous.etag)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return c.recordFailure(previous, classifyTransportError(ctx, err), FailureTTL)
	}
	defer resp.Body.Close()

	now := c.now()
	if resp.StatusCode == http.StatusNotModified && previous.lastCheckedAt > 0 {
		updated := previous
		updated.lastCheckedAt = now.Unix()
		updated.lastAttemptAt = now.Unix()
		updated.nextCheckAt = now.Add(CacheTTL).Unix()
		updated.errorCode = ""
		return updated
	}
	if resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && isRateLimited(resp.Header)) {
		return c.recordFailure(previous, "rate_limit", rateLimitCooldown(resp.Header, now))
	}
	if resp.StatusCode != http.StatusOK {
		return c.recordFailure(previous, "network", FailureTTL)
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return c.recordFailure(previous, classifyTransportError(ctx, err), FailureTTL)
	}
	if len(rawBody) > MaxResponseBytes {
		return c.recordFailure(previous, "payload", FailureTTL)
	}
	release, err := selectLatestRelease(rawBody, c.repo, c.includePrerelease)
	if err != nil {
		return c.recordFailure(previous, "payload", FailureTTL)
	}

	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	return cachedSnapshot{
		release:       release,
		etag:          etag,
		lastCheckedAt: now.Unix(),
		lastAttemptAt: now.Unix(),
		nextCheckAt:   now.Add(CacheTTL).Unix(),
		errorCode:     "",
	}
}

func (c *Checker) recordFailure(previous cachedSnapshot, code string, cooldown time.Duration) cachedSnapshot {
	now := c.now()
	return cachedSnapshot{
		release:       cloneRelease(previous.release),
		etag:          previous.etag,
		lastCheckedAt: previous.lastCheckedAt,
		lastAttemptAt: now.Unix(),
		nextCheckAt:   now.Add(cooldown).Unix(),
		errorCode:     code,
	}
}

func (c *Checker) buildStatus(snap cachedSnapshot) Status {
	status := Status{
		CurrentVersion: c.currentVersion,
		RawVersion:     c.rawVersion,
		StartedAt:      c.startedAt,
		RepositoryURL:  ReleasesPageURL(c.repo),
		AutoCheck:      c.autoCheck,
		Comparison:     "unknown",
		LastCheckedAt:  snap.lastCheckedAt,
		LastAttemptAt:  snap.lastAttemptAt,
		NextCheckAt:    snap.nextCheckAt,
		ErrorCode:      snap.errorCode,
		Release:        cloneRelease(snap.release),
	}
	if snap.release != nil {
		if cmp, ok := CompareVersions(c.rawVersion, snap.release.TagName); ok {
			switch {
			case cmp < 0:
				status.Comparison = "outdated"
				status.HasUpdate = true
			case cmp == 0:
				status.Comparison = "up_to_date"
			default:
				status.Comparison = "ahead"
			}
		}
	}
	return status
}

func cloneRelease(r *Release) *Release {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

func isRateLimited(h http.Header) bool {
	if h.Get("Retry-After") != "" {
		return true
	}
	if rem := strings.TrimSpace(h.Get("X-RateLimit-Remaining")); rem == "0" {
		return true
	}
	return false
}

func rateLimitCooldown(h http.Header, now time.Time) time.Duration {
	if d := outbound.RetryAfter(h.Get("Retry-After")); d > 0 {
		return clampDuration(d, FailureTTL, MaxRateLimitTTL)
	}
	if raw := strings.TrimSpace(h.Get("X-RateLimit-Reset")); raw != "" {
		if resetUnix, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if d := time.Unix(resetUnix, 0).Sub(now); d > 0 {
				return clampDuration(d, FailureTTL, MaxRateLimitTTL)
			}
		}
	}
	return RateLimitTTL
}

func clampDuration(d, low, high time.Duration) time.Duration {
	if d < low {
		return low
	}
	if d > high {
		return high
	}
	return d
}

func classifyTransportError(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if ne, ok := cause.(net.Error); ok && ne.Timeout() {
			return "timeout"
		}
	}
	return "network"
}

type githubReleaseItem struct {
	TagName     string  `json:"tag_name"`
	Name        *string `json:"name"`
	Body        *string `json:"body"`
	PublishedAt *string `json:"published_at"`
	Draft       *bool   `json:"draft"`
	Prerelease  *bool   `json:"prerelease"`
}

func selectLatestRelease(raw []byte, repo string, includePrerelease bool) (*Release, error) {
	var items []githubReleaseItem
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, errors.New("unexpected release payload")
	}
	if len(items) == 0 {
		return nil, nil
	}

	var latest *Release
	var latestVer Version
	validItem := false

	for _, item := range items {
		if item.Draft == nil || item.Prerelease == nil {
			continue
		}
		validItem = true
		if *item.Draft {
			continue
		}
		tag := strings.TrimSpace(item.TagName)
		ver, ok := ParseVersion(tag)
		if !ok {
			continue
		}
		isPre := *item.Prerelease || ver.Prerelease
		if !includePrerelease && isPre {
			continue
		}
		if latest == nil || ver.Compare(latestVer) > 0 {
			var publishedAt int64
			if item.PublishedAt != nil && strings.TrimSpace(*item.PublishedAt) != "" {
				if parsedTime, err := time.Parse(time.RFC3339, strings.TrimSpace(*item.PublishedAt)); err == nil {
					publishedAt = parsedTime.Unix()
				}
			}
			var name, body string
			if item.Name != nil {
				name = strings.TrimSpace(*item.Name)
			}
			if item.Body != nil {
				body = truncateUTF8(strings.TrimSpace(*item.Body), MaxBodyBytes)
			}
			latest = &Release{
				TagName:     tag,
				Name:        name,
				Body:        body,
				PublishedAt: publishedAt,
				Prerelease:  isPre,
				HTMLURL:     ReleaseTagURL(repo, tag),
			}
			latestVer = ver
		}
	}
	if !validItem {
		return nil, errors.New("unexpected release payload")
	}
	return latest, nil
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
