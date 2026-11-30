package checkin

import (
	"context"
	"math/big"
	"time"

	"signplex/internal/diagnostics"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/service"
)

// Closing the page after its check-in was committed should not cancel the balance read.
func postCheckinContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

func (w Runner) saveBalance(ctx context.Context, j claim, b service.AccountBalance, f *outbound.Failure) {
	if f != nil {
		b = service.AccountBalance{Reason: f.Code}
	}
	err := w.SaveCheckinBalance(context.WithoutCancel(ctx), j.account, j.attempt, b)
	if w.Logger == nil {
		return
	}
	if err != nil {
		w.Logger.WarnContext(ctx, "could not save check-in balance", "account_id", j.AccountID, "run_id", j.ID, diagnostics.Error(err))
	} else if b.Reason != "" {
		w.Logger.InfoContext(ctx, "check-in balance unavailable", "site_id", j.SiteID, "account_id", j.AccountID, "run_id", j.ID, "reason", b.Reason)
	}
}

func routerUSD(rate newapi.QuotaRate, amount *big.Int, defaultSource string) (string, string) {
	if usd, ok := rate.USD(amount); ok {
		return usd, "site"
	}
	return new(big.Rat).SetFrac(amount, big.NewInt(500000)).FloatString(6), defaultSource
}

func (w Runner) routerQuotaRate(ctx context.Context, j claim) newapi.QuotaRate {
	client := w.Client
	if client == nil {
		client = newapi.New(nil, w.UserAgent)
	}
	return client.Via(j.route).QuotaRate(ctx, j.site.BaseURL)
}

func (w Runner) saveRouterBalance(ctx context.Context, j claim, quota *int64, f *outbound.Failure, rate *newapi.QuotaRate) {
	var b service.AccountBalance
	if f == nil && quota != nil {
		if rate == nil {
			rate = new(w.routerQuotaRate(ctx, j))
		}
		usd, source := routerUSD(*rate, big.NewInt(*quota), j.site.Kind+"_default")
		b.Quota, b.USD, b.RateSource = quota, &usd, source
	} else if f == nil {
		b.Reason = "invalid_response"
	}
	w.saveBalance(ctx, j, b, f)
}
