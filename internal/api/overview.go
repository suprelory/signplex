package api

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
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
	result := overview{System: s.system, AsOf: now.Unix(), Sites: []siteView{}}
	tx, err := s.runner.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	result.Balances, err = service.BalanceSnapshots(ctx, tx)
	if err != nil {
		return result, err
	}
	result.Proxies, err = service.Proxies(ctx, tx)
	if err != nil {
		return result, err
	}
	sites, err := service.Sites(ctx, tx)
	if err != nil {
		return result, err
	}
	for _, site := range sites {
		accounts, err := service.Accounts(ctx, tx, site.ID)
		if err != nil {
			return result, err
		}
		loc, err := time.LoadLocation(site.Timezone)
		if err != nil {
			return result, err
		}
		today := now.In(loc)
		days := make(map[string]int, 7)
		for i := range 7 {
			days[today.AddDate(0, 0, i-6).Format(time.DateOnly)] = i
		}
		rows, err := tx.QueryContext(ctx, `SELECT r.id,r.account_id,r.target_day,r.state,r.next_try_at,
			CASE WHEN ?='new-api' AND r.state='verifying' AND r.next_try_at IS NOT NULL
				THEN json_extract(r.verify_config,'$.waiting') IS 1 ELSE 0 END FROM accounts a
			JOIN runs r ON r.account_id=a.id WHERE a.site_id=? AND r.target_day BETWEEN ? AND ?`,
			site.Kind, site.ID, today.AddDate(0, 0, -6).Format(time.DateOnly), today.Format(time.DateOnly))
		if err != nil {
			return result, err
		}
		view := siteView{Site: site, Accounts: accounts, Today: map[string]string{}, TodayRunIDs: map[string]int64{}, TodayRetries: map[string]int64{}}
		for rows.Next() {
			var run checkin.Run
			var waitingNewAPI bool
			if err = rows.Scan(&run.ID, &run.AccountID, &run.Day, &run.State, &run.NextTry, &waitingNewAPI); err != nil {
				rows.Close()
				return result, err
			}
			i := days[run.Day]
			day := &result.Activity[i]
			day.Total++
			retrying := site.Kind == "custom-http" && run.State == "failed" && run.NextTry != nil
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
		err = rows.Err()
		rows.Close()
		if err != nil {
			return result, err
		}
		result.Sites = append(result.Sites, view)
	}
	return result, tx.Commit()
}
