package verification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"signplex/internal/checkinrule"
	"signplex/internal/customhttp"
)

// Config is public. A key may only be injected at request time by Auth.
type Config struct {
	Create                     Endpoint          `json:"create"`
	Poll                       Endpoint          `json:"poll"`
	TaskIDField                string            `json:"task_id_field"`
	StatusField                string            `json:"status_field"`
	Pending                    string            `json:"pending"`
	Ready                      string            `json:"ready"`
	ResultField                string            `json:"result_field"`
	UserAgentField             string            `json:"user_agent_field,omitempty"`
	Interval                   int               `json:"interval"`
	AllowPendingWithoutSuccess bool              `json:"allow_pending_without_success,omitempty"`
	ErrorField                 string            `json:"error_field,omitempty"`
	Errors                     map[string]string `json:"errors,omitempty"`
	Balance                    *BalanceConfig    `json:"balance,omitempty"`
	Test                       TestConfig        `json:"test"`
}

type Endpoint struct {
	ExpectedHTTP int               `json:"expected_http,omitempty"`
	Method       string            `json:"method"`
	Path         string            `json:"path"`
	Auth         string            `json:"auth"` // none, bearer, header or json
	KeyField     string            `json:"key_field,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Query        map[string]string `json:"query,omitempty"`
	JSON         json.RawMessage   `json:"json,omitempty"`
	Success      *checkinrule.Rule `json:"success,omitempty"`
}

type BalanceConfig struct {
	Request Endpoint `json:"request"`
	Field   string   `json:"field"`
}

type TestConfig struct {
	Mode    string    `json:"mode"`
	Request *Endpoint `json:"request,omitempty"`
	Verify  *Endpoint `json:"verify,omitempty"`
}

func (c Config) NeedsKey() bool {
	return c.Create.Auth != "none" || c.Poll.Auth != "none" || c.Balance != nil && c.Balance.Request.Auth != "none" ||
		c.Test.Request != nil && c.Test.Request.Auth != "none" || c.Test.Verify != nil && c.Test.Verify.Auth != "none"
}

func (c Config) Validate() error {
	if !checkinrule.ValidField(c.TaskIDField) || !checkinrule.ValidField(c.StatusField) || !checkinrule.ValidField(c.ResultField) ||
		checkinrule.ValidateFields(c.UserAgentField, c.ErrorField) != nil {
		return errors.New("请使用有效的任务编号、状态和结果字段路径")
	}
	if c.Pending == "" || c.Ready == "" || c.Pending == c.Ready {
		return errors.New("处理中和完成值不能为空或相同")
	}
	if c.Interval < 1 || c.Interval > maxPollSeconds {
		return fmt.Errorf("轮询间隔须为 1 至 %d 秒", maxPollSeconds)
	}
	for code, result := range c.Errors {
		if !errorPattern.MatchString(code) || !allowedResults[result] || c.ErrorField == "" {
			return errors.New("请检查错误码字段、映射格式和结果码")
		}
	}
	if err := c.Create.validate("create"); err != nil {
		return fmt.Errorf("创建任务 %w", err)
	}
	if err := c.Poll.validate("poll"); err != nil {
		return fmt.Errorf("查询任务 %w", err)
	}
	if b := c.Balance; b != nil {
		if !checkinrule.ValidField(b.Field) {
			return errors.New("请使用有效的配额字段路径")
		}
		if err := c.validateProbe(&b.Request, "balance"); err != nil {
			return fmt.Errorf("配额查询 %w", err)
		}
	}
	switch c.Test.Mode {
	case "none", "balance":
		if c.Test.Mode == "balance" && c.Balance == nil {
			return errors.New("请启用配额查询或改用独立测试")
		}
		if c.Test.Request != nil || c.Test.Verify != nil {
			return errors.New("仅自定义连接测试可设置独立接口")
		}
	case "custom":
		if c.Test.Request == nil {
			return errors.New("请设置连接测试接口")
		}
		if err := c.validateProbe(c.Test.Request, "health"); err != nil {
			return fmt.Errorf("连接测试 %w", err)
		}
		if v := c.Test.Verify; v != nil {
			if v.Auth == "none" || v.Success == nil {
				return errors.New("二次校验需要鉴权和成功条件")
			}
			if err := c.validateProbe(v, "verify"); err != nil {
				return fmt.Errorf("二次校验 %w", err)
			}
		}
	default:
		return errors.New("请选择连接测试方式")
	}
	return nil
}

func (c Config) validateProbe(e *Endpoint, phase string) error {
	if e.Path == c.Create.Path {
		return errors.New("不能使用创建任务的路径")
	}
	return e.validate(phase)
}

var keyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,127}$`)
var variable = regexp.MustCompile(`\{\{([a-z_]+)\}\}`)
var fieldNormalizer = strings.NewReplacer("-", "", "_", "")

func secretField(s string) bool {
	switch strings.ToLower(fieldNormalizer.Replace(s)) {
	case "authorization", "cookie", "apikey", "xapikey", "clientkey", "token", "accesstoken", "password", "secret", "key", "xauthtoken", "xcsrftoken", "proxyauthorization":
		return true
	}
	return false
}

