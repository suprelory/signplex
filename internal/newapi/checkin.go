package newapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const CheckinPath = "/api/user/checkin"

type fields map[string]json.RawMessage

// Diagnostics contain only schema paths and JSON types. Decoder errors can contain upstream values.
func field(raw json.RawMessage, path, expected string, dest any) error {
	if len(raw) == 0 {
		return fmt.Errorf("缺少 %s", path)
	}
	if raw[0] != 'n' && json.Unmarshal(raw, dest) == nil {
		return nil
	}
	kind := "数字"
	switch raw[0] {
	case '{':
		kind = "对象"
	case '[':
		kind = "数组"
	case '"':
		kind = "字符串"
	case 't', 'f':
		kind = "布尔值"
	case 'n':
		kind = "null"
	}
	return fmt.Errorf("%s 应为%s，收到%s", path, expected, kind)
}

func invalid(httpCode int, err error) *Failure {
	return &Failure{Code: "invalid_response", HTTP: httpCode, Detail: err.Error()}
}

type Record struct {
	Day    string
	Reward *int64
}

func datedRecord(data fields, path string, requireReward bool) (Record, error) {
	var r Record
	if err := field(data["checkin_date"], path+".checkin_date", "日期字符串", &r.Day); err != nil {
		return Record{}, err
	}
	if _, err := time.Parse(time.DateOnly, r.Day); err != nil {
		return Record{}, fmt.Errorf("%s.checkin_date 应为有效日期 YYYY-MM-DD", path)
	}
	reward := data["quota_awarded"]
	if requireReward || (reward != nil && string(reward) != "null") {
		if err := field(reward, path+".quota_awarded", "整数", &r.Reward); err != nil {
			return Record{}, err
		}
	}
	return r, nil
}

type Status struct {
	Today    bool
	Match    *Record // A monthly record, or a daily boolean observed within the target day.
	LaterDay string  // Latest dated record after the target, if present.
	Monthly  bool    // data.stats is present.
	Daily    bool    // data.checked_in is present. A response may contain both formats.
	Endpoint string
	HTTP     int
}

var (
	errStatusFields = errors.New("未找到 data.stats 或 data.checked_in 签到状态字段")
	errDailyDate    = errors.New("data.checked_in 只表示站点当日状态，无法核对目标日期")
)

// ParseStatus decodes the shared New API check-in data, including dated monthly
// records. Daily booleans are evidence only when read within the target day.
func ParseStatus(raw json.RawMessage, day string, current bool) (Status, error) {
	var s Status
	err := s.read(raw, day, current)
	return s, err
}

func (s *Status) read(raw json.RawMessage, day string, current bool) error {
	var data fields
	if raw == nil {
		return errStatusFields
	}
	if err := field(raw, "data", "对象", &data); err != nil {
		return err
	}
	stats, flat := data["stats"], data["checked_in"]
	s.Monthly, s.Daily = stats != nil, flat != nil
	var checked bool
	if flat != nil {
		if err := field(flat, "data.checked_in", "布尔值", &checked); err != nil {
			return err
		}
	}
	if stats == nil {
		if flat == nil {
			return errStatusFields
		}
		if !current {
			return errDailyDate
		}
		s.Today = checked
		if checked {
			s.Match = &Record{Day: day}
		}
		return nil
	}
	var monthly fields
	if err := field(stats, "data.stats", "对象", &monthly); err != nil {
		return err
	}
	if err := field(monthly["checked_in_today"], "data.stats.checked_in_today", "布尔值", &s.Today); err != nil {
		return err
	}
	var records []json.RawMessage
	if err := field(monthly["records"], "data.stats.records", "数组", &records); err != nil {
		return err
	}
	for _, rawRecord := range records {
		var entry fields
		if err := field(rawRecord, "data.stats.records[]", "对象", &entry); err != nil {
			return err
		}
		r, err := datedRecord(entry, "data.stats.records[]", false)
		if err != nil {
			return err
		}
		if r.Day == day {
			s.Match = &r
		} else if r.Day > day && r.Day > s.LaterDay {
			s.LaterDay = r.Day
		}
	}
	if current && flat != nil && (checked != s.Today || !checked && s.Match != nil) {
		return errors.New("data.checked_in 与 data.stats 的目标日签到状态冲突")
	}
	return nil
}

func (c *Client) Status(ctx context.Context, base string, credentials Credentials, day string, loc *time.Location, now func() time.Time) (Status, *Failure) {
	target, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return Status{}, &Failure{Code: "invalid_date"}
	}
	monthPath := CheckinPath + "?month=" + target.Format("2006-01")
	current := func() bool { return now().In(loc).Format(time.DateOnly) == day }
	var s Status
	for _, path := range []string{monthPath, CheckinPath} {
		startedToday := current()
		if path == CheckinPath && !startedToday {
			break
		}
		raw, httpCode, f := c.requestData(ctx, http.MethodGet, base+path, credentials)
		s = Status{Endpoint: path, HTTP: httpCode}
		if f != nil {
			return s, f
		}
		sameDay := startedToday && current()
		switch err := s.read(raw, day, sameDay); err {
		case nil:
			return s, nil
		case errStatusFields:
			if !sameDay {
				return s, invalid(httpCode, err)
			}
		case errDailyDate:
			return s, &Failure{Code: "date_mismatch", HTTP: httpCode, Detail: err.Error()}
		default:
			return s, invalid(httpCode, err)
		}
	}
	return s, invalid(s.HTTP, errStatusFields)
}

// A receipt without a date is evidence of acceptance only. The worker binds it
// to its submission window and requires an independent status read.
func (c *Client) Submit(ctx context.Context, base string, credentials Credentials, dailyStatus bool) (Record, int, *Failure) {
	raw, code, f := c.requestData(ctx, http.MethodPost, base+CheckinPath, credentials)
	if f != nil {
		return Record{}, code, f
	}
	var data fields
	if raw != nil && string(raw) != "null" {
		if err := field(raw, "data", "对象", &data); err != nil {
			return Record{}, code, invalid(code, err)
		}
	}
	if data["checkin_date"] != nil || data["quota_awarded"] != nil {
		r, err := datedRecord(data, "data", true)
		if err != nil {
			return Record{}, code, invalid(code, err)
		}
		return r, code, nil
	}
	var r Record
	if quota := data["quota"]; quota != nil {
		if err := field(quota, "data.quota", "整数", &r.Reward); err != nil {
			return Record{}, code, invalid(code, err)
		}
	} else if !dailyStatus {
		return Record{}, code, invalid(code, errors.New("回执缺少 data.checkin_date 和 data.quota"))
	}
	return r, code, nil
}
