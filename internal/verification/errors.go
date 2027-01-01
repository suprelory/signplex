package verification

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"

	"signplex/internal/checkinrule"
)

var errorPattern = regexp.MustCompile(`^([1-5][0-9]{2}:)?[A-Za-z0-9_.-]{1,80}$`)

var allowedResults = map[string]bool{
	"invalid_task": true, "task_not_found": true, "proxy_required": true, "clearance_failed": true,
	"platform_timeout": true, "task_expired": true, "unsolvable": true, "key_invalid": true,
	"insufficient_balance": true, "platform_busy": true, "platform_unavailable": true,
	"account_disabled": true, "account_expired": true, "rate_limit": true, "daily_limit": true,
	"rpm_limit": true, "concurrency_limit": true, "site_failure_limit": true, "forbidden": true,
	"business_error": true,
}

var commonErrors = map[string]string{
	"ERROR_KEY_DOES_NOT_EXIST": "key_invalid", "ERROR_ZERO_BALANCE": "insufficient_balance",
	"ERROR_NO_SLOT_AVAILABLE": "platform_busy", "ERROR_CAPTCHA_UNSOLVABLE": "unsolvable",
	"ERROR_WRONG_CAPTCHA_ID": "task_expired", "ERROR_TASK_NOT_FOUND": "task_expired",
	"ERROR_INVALID_TASK_DATA": "invalid_task", "ERROR_TASK_NOT_SUPPORTED": "invalid_task",
}

// Only error codes share a lookup between numbers and strings. Success
// conditions still use typed JSON comparisons.
func (c Config) errorCode(root any, status int) string {
	value, _ := checkinrule.Field(root, c.ErrorField)
	code, _ := value.(string)
	if number, ok := value.(json.Number); ok {
		var valid bool
		if code, valid = checkinrule.Decimal(number); !valid {
			code = number.String()
		}
	}
	if code == "0" && status/100 == 2 && c.Errors["0"] == "" && c.Errors[strconv.Itoa(status)+":0"] == "" {
		return ""
	}
	return code
}

func (c Config) failure(status int, code string) Outcome {
	o := Outcome{HTTP: status}
	if status/100 == 3 {
		o.Code = "redirect"
		return o
	}
	o.Code = c.Errors[strconv.Itoa(status)+":"+code]
	if o.Code == "" && status != http.StatusTooManyRequests {
		o.Code = c.Errors[code]
		if o.Code == "" {
			o.Code = commonErrors[code]
		}
	}
	if o.Code != "" {
		// Custom error strings may contain private data. Only well-known
		// literal codes may appear in diagnostic logs.
		switch code {
		case "ERROR_WRONG_PAGEURL", "ERROR_PROXY_REQUIRED", "ERROR_CF_CLEARANCE_FAILED", "ERROR_TIMEOUT",
			"ERROR_DAILY_LIMIT", "ERROR_RATE_LIMIT", "ERROR_CONCURRENCY_LIMIT", "ERROR_TOO_MUCH_REQUESTS",
			"ERROR_TASKID_INVALID", "ERROR_KEY_DENIED_ACCESS", "ERROR_ACCOUNT_EXPIRED", "ERROR_SERVICE_UNAVAILABLE", "ERROR_SERVICE_UNAVALIABLE":
			o.UpstreamCode = code
		default:
			if commonErrors[code] != "" {
				o.UpstreamCode = code
			}
		}
		return o
	}
	switch {
	case status == 401:
		o.Code = "key_invalid"
	case status == 403:
		o.Code = "forbidden"
	case status == 402:
		o.Code = "insufficient_balance"
	case status == 429:
		o.Code = "rate_limit"
	case status == 404:
		o.Code = "endpoint_not_found"
	case status >= 500:
		o.Code = "platform_unavailable"
	case status/100 == 2:
		o.Code = "business_error"
	default:
		o.Code = "http_error"
	}
	return o
}
