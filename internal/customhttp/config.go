// Package customhttp implements static-credential, configurable JSON check-ins.
package customhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"signplex/internal/checkinrule"
)

const Kind = "custom-http"

type CredentialField struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Required bool   `json:"required"`
}
type Request struct {
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers,omitempty"`
	Query    map[string]string `json:"query,omitempty"`
	BodyType string            `json:"body_type,omitempty"`
	JSON     json.RawMessage   `json:"json,omitempty"`
	Form     map[string]string `json:"form,omitempty"`
}
type StatusConfig struct {
	Request     Request                `json:"request"`
	Success     *checkinrule.Rule      `json:"success,omitempty"`
	Rule        checkinrule.StatusRule `json:"rule"`
	DateField   string                 `json:"date_field,omitempty"`
	RewardField string                 `json:"reward_field,omitempty"`
}
type SubmitConfig struct {
	Request     Request           `json:"request"`
	Success     checkinrule.Rule  `json:"success"`
	Duplicate   *checkinrule.Rule `json:"duplicate,omitempty"`
	DateField   string            `json:"date_field,omitempty"`
	RewardField string            `json:"reward_field,omitempty"`
}
type AmountFormat struct {
	Unit        string `json:"unit"` // raw, usd or quota
	QuotaPerUSD string `json:"quota_per_usd,omitempty"`
}
type BalanceConfig struct {
	Request Request          `json:"request"`
	Success checkinrule.Rule `json:"success"`
	Field   string           `json:"field"`
	AmountFormat
}
type TurnstileConfig struct {
	SiteKey       string `json:"site_key"`
	PagePath      string `json:"page_path,omitempty"`
	TokenLocation string `json:"token_location"`
	TokenField    string `json:"token_field"`
	Action        string `json:"action,omitempty"`
	CData         string `json:"cdata,omitempty"`
}
type Config struct {
	CredentialFields []CredentialField `json:"credential_fields"`
	Headers          map[string]string `json:"headers,omitempty"`
	Status           *StatusConfig     `json:"status,omitempty"`
	Submit           SubmitConfig      `json:"submit"`
	Reward           AmountFormat      `json:"reward"`
	Balance          *BalanceConfig    `json:"balance,omitempty"`
	Turnstile        *TurnstileConfig  `json:"turnstile,omitempty"`
}

var namePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
var tokenFieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)

