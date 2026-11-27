package schedule

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

type Plan struct {
	cron.Schedule
	Zone *time.Location
}

func Parse(expr, zone string) (Plan, error) {
	if zone == "" || zone == "Local" {
		return Plan{}, fmt.Errorf("请指定 IANA 时区")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Plan{}, fmt.Errorf("无效时区 %q", zone)
	}
	if len(strings.Fields(expr)) != 5 {
		return Plan{}, fmt.Errorf("cron 需要五个字段")
	}
	s, err := parser.Parse(expr)
	if err != nil {
		return Plan{}, fmt.Errorf("无效 cron: %w", err)
	}
	s.(*cron.SpecSchedule).Location = loc
	return Plan{s, loc}, nil
}

func (p Plan) NextUnix(now time.Time) (int64, error) {
	t := p.Next(now)
	if t.IsZero() {
		return 0, fmt.Errorf("计划没有可到达的执行时间")
	}
	return t.Unix(), nil
}

func (p Plan) DueToday(now time.Time) bool {
	local := now.In(p.Zone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, p.Zone)
	first := p.Next(day.Add(-time.Nanosecond))
	return !first.IsZero() && !first.After(now) && first.In(p.Zone).Format(time.DateOnly) == local.Format(time.DateOnly)
}
