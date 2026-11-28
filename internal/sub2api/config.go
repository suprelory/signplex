// Package sub2api implements the panel session protocol and configurable check-in responses.
package sub2api

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"signplex/internal/checkinrule"
	"signplex/internal/outbound"
)

const Kind = "sub2api"

type Rule = checkinrule.Rule
type StatusRule = checkinrule.StatusRule
type Response = checkinrule.Response
type Status = checkinrule.Status

type Config struct {
	StatusPath        string           `json:"status_path"`
	SubmitPath        string           `json:"submit_path"`
	StatusRule        StatusRule       `json:"status_rule"`
	StatusSuccess     *Rule            `json:"status_success,omitempty"`
	SubmitSuccess     *Rule            `json:"submit_success,omitempty"`
	Duplicate         *Rule            `json:"duplicate_rule,omitempty"`
	DateField         string           `json:"date_field,omitempty"`
	RewardField       string           `json:"reward_field,omitempty"`
	StatusRewardField string           `json:"status_reward_field,omitempty"`
	EmptyJSON         bool             `json:"empty_json,omitempty"`
	Turnstile         *TurnstileConfig `json:"turnstile,omitempty"`
}

// Forks choose their own check-in token contract. This opt-in describes it explicitly.
type TurnstileConfig struct {
	SiteKey       string `json:"site_key"`
	PagePath      string `json:"page_path,omitempty"`
	TokenLocation string `json:"token_location"`
	TokenField    string `json:"token_field"`
	Action        string `json:"action,omitempty"`
	CData         string `json:"cdata,omitempty"`
}

func (c *TurnstileConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.SiteKey == "" || len(c.SiteKey) > 256 || strings.IndexFunc(c.SiteKey, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return fmt.Errorf("请填写有效的 Turnstile Site Key")
	}
	if c.TokenLocation == "" {
		c.TokenLocation = "json"
	}
	if c.TokenField == "" {
		c.TokenField = "turnstile_token"
	}
	if c.TokenLocation != "json" && c.TokenLocation != "query" {
		return fmt.Errorf("Turnstile token 位置应为 json 或 query")
	}
	if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`).MatchString(c.TokenField) {
		return fmt.Errorf("Turnstile token 字段名无效")
	}
	if c.PagePath != "" {
		if err := checkinrule.ValidatePath(c.PagePath, false); err != nil {
			return fmt.Errorf("Turnstile 页面路径：%w", err)
		}
		if strings.ContainsAny(c.PagePath, "?{}") {
			return fmt.Errorf("Turnstile 页面路径不能包含查询参数或占位符")
		}
	}
	if len(c.Action) > 128 || len(c.CData) > 255 || strings.ContainsAny(c.Action+c.CData, "\r\n\x00") {
		return fmt.Errorf("Turnstile action 或 cData 无效")
	}
	return nil
}

func (c *Config) Validate() error {
	if err := c.Turnstile.Validate(); err != nil {
		return err
	}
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
