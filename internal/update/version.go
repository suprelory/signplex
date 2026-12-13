package update

import (
	"net/url"
	"strconv"
	"strings"
)

const DefaultRepository = "suprelory/SignPlex"

type prereleasePart struct {
	text    string
	num     uint64
	numeric bool
}

// Version represents a parsed semantic version (vMAJOR.MINOR.PATCH[-prerelease][+build]).
type Version struct {
	Major      uint64
	Minor      uint64
	Patch      uint64
	Prerelease bool
	pre        []prereleasePart
}

// ParseVersion parses a semantic version tag such as "0.3.6", "v0.3.6", or "v0.4.0-rc.1".
// Development placeholders ("dev", "0.0.0", "v0.0.0") and non-semver strings return ok=false.
func ParseVersion(raw string) (Version, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Version{}, false
	}
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	// Strip build metadata (+...)
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		meta := s[plus+1:]
		if meta == "" || !validMeta(meta) {
			return Version{}, false
		}
		s = s[:plus]
	}
	var preStr string
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		preStr = s[dash+1:]
		if preStr == "" {
			return Version{}, false
		}
		s = s[:dash]
	}
	core := strings.Split(s, ".")
	if len(core) != 3 {
		return Version{}, false
	}
	major, ok := parseUint(core[0])
	if !ok {
		return Version{}, false
	}
	minor, ok := parseUint(core[1])
	if !ok {
		return Version{}, false
	}
	patch, ok := parseUint(core[2])
	if !ok {
		return Version{}, false
	}
	if major == 0 && minor == 0 && patch == 0 {
		return Version{}, false
	}
	v := Version{Major: major, Minor: minor, Patch: patch}
	if preStr != "" {
		parts := strings.Split(preStr, ".")
		v.pre = make([]prereleasePart, 0, len(parts))
		for _, part := range parts {
			if part == "" || !validIdentifier(part) {
				return Version{}, false
			}
			if n, isNum := parseUint(part); isNum {
				v.pre = append(v.pre, prereleasePart{text: part, num: n, numeric: true})
			} else {
				v.pre = append(v.pre, prereleasePart{text: strings.ToLower(part)})
			}
		}
		v.Prerelease = true
	}
	return v, true
}

func parseUint(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

func validIdentifier(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-') {
			return false
		}
	}
	return true
}

func validMeta(s string) bool {
	parts := strings.Split(s, ".")
	for _, part := range parts {
		if part == "" || !validIdentifier(part) {
			return false
		}
	}
	return true
}

// Compare compares two parsed semantic versions according to SemVer 2.0 precedence.
// Returns -1 if v < other, 0 if equal, 1 if v > other.
func (v Version) Compare(other Version) int {
	if v.Major != other.Major {
		return cmpUint(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return cmpUint(v.Minor, other.Minor)
	}
	if v.Patch != other.Patch {
		return cmpUint(v.Patch, other.Patch)
	}
	if !v.Prerelease && !other.Prerelease {
		return 0
	}
	if !v.Prerelease {
		return 1
	}
	if !other.Prerelease {
		return -1
	}
	limit := min(len(v.pre), len(other.pre))
	for i := range limit {
		a, b := v.pre[i], other.pre[i]
		switch {
		case a.numeric && b.numeric:
			if a.num != b.num {
				return cmpUint(a.num, b.num)
			}
		case a.numeric != b.numeric:
			if a.numeric {
				return -1
			}
			return 1
		default:
			if a.text != b.text {
				if a.text < b.text {
					return -1
				}
				return 1
			}
		}
	}
	return cmpUint(uint64(len(v.pre)), uint64(len(other.pre)))
}

func cmpUint(a, b uint64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// CompareVersions parses and compares two raw version strings.
func CompareVersions(left, right string) (int, bool) {
	a, ok := ParseVersion(left)
	if !ok {
		return 0, false
	}
	b, ok := ParseVersion(right)
	if !ok {
		return 0, false
	}
	return a.Compare(b), true
}

// FormatDisplay normalizes a raw build version for UI display.
// Semantic versions without a leading "v" receive one (e.g. "0.3.6" -> "v0.3.6").
func FormatDisplay(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "dev"
	}
	if _, ok := ParseVersion(trimmed); ok {
		if trimmed[0] == 'v' {
			return trimmed
		}
		if trimmed[0] == 'V' {
			return "v" + trimmed[1:]
		}
		return "v" + trimmed
	}
	return trimmed
}

func ReleasesPageURL(repo string) string {
	if repo == "" {
		repo = DefaultRepository
	}
	return "https://github.com/" + repo + "/releases"
}

func ReleaseTagURL(repo, tag string) string {
	if repo == "" {
		repo = DefaultRepository
	}
	return "https://github.com/" + repo + "/releases/tag/" + url.PathEscape(tag)
}
