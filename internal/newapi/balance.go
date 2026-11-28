package newapi

import (
	"context"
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

type quotaRate struct {
	routeKey  string
	perUSD    *big.Rat
	decimals  int
	expiresAt time.Time
}

func (c *Client) quotaRate(ctx context.Context, base string) (quotaRate, error) {
	if cached, ok := c.quotaRates.Load(base); ok {
		if rate := cached.(quotaRate); rate.routeKey == c.routeKey && time.Now().Before(rate.expiresAt) {
			return rate, nil
		}
	}
	var status struct {
		QuotaPerUnit float64 `json:"quota_per_unit"`
	}
	code, failure := c.request(ctx, http.MethodGet, base+"/api/status", Credentials{}, &status)
	if failure != nil {
		return quotaRate{}, failure
	}
	if status.QuotaPerUnit <= 0 {
		return quotaRate{}, &Failure{Code: "quota_rate_unavailable", HTTP: code}
	}
	// new-api publishes a float64 configuration value. Use its decimal form
	// for division so an int64 balance never passes through floating point.
	perUSD, _ := new(big.Rat).SetString(strconv.FormatFloat(status.QuotaPerUnit, 'g', -1, 64))
	// Keep at least one quota visible even on sites with sub-microdollar units.
	rate := quotaRate{
		routeKey:  c.routeKey,
		perUSD:    perUSD,
		decimals:  max(6, int(math.Ceil(math.Log10(status.QuotaPerUnit)))),
		expiresAt: time.Now().Add(time.Minute),
	}
	c.quotaRates.Store(base, rate)
	return rate, nil
}

func (c *Client) BalanceUSD(ctx context.Context, base string, quota int64) (string, bool) {
	lookup := c.rateLoads.DoChan(c.routeKey+"\x00"+base, func() (any, error) {
		// Several accounts share the public rate, even if one request is canceled.
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.http.Timeout)
		defer cancel()
		return c.quotaRate(shared, base)
	})
	select {
	case <-ctx.Done():
		return "", false
	case res := <-lookup:
		if res.Err != nil {
			return "", false
		}
		rate := res.Val.(quotaRate)
		usd := new(big.Rat).SetInt64(quota)
		return usd.Quo(usd, rate.perUSD).FloatString(rate.decimals), true
	}
}
