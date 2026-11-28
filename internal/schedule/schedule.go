package schedule

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

type Plan struct {
	cron.Schedule
	Zone         *time.Location
	delayMinutes int
	draw         func(int) int
}

func Parse(expr, zone string, delayMinutes int) (Plan, error) {
	if delayMinutes < 0 {
		return Plan{}, fmt.Errorf("随机延迟窗口不能为负数")
	}
	if int64(delayMinutes) > math.MaxInt64/int64(time.Minute) {
		return Plan{}, fmt.Errorf("随机延迟窗口超出支持的时间范围")
	}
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
	return Plan{Schedule: s, Zone: loc, delayMinutes: delayMinutes, draw: rand.IntN}, nil
}

func (p Plan) NextUnix(now time.Time) (int64, error) {
	t := p.Next(now)
	if t.IsZero() {
		return 0, fmt.Errorf("计划没有可到达的执行时间")
	}
	return t.Unix(), nil
}

// DelayedUnix draws an independent whole-minute delay for one account's cron occurrence.
func (p Plan) DelayedUnix(base int64) int64 {
	if p.delayMinutes == 0 {
		return base
	}
	delay := time.Duration(p.draw(p.delayMinutes+1)) * time.Minute
	return time.Unix(base, 0).Add(delay).Unix()
}

type Slot struct {
	Base int64
	Due  int64
}

func (p Plan) nextSlot(after time.Time) (Slot, error) {
	base, err := p.NextUnix(after)
	if err != nil {
		return Slot{}, err
	}
	return Slot{Base: base, Due: p.DelayedUnix(base)}, nil
}

// Advance is called only when the stored due time has arrived. After downtime,
// keep today's first draw if it is still ahead, even if its cron time has passed.
func (p Plan) Advance(now time.Time, due int64) (run bool, next Slot, err error) {
	local := now.In(p.Zone)
	if time.Unix(due, 0).In(p.Zone).Format(time.DateOnly) != local.Format(time.DateOnly) {
		year, month, day := local.Date()
		start := time.Date(year, month, day, 0, 0, 0, 0, p.Zone)
		// A forward clock change at midnight can place time.Date on the previous date.
		if start.Day() != day {
			_, start = start.ZoneBounds()
		}
		first, err := p.nextSlot(start.Add(-time.Nanosecond))
		if err != nil || first.Due > now.Unix() {
			return false, first, err
		}
	}
	next, err = p.nextSlot(now)
	return err == nil, next, err
}
