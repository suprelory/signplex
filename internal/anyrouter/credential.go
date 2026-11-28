package anyrouter

import (
	"errors"
	"strings"

	"signplex/internal/routersession"
)

const (
	CookieAuth = "cookie"
	BearerAuth = "bearer" // Legacy database value; these accounts must replace their credentials.
)

type Credential struct {
	Cookies routersession.State
}

func ParseCredential(raw string) (Credential, error) {
	invalid := errors.New("请填写 Cookie，格式为 session=xxx；防护 Cookie 由系统自动获取")
	if len(raw) > 16384 || strings.IndexFunc(raw, func(r rune) bool { return r < 32 || r >= 127 }) >= 0 {
		return Credential{}, invalid
	}
	state, err := routersession.ImportCookie(raw)
	if err != nil || len(state) != 1 || state[0].Name != "session" || state[0].Value == "" {
		return Credential{}, invalid
	}
	return Credential{Cookies: state}, nil
}
