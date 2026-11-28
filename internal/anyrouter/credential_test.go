package anyrouter

import (
	"strings"
	"testing"
)

func TestParseCredential(t *testing.T) {
	for _, tc := range []struct {
		input, bearer string
		cookies       int
	}{
		{"opaque-token", "opaque-token", 0},
		{"abc.def-123_456", "abc.def-123_456", 0},
		{"abc+/==", "abc+/==", 0},
		{"bEaReR  abc== ", "abc==", 0},
		{"session=abc==", "", 1},
		{"token=foo; theme=dark", "", 2},
		{"Cookie: preference==", "", 1},
		{"session==", "", 1},
	} {
		c, err := ParseCredential(tc.input)
		if err != nil || c.Bearer != tc.bearer || len(c.Cookies) != tc.cookies {
			t.Errorf("incorrect format for %q: %v", tc.input, err)
		}
	}
	for _, input := range []string{"", "Bearer ", "Bearer x y", "Bearer session=abc", "session=", "Cookie: opaque",
		"Set-Cookie: session=x", "Bearer a\r\nX: 1", "abc\n", "session=a; session=b", strings.Repeat("x", 16385)} {
		if _, err := ParseCredential(input); err == nil {
			t.Error("accepted an invalid credential")
		}
	}
}
