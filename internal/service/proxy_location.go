package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sync/singleflight"

	"signplex/internal/outbound"
	"signplex/internal/secret"
)

type ProxyExit struct {
	ExitIP      string `json:"exit_ip,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	Source      string `json:"source,omitempty"`
}

type ProxyLocation struct {
	ProxyExit
	ObservedAt  int64  `json:"observed_at,omitempty"`
	AttemptedAt int64  `json:"attempted_at"`
	RefreshAt   int64  `json:"refresh_at"`
	ErrorCode   string `json:"error_code,omitempty"`
}

type ProxyLocator struct {
	Config
	flights          singleflight.Group
	slots            chan struct{}
	geoURL, traceURL string
}

func NewProxyLocator(c Config) *ProxyLocator {
	return &ProxyLocator{Config: c, slots: make(chan struct{}, 2), geoURL: "https://api.ip.sb/geoip", traceURL: defaultProxyTestURL}
}

func (l *ProxyLocator) current(ctx context.Context, id string, revision int) (*ProxyLocation, error) {
	p, err := proxyByID(ctx, l.DB, id)
	if err != nil {
		return nil, err
	}
	if p.Revision != revision {
		return nil, ErrProxyChanged
	}
	return p.Location, nil
}

func (l *ProxyLocator) Refresh(ctx context.Context, id string, revision int, force bool) (*ProxyLocation, error) {
	if revision < 1 {
		return nil, InvalidInput("请提供代理修订版本")
	}
	cached, err := l.current(ctx, id, revision)
	if err != nil || !force && cached != nil && cached.RefreshAt > l.Now().Unix() {
		return cached, err
	}
	key := id + "/" + strconv.Itoa(revision)
	flight := l.flights.DoChan(key, func() (any, error) {
		// Callers may leave independently. Bound both queueing and the shared operation.
		queue, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		select {
		case l.slots <- struct{}{}:
			defer func() { <-l.slots }()
		case <-queue.Done():
			return nil, queue.Err()
		}
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if !force {
			cached, err := l.current(shared, id, revision)
			if err != nil || cached != nil && cached.RefreshAt > l.Now().Unix() {
				return cached, err
			}
		}
		return l.probe(shared, id, revision)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-flight:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*ProxyLocation), nil
	}
}

func (l *ProxyLocator) probe(ctx context.Context, id string, revision int) (*ProxyLocation, error) {
	route, err := l.savedProxyRoute(ctx, id, revision)
	if err != nil {
		return nil, err
	}
	defer route.Close()
	ua, err := l.UserAgent(ctx)
	if err != nil {
		return nil, err
	}

	// The version fences endpoint changes. The token also fences a newer measurement
	// by another SignPlex process using the same SQLite database.
	probeID := secret.ID()
	res, err := l.DB.ExecContext(ctx, `INSERT INTO proxy_locations(proxy_id,revision,probe_id,attempted_at)
		SELECT id,revision,?,? FROM proxies WHERE id=? AND revision=?
		ON CONFLICT(proxy_id) DO UPDATE SET probe_id=excluded.probe_id,attempted_at=excluded.attempted_at`,
		probeID, l.Now().Unix(), id, revision)
	if err != nil {
		return nil, err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return l.current(ctx, id, revision)
	}

	client := outbound.NewHTTPClient(route.Transport)
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	first, stopFirst := context.WithTimeout(probeCtx, 7*time.Second)
	exit, code := locateExit(first, client, ua, l.geoURL, "ip_sb")
	stopFirst()
	if code != "" && code != "proxy_auth" {
		exit, code = locateExit(probeCtx, client, ua, l.traceURL, "cloudflare")
	}
	cancel()

	now := l.Now()
	if code == "" {
		_, err = l.DB.ExecContext(ctx, `UPDATE proxy_locations SET exit_ip=?,country_code=?,region=?,city=?,source=?,
			observed_at=?,refresh_at=?,error_code='',probe_id='' WHERE proxy_id=? AND revision=? AND probe_id=?`,
			exit.ExitIP, exit.CountryCode, exit.Region, exit.City, exit.Source, now.Unix(), now.Add(24*time.Hour).Unix(), id, revision, probeID)
	} else {
		_, err = l.DB.ExecContext(ctx, `UPDATE proxy_locations SET error_code=?,refresh_at=?,probe_id=''
			WHERE proxy_id=? AND revision=? AND probe_id=?`, code, now.Add(15*time.Minute).Unix(), id, revision, probeID)
	}
	if err != nil {
		return nil, err
	}
	return l.current(ctx, id, revision)
}

func locateExit(ctx context.Context, client *http.Client, ua, target, source string) (ProxyExit, string) {
	resp, failure := outbound.ProbeGET(ctx, client, target, ua)
	if failure != nil {
		return ProxyExit{}, failure.Code
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests {
			return ProxyExit{}, "rate_limit"
		}
		return ProxyExit{}, "geo_unavailable"
	}
	const limit = 32 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return ProxyExit{}, "timeout"
		}
		return ProxyExit{}, "geo_unavailable"
	}
	if len(body) > limit {
		return ProxyExit{}, "response_too_large"
	}
	var data struct {
		IP          string `json:"ip"`
		CountryCode string `json:"country_code"`
		Region      string `json:"region"`
		City        string `json:"city"`
	}
	if source == "ip_sb" {
		if json.Unmarshal(body, &data) != nil {
			return ProxyExit{}, "invalid_response"
		}
	} else {
		for line := range strings.SplitSeq(string(body), "\n") {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch key {
			case "ip":
				data.IP = value
			case "loc":
				data.CountryCode = value
			}
		}
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(data.IP))
	if err != nil || ip.Zone() != "" {
		return ProxyExit{}, "invalid_response"
	}
	country := strings.ToUpper(strings.TrimSpace(data.CountryCode))
	if len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
		country = ""
	}
	return ProxyExit{ExitIP: ip.Unmap().String(), CountryCode: country, Region: placeName(data.Region), City: placeName(data.City), Source: source}, ""
}

func placeName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 160 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	return s
}
