package anyrouter

import (
	"strings"
	"testing"
)

func TestParseCredential(t *testing.T) {
	for _, input := range []string{"session=abc==", "Cookie: session=abc", "session=="} {
		c, err := ParseCredential(input)
		if err != nil || len(c.Cookies) != 1 || c.Cookies[0].Name != "session" {
			t.Errorf("incorrect format for %q: %v", input, err)
		}
	}
	for _, input := range []string{"", "Bearer ", "Bearer x y", "Bearer session=abc", "session=", "Cookie: opaque",
		"opaque-token", "Bearer abc==", "token=foo", "session=foo; acw_sc__v2=bar", "session=foo; user_id=7",
		"Set-Cookie: session=x", "Bearer a\r\nX: 1", "abc\n", "session=a; session=b", strings.Repeat("x", 16385)} {
		if _, err := ParseCredential(input); err == nil {
			t.Error("accepted an invalid credential")
		}
	}
}
