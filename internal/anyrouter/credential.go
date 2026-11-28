package anyrouter

import (
	"errors"
	"regexp"
	"strings"

	"signplex/internal/routersession"
)

const (
	CookieAuth = "cookie"
	BearerAuth = "bearer"
)

type Credential struct {
	Bearer  string
	Cookies routersession.State
}

// RFC 6750 permits trailing "=" padding in an opaque bearer token.
var bearerSyntax = regexp.MustCompile(`^[a-zA-Z0-9._~+/\-]+=*$`)

func ParseCredential(raw string) (Credential, error) {
	value := strings.Trim(raw, " ")
	invalid := errors.New("请输入单行 Access Token 或 Cookie，例如 session=…")
	if len(raw) > 16384 || strings.IndexFunc(raw, func(r rune) bool { return r < 32 || r >= 127 }) >= 0 {
		return Credential{}, invalid
	}
	prefix, rest, _ := strings.Cut(value, " ")
	if strings.EqualFold(prefix, "Bearer") {
		value = strings.TrimLeft(rest, " ")
	} else if !bearerSyntax.MatchString(value) || isSessionCookie(value) {
		state, err := routersession.ImportCookie(value)
		if err != nil {
			return Credential{}, invalid
		}
		return Credential{Cookies: state}, nil
	}
	if !bearerSyntax.MatchString(value) {
		return Credential{}, invalid
	}
	return Credential{Bearer: value}, nil
}

// A session cookie can itself have a value made entirely of base64 padding.
func isSessionCookie(value string) bool {
	name, _, ok := strings.Cut(value, "=")
	if !ok {
		return false
	}
	switch strings.ToLower(name) {
	case "session", "token", "auth_token", "access_token", "jwt", "jwt_token":
		return true
	}
	return false
}
