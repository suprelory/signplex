package anyrouter

import (
	"encoding/base64"
	"strings"
	"testing"

	"signplex/internal/acw"
)

// Reduced protocol fixture from https://github.com/suprelory/octopus-plus.
// The seed is carried in an obfuscated string table in the original page.
const challengeArgument = "B8B78DDA1D5CD2598AAEE9DD6975913AA490BAE3"
const challengeMapping = "[0xf,0x23,0x1d,0x18,0x21,0x10,0x1,0x26,0xa,0x9,0x13,0x1f,0x28,0x1b,0x16,0x17,0x19,0xd,0x6,0xb,0x27,0x12,0x14,0x8,0xe,0x15,0x20,0x1a,0x2,0x1e,0x7,0x4,0x11,0x5,0x3,0x1c,0x22,0x25,0xc,0x24]"
const challengeSeed = "mZaWmde3nJaWmdG1nJaWnJa2mtuWmtuZmZaWmZy5mdaYnZGWmdm3nq"
const challengeAnswer = "699dbedad126579b6bc0ebb91eaae8d7af3548b5"

func shieldHTML() string {
	return "<html><script>var arg1='" + challengeArgument + "';var m=" + challengeMapping +
		";var table=['unrelated','" + challengeSeed + "'];var v=parseInt(u,16)^parseInt(p,16);document.cookie='acw_sc__v2='+v;</script></html>"
}

func TestACWChallenge(t *testing.T) {
	html := shieldHTML()
	if got := acw.Solve([]byte(html)); got != challengeAnswer {
		t.Fatalf("obfuscated challenge: %q", got)
	}
	encoding := base64.NewEncoding("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/").WithPadding(base64.NoPadding)
	seed, err := encoding.DecodeString(challengeSeed)
	if err != nil {
		t.Fatal(err)
	}
	plain := strings.Replace(html, challengeSeed, string(seed), 1)
	if got := acw.Solve([]byte(plain)); got != challengeAnswer {
		t.Fatalf("plain challenge: %q", got)
	}
	for name, bad := range map[string]string{
		"missing argument":  strings.Replace(html, "arg1", "arg2", 1),
		"two arguments":     html + "var arg1='" + challengeArgument + "';",
		"duplicate mapping": strings.Replace(html, "0x12,0x14", "0x12,0x27", 1),
		"ambiguous mapping": html + challengeMapping,
		"two seeds":         html + "'1111111111111111111111111111111111111111'",
		"unknown seed":      strings.Replace(html, challengeSeed, "unknown", 1),
		"missing XOR":       strings.ReplaceAll(html, "^", "+"),
		"oversized":         html + strings.Repeat("x", 256<<10),
	} {
		t.Run(name, func(t *testing.T) {
			if acw.Solve([]byte(bad)) != "" {
				t.Fatal("accepted unsupported or ambiguous challenge")
			}
		})
	}
}
