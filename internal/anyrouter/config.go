package anyrouter

import "time"

const (
	Kind        = "anyrouter"
	ProfilePath = "/api/user/self"
	CheckinPath = "/api/user/checkin"
)

// QueryPath is also the exact target used to bind a Turnstile token.
func QueryPath(day string) string {
	target, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
	return CheckinPath + "?month=" + target.Format("2006-01")
}
