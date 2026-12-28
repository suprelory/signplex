package api

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
	"signplex/internal/store"
)

type siteView struct {
	service.Site
	Accounts     []service.Account `json:"accounts"`
	Today        map[string]string `json:"today"`
	TodayRunIDs  map[string]int64  `json:"today_run_ids,omitempty"`
	TodayRetries map[string]int64  `json:"today_retries,omitempty"`
}

// activity counts a day's runs by the tone of their status tag. The remainder
// of Total is still in progress.
type activity struct {
	Total     int `json:"total"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Attention int `json:"attention"`
}
type systemInfo struct {
	Version    string `json:"version"`
	RawVersion string `json:"raw_version"`
	StartedAt  int64  `json:"started_at"`
}

type overview struct {
	System   systemInfo                        `json:"system"`
	Balances map[string]service.AccountBalance `json:"balances"`
	AsOf     int64                             `json:"as_of"`
	Sites    []siteView                        `json:"sites"`
	Activity [7]activity                       `json:"activity"`
	Proxies  []service.Proxy                   `json:"proxies"`
}

func (s server) overview(w http.ResponseWriter, r *http.Request) {
	v, err := s.snapshot(r.Context())
	s.result(w, r, 200, v, err)
}

func (s server) snapshot(ctx context.Context) (overview, error) {
	now := s.runner.Now()
	result := overview{System: s.system, AsOf: now.Unix()}
	err := s.runner.Read(ctx, func(tx *sql.Tx) error {
		return result.load(ctx, tx, now)
	})
	return result, err
}

func (o *overview) load(ctx context.Context, q store.Queryer, now time.Time) error {
	var err error
	o.Balances, err = service.BalanceSnapshots(ctx, q)
	if err != nil {
		return err
	}
	o.Proxies, err = service.Proxies(ctx, q)
	if err != nil {
		return err
	}
	sites, err := service.Sites(ctx, q)
	if err != nil {
		return err
	}
	o.Sites = make([]siteView, len(sites))
	if len(sites) == 0 {
		return nil
	}
	accounts, err := service.AccountsBySite(ctx, q)
	if err != nil {
		return err
	}
	byID := make(map[string]*siteView, len(sites))
	weeks := make(map[string]map[string]int)
	var first, last string
	for i, site := range sites {
		view := &o.Sites[i]
		*view = siteView{Site: site, Accounts: accounts[site.ID], Today: map[string]string{}, TodayRunIDs: map[string]int64{}, TodayRetries: map[string]int64{}}
		if view.Accounts == nil {
			view.Accounts = []service.Account{}
		}
		byID[site.ID] = view
		if weeks[site.Timezone] != nil {
			continue
		}
		loc, err := time.LoadLocation(site.Timezone)
		if err != nil {
			return err
		}
		today := now.In(loc)
		days := make(map[string]int, 7)
		for j := range 7 {
			date := today.AddDate(0, 0, j-6).Format(time.DateOnly)
			days[date] = j
			if first == "" || date < first {
				first = date
			}
			last = max(last, date)
		}
		weeks[site.Timezone] = days
	}

	// Across the date line the union may span nine days. Count only dates
	// in the owning site's local week, including after a timezone change.
	rows, err := q.QueryContext(ctx, `SELECT a.site_id,r.id,r.account_id,r.target_day,r.state,r.next_try_at,
		CASE WHEN s.kind='new-api' AND r.state='verifying' AND r.next_try_at IS NOT NULL
			THEN json_extract(r.verify_config,'$.waiting') IS 1 ELSE 0 END
		FROM runs r JOIN accounts a ON a.id=r.account_id JOIN sites s ON s.id=a.site_id
		WHERE r.target_day BETWEEN ? AND ?`, first, last)
	if err != nil {
		return err
	}
	defer rows.Close()
	var siteID string
	var run checkin.Run
	var waitingNewAPI bool
	for rows.Next() {
		if err := rows.Scan(&siteID, &run.ID, &run.AccountID, &run.Day, &run.State, &run.NextTry, &waitingNewAPI); err != nil {
			return err
		}
		view := byID[siteID]
		i, ok := weeks[view.Timezone][run.Day]
		if !ok {
			continue
		}
		day := &o.Activity[i]
		day.Total++
		retrying := view.Kind == "custom-http" && run.State == "failed" && run.NextTry != nil
		switch {
		case run.Complete():
			day.Completed++
		case run.State == "failed" && !retrying:
			day.Failed++
		case run.State == "needs_action" || run.State == "unknown" || run.State == "expired":
			day.Attention++
		}
		if i == 6 {
			view.Today[run.AccountID] = run.State
			view.TodayRunIDs[run.AccountID] = run.ID
			if retrying || waitingNewAPI {
				view.TodayRetries[run.AccountID] = *run.NextTry
			}
		}
	}
	return rows.Err()
}
