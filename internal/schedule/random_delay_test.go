package schedule

import (
	"testing"
	"time"
)

func TestRandomDelayWindowAndRecovery(t *testing.T) {
	p, err := Parse("20 8 * * *", "Asia/Shanghai", 20)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 27, 8, 20, 0, 0, p.Zone)
	p.draw = func(int) int { return 0 }
	if got := p.DelayedUnix(base.Unix()); got != base.Unix() {
		t.Fatalf("zero-minute draw changed the base time: %d", got)
	}
	p.draw = func(n int) int {
		if n != 21 {
			t.Fatalf("20-minute window must have 21 possible offsets, got %d", n)
		}
		return n - 1
	}
	latest := base.Add(20 * time.Minute).Unix()
	stale := base.AddDate(0, 0, -3).Unix()
	run, slot, err := p.Advance(base.Add(5*time.Minute), stale)
	if err != nil || run || slot != (Slot{Base: base.Unix(), Due: latest}) {
		t.Fatalf("recovery inside today's window: run=%v slot=%+v err=%v", run, slot, err)
	}
	for _, previous := range []int64{slot.Due, stale} {
		run, next, err := p.Advance(time.Unix(latest, 0), previous)
		tomorrow := base.AddDate(0, 0, 1)
		if err != nil || !run || next.Base != tomorrow.Unix() || next.Due != tomorrow.Add(20*time.Minute).Unix() {
			t.Fatalf("due today: run=%v slot=%+v err=%v", run, next, err)
		}
	}
}

func TestDelayCrossesSiteMidnightAndDST(t *testing.T) {
	for _, tc := range []struct{ zone, cron, base, due string }{
		{"Asia/Shanghai", "55 23 * * *", "2026-11-27 23:55", "2026-11-28 00:15"},
		{"America/New_York", "55 1 * * *", "2026-03-08 01:55", "2026-03-08 03:15"},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			p, err := Parse(tc.cron, tc.zone, 20)
			if err != nil {
				t.Fatal(err)
			}
			p.draw = func(n int) int { return n - 1 }
			const layout = "2006-01-02 15:04"
			base, err := time.ParseInLocation(layout, tc.base, p.Zone)
			if err != nil {
				t.Fatal(err)
			}
			slot, err := p.nextSlot(base.Add(-time.Minute))
			now := time.Unix(slot.Due, 0)
			if err != nil || slot.Base != base.Unix() || now.In(p.Zone).Format(layout) != tc.due {
				t.Fatalf("wrong delayed time: %+v %v", slot, err)
			}
			run, next, err := p.Advance(now, slot.Due)
			if err != nil || !run || next.Base <= slot.Due {
				t.Fatalf("stored due time was skipped: %v %+v %v", run, next, err)
			}
		})
	}
}