func (c *Config) Validate() error {
	if c.CredentialFields == nil {
		c.CredentialFields = []CredentialField{}
	}
	raw, _ := json.Marshal(c)
	if len(raw) > 24<<10 || len(c.CredentialFields) > 32 {
		return errors.New("自定义 HTTP 配置过长")
	}
	names := map[string]bool{}
	for _, f := range c.CredentialFields {
		if !namePattern.MatchString(f.Name) || names[f.Name] || len(f.Label) > 120 || strings.IndexFunc(f.Label, unicode.IsControl) >= 0 {
			return errors.New("凭据字段名称无效或重复")
		}
		names[f.Name] = true
	}
	if err := validateHeaders(c.Headers, names); err != nil {
		return err
	}
	if c.Status != nil {
		if err := c.Status.Request.validate(false, names); err != nil {
			return fmt.Errorf("状态查询：%w", err)
		}
		if err := c.Status.Rule.Validate(); err != nil {
			return err
		}
		if err := checkinrule.ValidateRules(c.Status.Success); err != nil {
			return err
		}
		if err := checkinrule.ValidateFields(c.Status.DateField, c.Status.RewardField); err != nil {
			return err
		}
	}
	if err := c.Submit.Request.validate(true, names); err != nil {
		return fmt.Errorf("签到请求：%w", err)
	}
	if c.Submit.Success.Field == "" {
		return errors.New("请配置明确的签到成功条件")
	}
	if err := checkinrule.ValidateRules(&c.Submit.Success, c.Submit.Duplicate); err != nil {
		return err
	}
	if d := c.Submit.Duplicate; d != nil && d.Field == c.Submit.Success.Field {
		a, _ := checkinrule.Decode(d.Value)
		b, _ := checkinrule.Decode(c.Submit.Success.Value)
		if checkinrule.Equal(a, b) {
			return errors.New("签到成功与重复签到条件不能相同")
		}
	}
	if err := checkinrule.ValidateFields(c.Submit.DateField, c.Submit.RewardField); err != nil {
		return err
	}
	if err := c.Reward.validate(true); err != nil {
		return err
	}
	if b := c.Balance; b != nil {
		if err := b.Request.validate(false, names); err != nil {
			return fmt.Errorf("余额查询：%w", err)
		}
		if b.Success.Field == "" || !checkinrule.ValidField(b.Field) {
			return errors.New("请配置余额成功条件与余额字段")
		}
		if err := checkinrule.ValidateRules(&b.Success); err != nil {
			return err
		}
		if err := b.AmountFormat.validate(false); err != nil {
			return err
		}
	}
	if t := c.Turnstile; t != nil {
		if t.SiteKey == "" || len(t.SiteKey) > 256 || strings.IndexFunc(t.SiteKey, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			return errors.New("Turnstile Site Key 无效")
		}
		if t.PagePath != "" {
			if err := plainPath(t.PagePath); err != nil {
				return err
			}
		}
		if t.TokenField == "" {
			t.TokenField = "turnstile_token"
		}
		if !tokenFieldPattern.MatchString(t.TokenField) {
			return errors.New("Turnstile token 字段名无效")
		}
		if t.TokenLocation == "" {
			t.TokenLocation = "query"
		}
		switch t.TokenLocation {
		case "query":
			if _, exists := c.Submit.Request.Query[t.TokenField]; exists {
				return errors.New("Turnstile token 字段与查询参数冲突")
			}
		case "json":
			if c.Submit.Request.BodyType != "json" {
				return errors.New("JSON 验证字段需要 JSON 签到请求体")
			}
			var fields map[string]any
			_ = json.Unmarshal(c.Submit.Request.JSON, &fields)
			if _, exists := fields[t.TokenField]; exists {
				return errors.New("Turnstile token 字段与 JSON 请求体冲突")
			}
		case "form":
			if c.Submit.Request.BodyType != "form" {
				return errors.New("表单验证字段需要表单签到请求体")
			}
			if _, exists := c.Submit.Request.Form[t.TokenField]; exists {
				return errors.New("Turnstile token 字段与表单字段冲突")
			}
		default:
			return errors.New("Turnstile token 位置应为 query、json 或 form")
		}
		if len(t.Action) > 128 || len(t.CData) > 255 || strings.IndexFunc(t.Action+t.CData, unicode.IsControl) >= 0 {
			return errors.New("Turnstile action 或 cData 无效")
		}
	}
	return nil
}

