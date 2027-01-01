// Package verification handles asynchronous verification and platform balances.
package verification

import (
	"context"
	"encoding/json"

	"signplex/internal/checkinrule"
)

func (c TaskClient) ReadBalance(ctx context.Context, p Platform) (*string, Outcome) {
	if p.Config == nil || p.Config.Balance == nil {
		return nil, Outcome{Code: "unknown_provider"}
	}
	b := p.Config.Balance
	root, o := c.request(ctx, p, b.Request, "balance", nil, nil)
	if o.Code != "ok" {
		return nil, o
	}
	raw, _ := checkinrule.Field(root, b.Field)
	if n, ok := raw.(json.Number); ok {
		if value, ok := checkinrule.Decimal(n); ok {
			return &value, o
		}
	}
	return nil, Outcome{Code: "invalid_response", HTTP: o.HTTP}
}
