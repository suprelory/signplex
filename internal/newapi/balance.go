package newapi

import (
	"context"
	"encoding/json"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"time"
)

func (c *Client) Balance(ctx context.Context, base string, credentials Credentials) (int64, *Failure) {
	var profile struct {
		Quota *int64 `json:"quota"`
	}
	code, f := c.request(ctx, http.MethodGet, base+"/api/user/self", credentials, &profile)
	if f != nil {
		return 0, f
	}
	if profile.Quota == nil {
		return 0, &Failure{Code: "invalid_response", HTTP: code}
	}
	return *profile.Quota, nil
}

type QuotaRate struct {
	perUSD   *big.Rat
	decimals int
}

func parseQuotaRate(raw json.RawMessage) QuotaRate {
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return QuotaRate{}
	}
	scale, err := n.Float64()
	if err != nil || scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return QuotaRate{}
	}
	// Divide by the published decimal. Keep conversion bounded for unusually long JSON numbers.
	decimal := n.String()
	if len(decimal) > 1024 {
		decimal = strconv.FormatFloat(scale, 'g', -1, 64)
	}
	perUSD, ok := new(big.Rat).SetString(decimal)
	if !ok || perUSD.Sign() <= 0 {
		return QuotaRate{}
	}
	// Keep at least one quota visible even on sites with sub-microdollar units.
	return QuotaRate{perUSD: perUSD, decimals: max(6, int(math.Ceil(math.Log10(scale))))}
}

func (rate QuotaRate) USD(quota *big.Int) (string, bool) {
	if rate.perUSD == nil {
		return "", false
	}
	usd := new(big.Rat).SetInt(quota)
	return usd.Quo(usd, rate.perUSD).FloatString(rate.decimals), true
}

func (rate QuotaRate) RewardUSD(quota *int64) *string {
	if quota == nil {
		return nil
	}
	if *quota == 0 {
		return new("0")
	}
	if usd, ok := rate.USD(big.NewInt(*quota)); ok {
		return &usd
	}
	return nil
}

type cachedQuotaRate struct {
	QuotaRate
	expiresAt time.Time
	timer     *time.Timer
}

func (cache *rateCache) storeRate(key string, rate QuotaRate, ttl time.Duration) {
	entry := cachedQuotaRate{QuotaRate: rate, expiresAt: time.Now().Add(ttl)}
	// singleflight serializes writers for this key. A failed live refresh
	// must not shorten an outstanding Retry-After for historical lookups.
	if value, ok := cache.quotaRates.Load(key); ok {
		previous := value.(cachedQuotaRate)
		if rate.perUSD == nil && !entry.expiresAt.After(previous.expiresAt) {
			return
		}
		previous.timer.Stop()
	}
	// A proxy revision or deployment path may never be looked up again.
	entry.timer = time.AfterFunc(ttl, func() {
		if value, ok := cache.quotaRates.Load(key); ok && !time.Now().Before(value.(cachedQuotaRate).expiresAt) {
			cache.quotaRates.CompareAndDelete(key, value)
		}
	})
	cache.quotaRates.Store(key, entry)
}

func (c *Client) QuotaRate(ctx context.Context, base string) QuotaRate {
	return c.quotaRate(ctx, base, false)
}

// HistoricalQuotaRate can fall back to raw quota during a transient outage.
// Live balance and receipt lookups share successful results but can retry sooner.
func (c *Client) HistoricalQuotaRate(ctx context.Context, base string) QuotaRate {
	return c.quotaRate(ctx, base, true)
}

const historyRateBackoff = 10 * time.Second

func (c *Client) quotaRate(ctx context.Context, base string, history bool) QuotaRate {
	if ctx.Err() != nil {
		return QuotaRate{}
	}
	key := c.route.Key + "\x00" + base
	cached := func() (QuotaRate, bool) {
		value, ok := c.quotaRates.Load(key)
		if !ok {
			return QuotaRate{}, false
		}
		entry := value.(cachedQuotaRate)
		return entry.QuotaRate, (history || entry.perUSD != nil) && time.Now().Before(entry.expiresAt)
	}
	if rate, ok := cached(); ok {
		return rate
	}
	lookup := c.rateLoads.DoChan(key, func() (any, error) {
		if rate, ok := cached(); ok {
			return rate, nil
		}
		// Several accounts share the public rate, even if one request is canceled.
		release := c.route.Hold()
		defer release()
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.http.Timeout)
		defer cancel()
		var status struct {
			QuotaPerUnit json.RawMessage `json:"quota_per_unit"`
		}
		_, failure := c.request(shared, http.MethodGet, base+CapabilitiesPath, Credentials{}, &status)
		if failure != nil {
			if failure.Temporary() && failure.Network.Cause != "canceled" {
				c.storeRate(key, QuotaRate{}, max(historyRateBackoff, failure.RetryAfter))
			}
			return QuotaRate{}, failure
		}
		rate := parseQuotaRate(status.QuotaPerUnit)
		if rate.perUSD != nil {
			c.storeRate(key, rate, time.Minute)
		}
		return rate, nil
	})
	select {
	case <-ctx.Done():
		return QuotaRate{}
	case res := <-lookup:
		if res.Err != nil {
			return QuotaRate{}
		}
		return res.Val.(QuotaRate)
	}
}
