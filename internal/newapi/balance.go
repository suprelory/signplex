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
}

func (c *Client) QuotaRate(ctx context.Context, base string) QuotaRate {
	key := c.routeKey + "\x00" + base
	lookup := c.rateLoads.DoChan(key, func() (any, error) {
		if cached, ok := c.quotaRates.Load(key); ok {
			if rate := cached.(cachedQuotaRate); time.Now().Before(rate.expiresAt) {
				return rate.QuotaRate, nil
			}
		}
		// Several accounts share the public rate, even if one request is canceled.
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.http.Timeout)
		defer cancel()
		var status struct {
			QuotaPerUnit json.RawMessage `json:"quota_per_unit"`
		}
		_, failure := c.request(shared, http.MethodGet, base+"/api/status", Credentials{}, &status)
		if failure != nil {
			return QuotaRate{}, failure
		}
		rate := parseQuotaRate(status.QuotaPerUnit)
		if rate.perUSD != nil {
			c.quotaRates.Store(key, cachedQuotaRate{rate, time.Now().Add(time.Minute)})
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

func (c *Client) BalanceUSD(ctx context.Context, base string, quota int64) (string, bool) {
	return c.ConvertQuota(ctx, base, big.NewInt(quota))
}

func (c *Client) ConvertQuota(ctx context.Context, base string, quota *big.Int) (string, bool) {
	return c.QuotaRate(ctx, base).USD(quota)
}
