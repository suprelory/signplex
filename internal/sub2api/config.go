// Package sub2api implements the panel session protocol and configurable check-in responses.
package sub2api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const Kind = "sub2api"

type Rule struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value,omitempty"`
}
type StatusRule struct {
	Field    string          `json:"field"`
	Signed   json.RawMessage `json:"signed_value"`
	Unsigned json.RawMessage `json:"unsigned_value"`
}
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
	if err := validatePath(c.StatusPath, true); err != nil {
		return fmt.Errorf("签到状态查询路径：%w", err)
	}
	if err := validatePath(c.SubmitPath, false); err != nil {
		return fmt.Errorf("执行签到路径：%w", err)
	}
	r := &c.StatusRule
	if r.Field == "" && r.Signed == nil && r.Unsigned == nil {
		r.Field = "data.checked_in_today"
	}
	if !validField(r.Field) {
		return errors.New("状态字段请使用点分路径，例如 data.checked")
	}
	if r.Signed == nil {
		r.Signed = json.RawMessage("true")
	}
	if r.Unsigned == nil {
		r.Unsigned = json.RawMessage("false")
	}
	yes, ok := scalar(r.Signed)
	no, ok2 := scalar(r.Unsigned)
	if !ok || !ok2 || equal(yes, no) {
		return errors.New("已签和未签的匹配值必须是不同的 JSON 标量")
	}
	if c.StatusSuccess == nil {
		c.StatusSuccess = &Rule{Field: "code", Value: json.RawMessage("0")}
	}
	if c.SubmitSuccess == nil {
		c.SubmitSuccess = &Rule{Field: "code", Value: json.RawMessage("0")}
	}
	for _, rule := range []*Rule{c.StatusSuccess, c.SubmitSuccess, c.Duplicate} {
		if rule == nil {
			continue
		}
		if rule.Field == "" && rule.Value == nil {
			continue
		}
		if _, ok := scalar(rule.Value); !ok || !validField(rule.Field) {
			return errors.New("响应条件需要点分字段路径和一个 JSON 标量")
		}
	}
	for _, f := range []string{c.DateField, c.RewardField, c.StatusRewardField} {
		if f != "" && !validField(f) {
			return errors.New("日期和奖励字段请使用点分路径，例如 data.reward")
		}
	}
	return nil
}

func validatePath(path string, date bool) error {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "#\\\r\n\t ") {
		return errors.New("请输入以单个 / 开头的站内路径")
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.Host != "" || u.IsAbs() {
		return errors.New("站内路径无效")
	}
	// Reject ambiguous encodings that a reverse proxy might decode a second time.
	if strings.ContainsAny(u.Path, "%\\{}") || strings.Contains(u.Path, "//") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return errors.New("部署路径无效")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return errors.New("路径不能包含相对目录")
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return errors.New("查询参数无效")
	}
	for k, vs := range q {
		if strings.ContainsAny(k, "{}") {
			return errors.New("查询参数名称无效")
		}
		for _, v := range vs {
			if strings.ContainsAny(v, "{}") && !(date && v == "{date}") {
				return errors.New("仅状态查询参数值支持 {date}")
			}
		}
	}
	return nil
}
func StatusPath(path, day string) string {
	prefix, raw, hasQuery := strings.Cut(path, "?")
	if !hasQuery {
		return path
	}
	values, _ := url.ParseQuery(raw) // validated at configuration time
	changed := false
	for _, items := range values {
		for i, v := range items {
			if v == "{date}" {
				items[i] = day
				changed = true
			}
		}
	}
	if !changed {
		return path
	}
	return prefix + "?" + values.Encode()
}

func validField(path string) bool {
	if path == "" || len(path) > 512 {
		return false
	}
	for _, part := range strings.Split(path, ".") {
		if part == "" || strings.ContainsAny(part, "/\\") || strings.IndexFunc(part, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
			return false
		}
	}
	return true
}
func field(root any, path string) (any, bool) {
	if path == "" {
		return nil, false
	}
	for _, k := range strings.Split(path, ".") {
		switch v := root.(type) {
		case map[string]any:
			var ok bool
			root, ok = v[k]
			if !ok {
				return nil, false
			}
		case []any:
			n, err := strconv.Atoi(k)
			if err != nil || n < 0 || n >= len(v) {
				return nil, false
			}
			root = v[n]
		default:
			return nil, false
		}
	}
	return root, root != nil
}

func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid JSON")
	}
	return value, nil
}
func scalar(raw json.RawMessage) (any, bool) {
	v, err := decode(raw)
	if err != nil {
		return nil, false
	}
	switch v.(type) {
	case string, bool:
		return v, true
	case json.Number:
		_, ok := decimal(v)
		return v, ok
	}
	return nil, false
}

// Bound decimal expansion and keep all significant digits, including large JSON integers.
var decimalPattern = regexp.MustCompile(`^(-?)(0|[1-9][0-9]*)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)

func decimal(v any) (string, bool) {
	var raw string
	switch n := v.(type) {
	case json.Number:
		raw = n.String()
	case string:
		raw = n
	default:
		return "", false
	}
	if len(raw) > 256 {
		return "", false
	}
	m := decimalPattern.FindStringSubmatch(raw)
	if m == nil {
		return "", false
	}
	exponent := 0
	if m[4] != "" {
		var err error
		exponent, err = strconv.Atoi(m[4])
		if err != nil || exponent < -256 || exponent > 256 {
			return "", false
		}
	}
	digits := m[2] + m[3]
	point := len(m[2]) + exponent
	if point <= 0 {
		digits = strings.Repeat("0", 1-point) + digits
		point = 1
	}
	if point > len(digits) {
		digits += strings.Repeat("0", point-len(digits))
	}
	whole := strings.TrimLeft(digits[:point], "0")
	if whole == "" {
		whole = "0"
	}
	frac := strings.TrimRight(digits[point:], "0")
	if frac != "" {
		whole += "." + frac
	}
	if whole != "0" {
		whole = m[1] + whole
	}
	return whole, true
}
func equal(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		left, l := decimal(x)
		right, r := decimal(y)
		return l && r && left == right
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false
}
func matches(root any, r *Rule) bool {
	if r == nil || r.Field == "" {
		return false
	}
	v, found := field(root, r.Field)
	want, ok := scalar(r.Value)
	return found && ok && equal(v, want)
}
func reward(root any, path string) *string {
	v, ok := field(root, path)
	if !ok {
		return nil
	}
	var text string
	switch x := v.(type) {
	case json.Number:
		text = x.String()
	case string:
		text = strings.TrimSpace(x)
	default:
		return nil
	}
	if text == "" || len(text) > 256 || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return nil
	}
	return &text
}