func plainPath(path string) error {
	if strings.ContainsAny(path, "?{}") {
		return errors.New("路径不支持变量或查询参数，请在查询参数表中填写")
	}
	return checkinrule.ValidatePath(path, false)
}
func (r *Request) validate(submit bool, names map[string]bool) error {
	if r.Method == "" {
		r.Method = http.MethodGet
		if submit {
			r.Method = http.MethodPost
		}
	}
	if r.Method != http.MethodGet && !(submit && r.Method == http.MethodPost) {
		return errors.New("查询只支持 GET，签到支持 GET 或 POST")
	}
	if err := plainPath(r.Path); err != nil {
		return err
	}
	if err := validateHeaders(r.Headers, names); err != nil {
		return err
	}
	if err := validateValues(r.Query, names); err != nil {
		return err
	}
	if r.BodyType == "" {
		r.BodyType = "none"
	}
	if r.Method == "GET" && r.BodyType != "none" {
		return errors.New("GET 请求不能设置请求体")
	}
	switch r.BodyType {
	case "none":
		if len(r.JSON) > 0 || len(r.Form) > 0 {
			return errors.New("无请求体时不能填写 JSON 或表单")
		}
	case "json":
		if len(r.Form) > 0 {
			return errors.New("JSON 请求不能同时填写表单")
		}
		v, err := checkinrule.Decode(r.JSON)
		if err != nil {
			return errors.New("请输入有效的 JSON 请求体")
		}
		if _, ok := v.(map[string]any); !ok {
			return errors.New("JSON 请求体应为对象")
		}
		_, err = walkJSON(v, func(s string) (string, error) { return s, validateTemplate(s, names) }, 0)
		return err
	case "form":
		if len(r.JSON) > 0 {
			return errors.New("表单请求不能同时填写 JSON")
		}
		return validateValues(r.Form, names)
	default:
		return errors.New("请求体类型应为 none、json 或 form")
	}
	return nil
}
func validateHeaders(headers map[string]string, names map[string]bool) error {
	seen := map[string]bool{}
	if len(headers) > 32 {
		return errors.New("请求头最多 32 项")
	}
	for key, value := range headers {
		lower := strings.ToLower(key)
		if !validHeaderName(key) || seen[lower] {
			return errors.New("请求头名称无效或重复")
		}
		seen[lower] = true
		switch lower {
		case "host", "connection", "content-length", "transfer-encoding", "trailer", "upgrade", "proxy-authorization", "proxy-connection", "user-agent", "content-type", "accept", "accept-encoding", "idempotency-key", "x-idempotency-key":
			return errors.New("该请求头由系统管理，不能自定义")
		}
		if !validHeaderValue(value) {
			return errors.New("请求头含无效字符")
		}
		if (lower == "cookie" || lower == "authorization" || lower == "x-api-key" || lower == "x-csrf-token") && !strings.Contains(value, "{{credentials.") {
			return errors.New("认证请求头请引用账号凭据变量")
		}
		if err := validateTemplate(value, names); err != nil {
			return err
		}
	}
	return nil
}
func validateValues(values map[string]string, names map[string]bool) error {
	if len(values) > 32 {
		return errors.New("参数最多 32 项")
	}
	for key, value := range values {
		if key == "" || len(key) > 128 || strings.ContainsAny(key, "{}") || strings.IndexFunc(key, unicode.IsControl) >= 0 {
			return errors.New("参数名称无效")
		}
		if err := validateTemplate(value, names); err != nil {
			return err
		}
	}
	return nil
}
func (a *AmountFormat) validate(raw bool) error {
	if a.Unit == "" {
		a.Unit = "usd"
		if raw {
			a.Unit = "raw"
		}
	}
	if a.Unit == "raw" && raw || a.Unit == "usd" {
		if a.QuotaPerUSD != "" {
			return errors.New("只有 quota 单位使用每美元比例")
		}
		return nil
	}
	if a.Unit == "quota" {
		n, ok := checkinrule.Decimal(a.QuotaPerUSD)
		if ok {
			rate, _ := new(big.Rat).SetString(n)
			if rate.Sign() > 0 {
				return nil
			}
		}
	}
	return errors.New("金额单位或每美元 quota 比例无效")
}
func (a AmountFormat) USD(value string) *string {
	v, ok := checkinrule.Decimal(value)
	if !ok {
		return nil
	}
	n, _ := new(big.Rat).SetString(v)
	if a.Unit == "usd" {
		return &v
	}
	if a.Unit != "quota" {
		return nil
	}
	rate, ok := new(big.Rat).SetString(a.QuotaPerUSD)
	if !ok || rate.Sign() <= 0 {
		return nil
	}
	n.Quo(n, rate)
	places, exact := n.FloatPrec()
	if !exact || places > 12 {
		places = 12
	}
	return new(n.FloatString(places))
}
