// Package sub2api implements the panel session protocol and configurable check-in responses.
package sub2api

import (
	"encoding/json"
	"fmt"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
)

const Kind = "sub2api"

type Rule = checkinrule.Rule
type StatusRule = checkinrule.StatusRule
type Response = checkinrule.Response
type Status = checkinrule.Status

type Config struct {
	StatusPath        string     `json:"status_path"`
	SubmitPath        string     `json:"submit_path"`
	StatusRule        StatusRule `json:"status_rule"`
	StatusSuccess     *Rule      `json:"status_success,omitempty"`
	SubmitSuccess     *Rule      `json:"submit_success,omitempty"`
	Duplicate         *Rule      `json:"duplicate_rule,omitempty"`
	DateField         string     `json:"date_field,omitempty"`
	RewardField       string     `json:"reward_field,omitempty"`
	StatusRewardField string     `json:"status_reward_field,omitempty"`
	EmptyJSON         bool       `json:"empty_json,omitempty"`
}

func (c *Config) Validate() error {
	if err := checkinrule.ValidatePath(c.StatusPath, true); err != nil {
		return fmt.Errorf("签到状态查询路径：%w", err)
	}
	if err := checkinrule.ValidatePath(c.SubmitPath, false); err != nil {
		return fmt.Errorf("执行签到路径：%w", err)
	}
	r := &c.StatusRule
	if r.Field == "" && r.Signed == nil && r.Unsigned == nil {
		r.Field = "data.checked_in_today"
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if c.StatusSuccess == nil {
		c.StatusSuccess = &Rule{Field: "code", Value: json.RawMessage("0")}
	}
	if c.SubmitSuccess == nil {
		c.SubmitSuccess = &Rule{Field: "code", Value: json.RawMessage("0")}
	}
	if err := checkinrule.ValidateRules(c.StatusSuccess, c.SubmitSuccess, c.Duplicate); err != nil {
		return err
	}
	return checkinrule.ValidateFields(c.DateField, c.RewardField, c.StatusRewardField)
}

func (c Config) Status(r Response, day, startDay, endDay string) (Status, *outbound.Failure) {
	return c.StatusRule.Read(r, c.StatusSuccess, c.DateField, c.StatusRewardField, day, startDay, endDay)
}
