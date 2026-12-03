// Package runresult contains the reward arithmetic shared by execution and notifications.
package runresult

import (
	"math/big"

	"signplex/internal/checkinrule"
)

// Sub2APIReward treats numeric rewards as balance credits denominated in USD.
// It preserves exact decimals and keeps text rewards for local display.
func Sub2APIReward(value *string) (*string, string) {
	if value == nil {
		return nil, "sub2api_usd"
	}
	if amount, ok := checkinrule.Decimal(*value); ok {
		return &amount, "sub2api_usd"
	}
	return value, "sub2api_raw"
}

type RewardSummary struct {
	Total        int     `json:"total"`
	Completed    int     `json:"completed"`
	NewlySigned  int     `json:"newly_signed"`
	NewQuota     int64   `json:"new_quota"`
	NewRewardUSD *string `json:"new_reward_usd"`
}

func Complete(state string) bool {
	return state == "signed" || state == "confirmed" || state == "already_signed"
}

func (s *RewardSummary) Add(kind, state string, newly bool, quota *int64, value *string, source string) {
	if s.Total == 0 {
		s.NewRewardUSD = new("0")
	}
	s.Total++
	if Complete(state) {
		s.Completed++
	}
	if !newly {
		return
	}
	s.NewlySigned++
	if quota != nil {
		s.NewQuota += *quota
	}
	if s.NewRewardUSD == nil {
		return
	}
	switch kind {
	case "new-api", "anyrouter":
	case "custom-http":
		if source == "custom_raw" {
			return
		}
	case "sub2api":
		if source == "" {
			value, source = Sub2APIReward(value)
		}
		if source == "sub2api_raw" {
			return
		}
	default:
		return
	}
	if (source != "quota_usd" && source != "custom_usd" && source != "sub2api_usd") || value == nil {
		s.NewRewardUSD = nil
		return
	}
	amount, ok := new(big.Rat).SetString(*value)
	if !ok {
		s.NewRewardUSD = nil
		return
	}
	total, _ := new(big.Rat).SetString(*s.NewRewardUSD)
	total.Add(total, amount)
	places, finite := total.FloatPrec()
	if !finite {
		s.NewRewardUSD = nil
		return
	}
	s.NewRewardUSD = new(total.FloatString(places))
}
