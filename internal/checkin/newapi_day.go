package checkin

import (
	"strconv"
	"time"

	"signplex/internal/newapi"
)

// NewAPIDay is stored in the run's adapter-specific verify_config. The
// timestamps bound an observed change in checked_in_today, not a timezone.
type NewAPIDay struct {
	Waiting         bool   `json:"waiting,omitempty"`
	LastSignedAt    int64  `json:"last_signed_at,omitempty"`
	FirstUnsignedAt int64  `json:"first_unsigned_at,omitempty"`
	RecordOnly      bool   `json:"record_only,omitempty"`
	LaterDay        string `json:"later_day,omitempty"`
}

func previousDay(target, remote string) bool {
	day, err := time.Parse(time.DateOnly, target)
	return err == nil && remote == day.AddDate(0, 0, -1).Format(time.DateOnly)
}

// Only an explicit previous-day receipt can open a second submission.
// Waiting is consumed atomically when the next POST is registered.
func (r Run) canResumeNewAPI() bool {
	return r.NewAPIDay != nil && r.NewAPIDay.Waiting && r.State != "submitting" && r.State != "expired" &&
		(r.version == nil || previousDay(r.Day, r.RemoteDay) && r.NewAPIDay.LastSignedAt != 0)
}

func (j *claim) prepareNewAPI(mode string, past bool) {
	// Older versions stranded unsubmitted prechecks in read-only recovery.
	if j.NewAPIDay == nil && j.version == nil && (j.State == "verifying" || j.State == "unknown") &&
		(j.Reason == "date_mismatch" || j.Reason == "no_record") {
		if mode == "verify" && j.State == "unknown" {
			j.restore = j.State
			return
		}
		j.NewAPIDay = &NewAPIDay{Waiting: true}
	}
	if mode == "verify" && j.NewAPIDay != nil && j.NewAPIDay.Waiting &&
		(j.State == "unknown" || j.State == "failed" || j.State == "needs_action" || j.State == "expired") {
		j.restore = j.State
	}
	if j.NewAPIDay != nil && j.NewAPIDay.LaterDay != "" {
		j.verify = true
	} else if mode != "verify" && !past && j.canResumeNewAPI() && (j.version == nil || *j.version == j.account.Version) {
		j.verify = false
	}
}

func missingRecordDetail(status newapi.Status, day string) string {
	if !status.Monthly {
		return "data.checked_in 仍为 false"
	}
	return "data.stats.checked_in_today = " + strconv.FormatBool(status.Today) + "，data.stats.records 中没有 " + day + " 的记录"
}

// Once a dated receipt or the monthly records contradict the daily flag,
// a bare daily boolean can neither confirm the target day nor permit a POST.
func (w Runner) checkNewAPIDay(j *claim, status newapi.Status, loc *time.Location) result {
	now := w.Now()
	local := now.In(loc)
	current := local.Format(time.DateOnly) == j.Day
	if status.Monthly && status.Match != nil {
		if current && !status.Today {
			if j.NewAPIDay == nil {
				j.NewAPIDay = &NewAPIDay{}
			}
			j.NewAPIDay.RecordOnly = true
		}
		return result{}
	}
	if current && status.LaterDay != "" {
		j.NewAPIDay = &NewAPIDay{LaterDay: status.LaterDay}
	}
	if j.restore != "" && j.NewAPIDay != nil && j.NewAPIDay.Waiting {
		return result{state: j.restore, reason: j.priorReason, http: status.HTTP}
	}
	if status.Monthly && status.Today && j.NewAPIDay == nil && (j.version != nil || !j.verify) {
		// An unresolved write still needs dated evidence, but is never retried.
		j.NewAPIDay = &NewAPIDay{Waiting: j.version == nil}
	}
	d := j.NewAPIDay
	if d != nil && d.LaterDay != "" {
		return result{state: "needs_action", reason: "date_mismatch", http: status.HTTP, detail: "原站已有晚于目标日的签到记录 " + d.LaterDay + "，请核对站点时区"}
	}
	if d == nil || !d.Waiting {
		if !j.verify && status.Monthly && status.Today {
			return result{state: "needs_action", reason: "date_mismatch", http: status.HTTP, detail: missingTodayRecord}
		}
		if !status.Monthly && (j.RemoteDay != "" || d != nil) {
			return w.readFailure(*j, &newapi.Failure{Code: "date_mismatch", HTTP: status.HTTP, Detail: "原站仅返回 data.checked_in，无法核对日期冲突"})
		}
		return result{}
	}
	o := result{state: "verifying", reason: "no_record", http: status.HTTP, tries: 1, detail: missingRecordDetail(status, j.Day)}
	if !current {
		o.state, o.reason = "expired", "past_day"
		return o
	}
	if !status.Monthly {
		o.detail = "原站仅返回 data.checked_in，无法核对日期冲突"
	} else if status.Today {
		d.LastSignedAt, d.FirstUnsignedAt = now.Unix(), 0
		if j.version == nil {
			o.reason = "date_mismatch"
		}
	} else if d.LastSignedAt != 0 && d.FirstUnsignedAt == 0 {
		d.FirstUnsignedAt = now.Unix()
	}
	if !j.verify && status.Monthly && !status.Today {
		return result{}
	}
	// Never postpone a scheduled check on an early manual read.
	next := now.Add(15 * time.Minute)
	if status.Monthly && d.FirstUnsignedAt != 0 {
		next = now.Add(time.Minute)
	}
	midnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
	at := min(next.Unix(), midnight.Unix())
	if j.NextTry != nil && *j.NextTry > now.Unix() {
		at = min(at, *j.NextTry)
	}
	o.next = &at
	return o
}
