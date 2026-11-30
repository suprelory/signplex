package anyrouter

import (
	"strings"
	"testing"
)

func TestParseAccessToken(t *testing.T) {
	for _, raw := range []string{"access-secret==", "Bearer access-secret==", " bearer access-secret== "} {
		credential, err := ParseAccessToken(raw)
		if err != nil || credential.Token != "access-secret==" {
			t.Fatal("valid access token was not normalized", err)
		}
	}
	for _, raw := range []string{"", "Bearer ", "Bearer x y", "secret\r\n", "secret\t", strings.Repeat("x", 8193)} {
		if _, err := ParseAccessToken(raw); err == nil {
			t.Fatal("accepted invalid token")
		}
	}
}
