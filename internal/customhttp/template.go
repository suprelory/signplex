package customhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"signplex/internal/checkinrule"
)

var variablePattern = regexp.MustCompile(`\{\{(date|credentials\.([A-Za-z_][A-Za-z0-9_]{0,63}))\}\}`)

func validateTemplate(s string, names map[string]bool) error {
	if len(s) > 16384 {
		return errors.New("模板字段过长")
	}
	for _, match := range variablePattern.FindAllStringSubmatch(s, -1) {
		if match[1] != "date" && !names[match[2]] {
			return fmt.Errorf("模板引用了未声明的凭据字段 %s", match[2])
		}
	}
	left := variablePattern.ReplaceAllString(s, "")
	if strings.Contains(left, "{{") || strings.Contains(left, "}}") {
		return errors.New("模板只支持 {{date}} 和 {{credentials.字段名}}")
	}
	return nil
}
func (c Config) ValidateCredentials(values map[string]string, strict bool) error {
	names := map[string]bool{}
	for _, field := range c.CredentialFields {
		names[field.Name] = true
		if field.Required && values[field.Name] == "" {
			return fmt.Errorf("请填写凭据字段 %s", field.Name)
		}
	}
	for key, value := range values {
		if strict && !names[key] {
			return errors.New("包含站点未声明的凭据字段")
		}
		if len(value) > 16384 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("凭据过长或包含控制字符")
		}
	}
	raw, _ := json.Marshal(values)
	if len(raw) > 24<<10 {
		return errors.New("账号凭据总长度过长")
	}
	return nil
}
func expand(s, day string, credentials map[string]string) string {
	return variablePattern.ReplaceAllStringFunc(s, func(v string) string {
		if v == "{{date}}" {
			return day
		}
		return credentials[strings.TrimSuffix(strings.TrimPrefix(v, "{{credentials."), "}}")]
	})
}
func walkJSON(v any, replace func(string) (string, error), depth int) (any, error) {
	if depth > 32 {
		return nil, errors.New("JSON 请求体嵌套过深")
	}
	switch x := v.(type) {
	case string:
		return replace(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, item := range x {
			if strings.Contains(key, "{{") || strings.Contains(key, "}}") {
				return nil, errors.New("JSON 字段名称不支持模板变量")
			}
			next, err := walkJSON(item, replace, depth+1)
			if err != nil {
				return nil, err
			}
			out[key] = next
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			next, err := walkJSON(item, replace, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = next
		}
		return out, nil
	default:
		return v, nil
	}
}

// Prepare renders an exact request without sending it. Header/query/body values
// are encoded independently; neither the host nor the path is templated.
func (c Config) Prepare(ctx context.Context, base, day string, credentials map[string]string, r Request) (*http.Request, error) {
	if err := c.ValidateCredentials(credentials, false); err != nil {
		return nil, err
	}
	return r.build(ctx, base, c.Headers, func(s string) string { return expand(s, day, credentials) })
}

// ValidateEndpoint checks a GET or POST request whose variables have already
// been bound. It shares the path, header and payload restrictions of Custom.
func (r *Request) ValidateEndpoint() error {
	return r.validate(true, nil)
}

// PrepareEndpoint encodes bound values literally, without a second template pass.
func (r Request) PrepareEndpoint(ctx context.Context, base string) (*http.Request, error) {
	return r.build(ctx, base, nil, func(s string) string { return s })
}

func (r Request) build(ctx context.Context, base string, common map[string]string, render func(string) string) (*http.Request, error) {
	u, err := url.Parse(base + r.Path)
	if err != nil {
		return nil, errors.New("请求地址无效")
	}
	q := url.Values{}
	for key, value := range r.Query {
		q.Set(key, render(value))
	}
	u.RawQuery = q.Encode()
	var raw []byte
	typ := ""
	switch r.BodyType {
	case "json":
		v, err := checkinrule.Decode(r.JSON)
		if err != nil {
			return nil, errors.New("JSON 模板无效")
		}
		v, err = walkJSON(v, func(s string) (string, error) { return render(s), nil }, 0)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(v)
		if err != nil {
			return nil, errors.New("JSON 模板无效")
		}
		typ = "application/json"
	case "form":
		form := url.Values{}
		for key, value := range r.Form {
			form.Set(key, render(value))
		}
		raw = []byte(form.Encode())
		typ = "application/x-www-form-urlencoded"
	}
	if len(raw) > 256<<10 || len(u.RawQuery) > 64<<10 {
		return nil, errors.New("请求参数过长")
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("请求地址无效")
	}
	for _, headers := range []map[string]string{common, r.Headers} {
		for key, value := range headers {
			value = render(value)
			if !validHeaderValue(value) {
				return nil, errors.New("凭据不能用于该请求头")
			}
			req.Header.Set(key, value)
		}
	}
	if typ != "" {
		req.Header.Set("Content-Type", typ)
	}
	return req, nil
}

func SafeValue(value *string, credentials map[string]string) *string {
	if value == nil {
		return nil
	}
	for _, secret := range credentials {
		if secret != "" && (*value == secret || len(secret) >= 4 && strings.Contains(*value, secret)) {
			return nil
		}
	}
	return value
}

func validHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}
func validHeaderValue(s string) bool {
	for _, r := range s {
		if r < 32 && r != '\t' || r == 127 {
			return false
		}
	}
	return true
}
