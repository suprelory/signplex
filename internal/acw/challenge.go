// Package acw parses the known acw_sc__v2 browser challenge without evaluating
// JavaScript returned by a remote server.
package acw

import (
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
)

// Protocol references: https://github.com/suprelory/octopus-plus and
// https://github.com/millylee/anyrouter-check-in.
var (
	acwArgument = regexp.MustCompile(`\b(?:var|let|const)\s+arg1\s*=\s*['"]([0-9a-fA-F]{40})['"]`)
	acwMapping  = regexp.MustCompile(`\[([\s,0-9a-fA-FxX]{79,512})\]`)
	acwString   = regexp.MustCompile(`['"]([A-Za-z0-9+/=]{40,128})['"]`)
)

// IsChallenge reports whether raw is an HTML page for the supported challenge.
func IsChallenge(raw []byte) bool {
	page := strings.ToLower(strings.TrimSpace(string(raw)))
	return strings.HasPrefix(page, "<") && strings.Contains(page, "acw_sc__v2")
}

// Solve returns the challenge cookie value, or an empty string when the page
// uses an unsupported or ambiguous variant.
func Solve(raw []byte) string {
	if len(raw) > 256<<10 {
		return ""
	}
	page := string(raw)
	if !strings.Contains(page, "acw_sc__v2") || !strings.Contains(page, "parseInt") || !strings.Contains(page, "^") {
		return ""
	}
	arguments := acwArgument.FindAllStringSubmatchIndex(page, 2)
	if len(arguments) != 1 {
		return ""
	}
	match := arguments[0]
	argument := page[match[2]:match[3]]
	var mapping []int
	for _, candidate := range acwMapping.FindAllStringSubmatch(page, -1) {
		parts := strings.Split(candidate[1], ",")
		if len(parts) != 40 {
			continue
		}
		permutation := make([]int, 0, 40)
		seen := [41]bool{}
		for _, part := range parts {
			part = strings.TrimSpace(part)
			base := 10
			if strings.HasPrefix(strings.ToLower(part), "0x") {
				part, base = part[2:], 16
			}
			n, err := strconv.ParseInt(part, base, 32)
			if err != nil || n < 1 || n > 40 || seen[n] {
				break
			}
			seen[n] = true
			permutation = append(permutation, int(n)-1)
		}
		if len(permutation) != 40 {
			continue
		}
		if mapping != nil {
			return "" // Ambiguous script: do not guess which permutation is used.
		}
		mapping = permutation
	}
	if mapping == nil {
		return ""
	}
	// Obfuscated variants store the hexadecimal seed in a rotated string table.
	// Decode table values directly; rotating the table does not alter the seed.
	page = page[:match[0]] + page[match[1]:]
	seeds := map[string]bool{}
	encoding := base64.NewEncoding("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/").WithPadding(base64.NoPadding)
	for _, item := range acwString.FindAllStringSubmatch(page, -1) {
		candidates := []string{item[1]}
		if decoded, err := encoding.DecodeString(strings.TrimRight(item[1], "=")); err == nil {
			candidates = append(candidates, string(decoded))
		}
		for _, candidate := range candidates {
			if len(candidate) == 40 {
				if _, err := hex.DecodeString(candidate); err == nil {
					seeds[strings.ToLower(candidate)] = true
				}
			}
		}
	}
	if len(seeds) != 1 {
		return ""
	}
	reordered := make([]byte, 40)
	for i, n := range mapping {
		reordered[i] = argument[n]
	}
	value, err := hex.DecodeString(string(reordered))
	if err != nil {
		return ""
	}
	for seed := range seeds {
		key, _ := hex.DecodeString(seed)
		for i := range value {
			value[i] ^= key[i]
		}
	}
	return hex.EncodeToString(value)
}
