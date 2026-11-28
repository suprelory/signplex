package anyrouter

import (
	"encoding/json"
	"errors"

	"signplex/internal/checkinrule"
)

const (
	Kind         = "anyrouter"
	ProfilePath  = "/api/user/self"
	PrimaryPath  = "/api/user/sign_in"
	FallbackPath = "/api/user/checkin"
)

type Config struct {
	RewardField       string                  `json:"reward_field,omitempty"`
	StatusPath        string                  `json:"status_path,omitempty"`
	StatusRule        *checkinrule.StatusRule `json:"status_rule,omitempty"`
	StatusSuccess     *checkinrule.Rule       `json:"status_success,omitempty"`
	DateField         string                  `json:"date_field,omitempty"`
	StatusRewardField string                  `json:"status_reward_field,omitempty"`
}

func (c *Config) Validate() error {
	if c.RewardField == "" {
		c.RewardField = "data.reward"
	}
	if err := checkinrule.ValidateFields(c.RewardField, c.DateField, c.StatusRewardField); err != nil {
		return err
	}
	if c.StatusPath == "" {
		if c.StatusRule != nil || c.StatusSuccess != nil || c.DateField != "" || c.StatusRewardField != "" {
			return errors.New("请填写签到状态查询路径")
		}
		return nil
	}
	if err := checkinrule.ValidatePath(c.StatusPath, true); err != nil {
		return err
	}
	if c.StatusRule == nil {
		return errors.New("请填写点分状态字段，例如 data.checked")
	}
	if err := c.StatusRule.Validate(); err != nil {
		return err
	}
	if c.StatusSuccess == nil {
		c.StatusSuccess = &checkinrule.Rule{Field: "success", Value: json.RawMessage("true")}
	}
	return checkinrule.ValidateRules(c.StatusSuccess)
}
