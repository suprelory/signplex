package anyrouter

import (
	"errors"
	"strings"
)

type Credential struct {
	Token string
}

func ParseAccessToken(raw string) (Credential, error) {
	if strings.ContainsAny(raw, "\r\n\t") {
		return Credential{}, errors.New("访问令牌含无效字符")
	}
	raw = strings.TrimSpace(raw)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "Bearer ") {
		raw = strings.TrimSpace(raw[7:])
	}
	if raw == "" || strings.EqualFold(raw, "Bearer") || len(raw) > 8192 || strings.IndexFunc(raw, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return Credential{}, errors.New("请填写个人设置中的 Access Token")
	}
	return Credential{Token: raw}, nil
}