func (e Endpoint) validate(phase string) error {
	if e.ExpectedHTTP != 0 && e.ExpectedHTTP/100 != 2 {
		return errors.New("预期 HTTP 状态应为 200 至 299")
	}
	if e.Method != "GET" && e.Method != "POST" {
		return errors.New("请使用 GET 或 POST")
	}
	if e.Success != nil && (e.Success.Field == "" || checkinrule.ValidateRules(e.Success) != nil) {
		return errors.New("请填写成功字段和匹配值")
	}
	switch e.Auth {
	case "none", "bearer":
		if e.KeyField != "" {
			return errors.New("当前鉴权方式不需要密钥字段")
		}
	case "header":
		if !keyPattern.MatchString(e.KeyField) {
			return errors.New("鉴权请求头名称无效")
		}
		switch strings.ToLower(e.KeyField) {
		case "host", "content-length", "content-type", "cookie", "referer", "connection", "user-agent", "proxy-authorization", "transfer-encoding", "upgrade", "trailer", "accept-encoding", "proxy-connection", "idempotency-key", "x-idempotency-key":
			return errors.New("此请求头不能携带密钥")
		}
	case "json":
		if e.Method != "POST" || !keyPattern.MatchString(e.KeyField) {
			return errors.New("JSON 鉴权需要 POST 和密钥字段名")
		}
	default:
		return errors.New("不支持的鉴权方式")
	}
	for name := range e.Headers {
		if secretField(name) || e.Auth == "header" && strings.EqualFold(name, e.KeyField) {
			return errors.New("认证请求头请使用鉴权设置")
		}
	}
	bindings := map[string]string{}
	switch phase {
	case "create":
		bindings = map[string]string{"page_url": "url", "site_key": "site", "action": "action", "cdata": "data", "timeout": "90"}
	case "poll", "verify":
		bindings["task_id"] = "id"
	}
	r, used, err := e.bind(bindings)
	if err != nil {
		return err
	}
	if err = r.ValidateEndpoint(); err != nil {
		return err
	}
	if phase == "poll" && !used["task_id"] {
		return errors.New("请引用 {{task_id}}")
	}
	return nil
}

// Variables are literal values, never keys, hosts or paths. Empty optional
// parameters are omitted together with any object left empty by that omission.
func (e Endpoint) bind(values map[string]string) (customhttp.Request, map[string]bool, error) {
	r := customhttp.Request{Method: e.Method, Path: e.Path}
	used := map[string]bool{}
	var bind func(any, int) (any, bool, error)
	bind = func(raw any, depth int) (any, bool, error) {
		if depth > 32 {
			return nil, false, errors.New("JSON 嵌套过深")
		}
		switch v := raw.(type) {
		case string:
			left := variable.ReplaceAllString(v, "")
			if strings.Contains(left, "{{") || strings.Contains(left, "}}") {
				return nil, false, errors.New("模板变量格式无效")
			}
			missing := false
			s := variable.ReplaceAllStringFunc(v, func(m string) string {
				name := m[2 : len(m)-2]
				val, ok := values[name]
				if !ok {
					missing = true
				}
				used[name] = true
				return val
			})
			if missing {
				return nil, false, errors.New("接口引用了不可用的变量")
			}
			return s, s != "" || v == "", nil
		case map[string]any:
			empty := len(v) == 0
			for k, item := range v {
				if secretField(k) || strings.Contains(k, "{{") || strings.Contains(k, "}}") {
					return nil, false, errors.New("字段名不可包含变量，密钥请通过鉴权设置")
				}
				out, keep, err := bind(item, depth+1)
				if err != nil {
					return nil, false, err
				}
				if keep {
					v[k] = out
				} else {
					delete(v, k)
				}
			}
			return v, empty || len(v) > 0, nil
		case []any:
			for i, item := range v {
				out, _, err := bind(item, depth+1)
				if err != nil {
					return nil, false, err
				}
				v[i] = out
			}
		}
		return raw, true, nil
	}
	pairs := func(m map[string]string) (map[string]string, error) {
		out := map[string]string{}
		for k, v := range m {
			if secretField(k) {
				return nil, errors.New("请通过鉴权设置密钥")
			}
			x, keep, err := bind(v, 0)
			if err != nil {
				return nil, err
			}
			if keep {
				out[k] = x.(string)
			}
		}
		return out, nil
	}
	var err error
	if r.Query, err = pairs(e.Query); err != nil {
		return r, nil, err
	}
	if r.Headers, err = pairs(e.Headers); err != nil {
		return r, nil, err
	}
	if len(e.JSON) > 0 || e.Auth == "json" {
		body := map[string]any{}
		if len(e.JSON) > 0 {
			root, err := checkinrule.Decode(e.JSON)
			obj, ok := root.(map[string]any)
			if err != nil || !ok {
				return r, nil, errors.New("请求体须为 JSON 对象")
			}
			if _, exists := obj[e.KeyField]; exists && e.Auth == "json" {
				return r, nil, errors.New("请求体与密钥字段冲突")
			}
			if _, _, err = bind(obj, 0); err != nil {
				return r, nil, err
			}
			body = obj
		}
		r.BodyType = "json"
		r.JSON, _ = json.Marshal(body)
	}
	return r, used, nil
}

func (e Endpoint) prepare(ctx context.Context, p Platform, values map[string]string) (*http.Request, error) {
	r, _, err := e.bind(values)
	if err != nil {
		return nil, err
	}
	if e.Auth != "none" && p.Key == "" {
		return nil, errors.New("缺少密钥")
	}
	switch e.Auth {
	case "bearer":
		r.Headers["Authorization"] = "Bearer " + p.Key
	case "header":
		r.Headers[e.KeyField] = p.Key
	case "json":
		var obj map[string]json.RawMessage
		if err = json.Unmarshal(r.JSON, &obj); err != nil {
			return nil, err
		}
		obj[e.KeyField], _ = json.Marshal(p.Key)
		r.JSON, _ = json.Marshal(obj)
	}
	return r.PrepareEndpoint(ctx, p.BaseURL)
}
