package checkin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/notification"
	"signplex/internal/runresult"
	"signplex/internal/service"
	"signplex/internal/store"
	"signplex/internal/verification"
)

type Runner struct {
	service.Config
	Client       *newapi.Client
	Verification *verification.TaskClient
	Batches      *Batches // Manual batches, which outlive their HTTP requests.
}
type Run struct {
	SiteKind          string             `json:"site_kind"`
	RewardValue       *string            `json:"reward_value"`
	RewardSource      string             `json:"reward_source,omitempty"`
	ReceiptOnly       bool               `json:"receipt_only,omitempty"`
	ID                int64              `json:"run_id"`
	SiteID            string             `json:"site_id"`
	AccountID         string             `json:"account_id"`
	AccountName       string             `json:"account_name"`
	Day               string             `json:"target_day"`
	Timezone          string             `json:"timezone"`
	Trigger           string             `json:"first_trigger"`
	State             string             `json:"state"`
	Reason            string             `json:"reason,omitempty"`
	Challenge         string             `json:"challenge,omitempty"`
	RemoteDay         string             `json:"remote_day,omitempty"`
	NewAPIDay         *NewAPIDay         `json:"new_api_day,omitempty"`
	Reward            *int64             `json:"reward_quota"`
	NextTry           *int64             `json:"next_try_at"`
	Attempts          []Attempt          `json:"attempts,omitempty"`
	VerificationTasks []VerificationTask `json:"verification_tasks,omitempty"`
	NewlySigned       bool               `json:"newly_signed,omitempty"`

	// A submission registered before a crash may already have reached the site.
	SubmitAttempted bool   `json:"submit_attempted,omitempty"`
	ExecutionCount  int    `json:"execution_count,omitempty"`
	RetryCount      int    `json:"retry_count,omitempty"`
	RetryNotBefore  *int64 `json:"retry_not_before,omitempty"`

	retries        int
	version        *int
	duplicate      bool
	accepted       bool
	receiptQuota   *int64 // Receipt quota stays private until the target day is confirmed.
	leaseUntil     *int64
	rewardLocation rewardLocation
	rewardChecked  bool
	justSucceeded  bool // This invocation committed signed/confirmed for the current credentials.
}
type Attempt struct {
	ExecutionNo    int    `json:"execution_no,omitempty"`
	TriggerMode    string `json:"trigger_mode,omitempty"`
	ConfigRevision *int   `json:"config_revision,omitempty"`
	NetworkCause   string `json:"network_cause,omitempty"`
	Method         string `json:"method"`
	Detail         string `json:"detail,omitempty"`
	Challenge      string `json:"challenge,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	Step           string `json:"step"`
	Version        int    `json:"credential_version"`
	Start          int64  `json:"started_at"`
	End            *int64 `json:"finished_at"`
	HTTP           *int   `json:"http_status"`
	Code           string `json:"result_code,omitempty"`
}

const selectRun = `SELECT r.id,a.site_id,a.id,a.name,r.target_day,r.timezone,r.first_trigger,r.state,COALESCE(r.reason,''),COALESCE(r.remote_day,''),r.reward_quota,r.next_try_at,r.retry_count,r.submit_version,r.duplicate_reply,r.lease_until,
s.kind, CASE WHEN r.state IN ('signed','confirmed','already_signed') THEN r.reward_value END,r.submit_ack,r.receipt_quota,
CASE WHEN r.state IN ('signed','confirmed','already_signed') THEN COALESCE(r.reward_source,'') ELSE '' END,
(s.kind='custom-http' AND json_extract(h.config,'$.status') IS NULL),
s.base_url,COALESCE(a.proxy_id,s.proxy_id,''),
COALESCE(CASE WHEN r.state NOT IN ('signed','confirmed','already_signed') THEN
 (SELECT challenge FROM attempts WHERE run_id=r.id AND result_code=r.reason ORDER BY id DESC LIMIT 1) END,''),
r.execution_count,r.retry_not_before,(r.submit_version IS NOT NULL OR (s.kind='custom-http' AND EXISTS(SELECT 1 FROM attempts WHERE run_id=r.id AND step='submit'))),
CASE WHEN s.kind='new-api' THEN r.verify_config END
FROM runs r JOIN accounts a ON a.id=r.account_id JOIN sites s ON s.id=a.site_id
LEFT JOIN custom_http_checkin_configs h ON h.site_id=s.id`

func scanRun(row interface{ Scan(...any) error }) (r Run, err error) {
	var day []byte
	err = row.Scan(&r.ID, &r.SiteID, &r.AccountID, &r.AccountName, &r.Day, &r.Timezone, &r.Trigger, &r.State, &r.Reason, &r.RemoteDay, &r.Reward, &r.NextTry, &r.retries, &r.version, &r.duplicate, &r.leaseUntil, &r.SiteKind, &r.RewardValue, &r.accepted, &r.receiptQuota, &r.RewardSource, &r.ReceiptOnly, &r.rewardLocation.baseURL, &r.rewardLocation.proxyID, &r.Challenge, &r.ExecutionCount, &r.RetryNotBefore, &r.SubmitAttempted, &day)
	if err == nil && len(day) > 0 {
		err = json.Unmarshal(day, &r.NewAPIDay)
	}
	if r.SiteKind == "custom-http" {
		r.RetryCount = r.retries
	}
	if err == nil && r.SiteKind == "new-api" && r.Complete() && r.Reward != nil && r.RewardValue == nil {
		r.RewardValue, r.RewardSource = new(strconv.FormatInt(*r.Reward, 10)), "quota"
		if *r.Reward == 0 {
			r.RewardSource = quotaUSD
		}
	}
	if err == nil && r.SiteKind == "sub2api" && r.Complete() && r.RewardSource == "" {
		r.RewardValue, r.RewardSource = runresult.Sub2APIReward(r.RewardValue)
	}
	return
}
func get(ctx context.Context, q store.Queryer, id int64) (Run, error) {
	return scanRun(q.QueryRowContext(ctx, selectRun+" WHERE r.id=?", id))
}
func (r Run) Complete() bool {
	return r.State == "signed" || r.State == "already_signed" || r.State == "confirmed"
}

type HistoryFilter struct {
	SiteID, AccountID, Day, State string
}

func historyWhere(filter HistoryFilter, id int64) (string, []any, error) {
	var conditions []string
	var args []any
	if filter.SiteID != "" {
		conditions = append(conditions, "r.account_id IN (SELECT id FROM accounts WHERE site_id=?)")
		args = append(args, filter.SiteID)
	}
	if filter.AccountID != "" {
		conditions = append(conditions, "r.account_id=?")
		args = append(args, filter.AccountID)
	}
	if filter.Day != "" {
		if _, err := time.Parse(time.DateOnly, filter.Day); err != nil {
			return "", nil, service.InvalidInput("日期格式应为 YYYY-MM-DD")
		}
		conditions = append(conditions, "r.target_day=?")
		args = append(args, filter.Day)
	}
	if filter.State != "" {
		switch filter.State {
		case "pending", "checking", "submitting", "verifying", "signed", "already_signed", "confirmed", "failed", "needs_action", "unknown", "expired":
			conditions = append(conditions, "r.state=?")
			args = append(args, filter.State)
		default:
			return "", nil, service.InvalidInput("签到状态无效")
		}
	}
	if id != 0 {
		conditions = append(conditions, "r.id=?")
		args = append(args, id)
	}
	if len(conditions) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(conditions, " AND "), args, nil
}

const historyOrder = " ORDER BY r.target_day DESC,r.id DESC"

func readHistoryRows(ctx context.Context, db store.Queryer, suffix string, args []any) ([]Run, error) {
	rows, err := db.QueryContext(ctx, selectRun+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, e := scanRun(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type RunPage struct {
	Items   []Run `json:"items"`
	Total   int   `json:"total"`
	HasMore bool  `json:"has_more"`
}

func (w Runner) HistoryPage(ctx context.Context, filter HistoryFilter, limit, offset int) (RunPage, error) {
	var page RunPage
	where, args, err := historyWhere(filter, 0)
	if err != nil {
		return page, err
	}
	// Count and read the page from the same snapshot while the scheduler can add runs.
	err = w.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM runs r"+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		var err error
		page.Items, err = readHistoryRows(ctx, tx, where+historyOrder+" LIMIT ? OFFSET ?", append(args, limit, offset))
		return err
	})
	if err != nil {
		return page, err
	}
	page.HasMore = offset < page.Total-len(page.Items)
	w.priceHistoricalRewards(ctx, page.Items)
	return page, nil
}

func (w Runner) History(ctx context.Context, site, account, day string, id int64) ([]Run, error) {
	where, args, err := historyWhere(HistoryFilter{SiteID: site, AccountID: account, Day: day}, id)
	if err != nil {
		return nil, err
	}
	var out []Run
	err = w.Read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = readHistoryRows(ctx, tx, where+historyOrder, args)
		if err != nil {
			return err
		}
		if id != 0 {
			if len(out) == 0 {
				return sql.ErrNoRows
			}
			rows, err := tx.QueryContext(ctx, "SELECT step,credential_version,started_at,finished_at,http_status,COALESCE(result_code,''),COALESCE(endpoint,''),COALESCE(challenge,''),COALESCE(response_detail,''),COALESCE(method,CASE WHEN step='submit' THEN 'POST' ELSE 'GET' END),execution_no,trigger_mode,config_revision,COALESCE(network_cause,'') FROM attempts WHERE run_id=? ORDER BY id", id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var a Attempt
				if err = rows.Scan(&a.Step, &a.Version, &a.Start, &a.End, &a.HTTP, &a.Code, &a.Endpoint, &a.Challenge, &a.Detail, &a.Method, &a.ExecutionNo, &a.TriggerMode, &a.ConfigRevision, &a.NetworkCause); err != nil {
					return err
				}
				out[0].Attempts = append(out[0].Attempts, a)
			}
			if err = rows.Err(); err != nil {
				return err
			}
			rows.Close()
			out[0].VerificationTasks, err = verificationHistory(ctx, tx, id)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	w.priceHistoricalRewards(ctx, out)
	return out, nil
}

const quotaUSD = "quota_usd"

type rewardLocation struct {
	baseURL, proxyID string
}

// Records without a USD snapshot can only be priced at the current public rate.
// Keep that distinction in the response and leave the stored receipt intact.
func (w Runner) priceHistoricalRewards(ctx context.Context, runs []Run) {
	groups := make(map[rewardLocation][]*Run)
	for i := range runs {
		r := &runs[i]
		if r.RewardSource == "quota" && !r.rewardChecked {
			groups[r.rewardLocation] = append(groups[r.rewardLocation], r)
		}
	}
	if len(groups) == 0 {
		return
	}
	// Unreachable sites should not hold up the whole history page.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := w.Client
	if client == nil {
		client = newapi.New(nil, w.UserAgent)
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for location, group := range groups {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			route, err := w.ProxyRoute(ctx, location.proxyID)
			if err != nil {
				return
			}
			defer route.Close()
			rate := client.Via(route).HistoricalQuotaRate(ctx, location.baseURL)
			for _, r := range group {
				if usd := rate.RewardUSD(r.Reward); usd != nil {
					r.RewardValue, r.RewardSource = usd, "current_rate_usd"
				}
			}
		})
	}
	wg.Wait()
}

type item struct {
	id      int64
	site    string
	created bool
	batch   string
}

var (
	ErrSiteDisabled    = errors.New("站点已停用")
	ErrAccountDisabled = errors.New("账号已停用")
)

func ensure(ctx context.Context, tx *sql.Tx, s service.Site, a service.Account, now time.Time, mode string) (item, error) {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return item{}, err
	}
	day := now.In(loc).Format(time.DateOnly)
	inserted, err := tx.ExecContext(ctx, `INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at)
 VALUES ((SELECT last_run_id+1 FROM settings WHERE id=1),?,?,?,?,'pending',?,?)
 ON CONFLICT(account_id,target_day) DO NOTHING`, a.ID, day, s.Timezone, mode, now.Unix(), now.Unix())
	if err != nil {
		return item{}, err
	}
	count, err := inserted.RowsAffected()
	if err != nil {
		return item{}, err
	}
	i := item{site: s.ID, created: count == 1}
	err = tx.QueryRowContext(ctx, "SELECT id FROM runs WHERE account_id=? AND target_day=?", a.ID, day).Scan(&i.id)
	return i, err
}
func (w Runner) manual(ctx context.Context, siteID, accountID string) (items []item, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		var accounts []service.Account
		if accountID != "" {
			a, x := service.AccountByID(ctx, tx, accountID)
			if x != nil {
				return x
			}
			accounts = []service.Account{a}
			siteID = a.SiteID
		}
		s, x := service.SiteByID(ctx, tx, siteID)
		if x != nil {
			return x
		}
		if !s.Enabled {
			return ErrSiteDisabled
		}
		if accountID == "" {
			accounts, x = service.Accounts(ctx, tx, siteID)
			if x != nil {
				return x
			}
		}
		now := w.Now()
		for _, a := range accounts {
			if !a.Enabled {
				if accountID != "" {
					return ErrAccountDisabled
				}
				continue
			}
			i, x := ensure(ctx, tx, s, a, now, "manual")
			if x != nil {
				return x
			}
			items = append(items, i)
		}
		var ids []int64
		for _, i := range items {
			if i.created {
				ids = append(ids, i.id)
			}
		}
		batch, x := notification.CreateBatch(ctx, tx, ids, "manual", now.Unix())
		if x == nil && batch != "" && len(items) > 0 {
			items[0].batch = batch
		}
		return x
	})
	return
}

func (w Runner) due(ctx context.Context) (items []item, err error) {
	err = w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now()
		var created []int64
		rows, x := tx.QueryContext(ctx, "SELECT a.id FROM accounts a JOIN sites s ON a.site_id=s.id WHERE a.enabled=1 AND s.enabled=1 AND a.next_due_at<=?", now.Unix())
		if x != nil {
			return x
		}
		var ids []string
		for rows.Next() {
			var id string
			if x = rows.Scan(&id); x != nil {
				rows.Close()
				return x
			}
			ids = append(ids, id)
		}
		x = rows.Err()
		rows.Close()
		if x != nil {
			return x
		}
		for _, id := range ids {
			a, x := service.AccountByID(ctx, tx, id)
			if x != nil {
				return x
			}
			s, x := service.SiteByID(ctx, tx, a.SiteID)
			if x != nil {
				return x
			}
			p, x := service.Plan(s, a)
			if x != nil {
				return x
			}
			run, next, x := p.Advance(now, *a.NextDue)
			if x != nil {
				return x
			}
			if run {
				i, x := ensure(ctx, tx, s, a, now, "scheduled")
				if x != nil {
					return x
				}
				if i.created {
					created = append(created, i.id)
				}
			}
			if _, x = tx.ExecContext(ctx, "UPDATE accounts SET next_scheduled_at=?,next_due_at=? WHERE id=?", next.Base, next.Due, id); x != nil {
				return x
			}
		}
		rows, x = tx.QueryContext(ctx, `SELECT r.id,a.site_id FROM runs r JOIN accounts a ON r.account_id=a.id JOIN sites s ON a.site_id=s.id
WHERE a.enabled AND s.enabled AND (r.state IN ('pending','checking','submitting','verifying') OR (s.kind='custom-http' AND r.state='failed' AND r.next_try_at IS NOT NULL)) AND COALESCE(r.lease_until,0)<=? AND COALESCE(r.next_try_at,0)<=? ORDER BY r.id`, now.Unix(), now.Unix())
		if x != nil {
			return x
		}
		defer rows.Close()
		for rows.Next() {
			var i item
			if x = rows.Scan(&i.id, &i.site); x != nil {
				return x
			}
			items = append(items, i)
		}
		x = rows.Err()
		rows.Close()
		if x != nil {
			return x
		}
		batch, x := notification.CreateBatch(ctx, tx, created, "scheduled", now.Unix())
		if x == nil && batch != "" && len(items) > 0 {
			items[0].batch = batch
		}
		return x
	})
	return
}

type Summary = runresult.RewardSummary
type Batch struct {
	Summary
	Sites    map[string]Summary `json:"sites"`
	Accounts []Run              `json:"accounts"`
}

func summarize(runs []Run) Batch {
	b := Batch{Sites: map[string]Summary{}, Accounts: runs}
	for _, r := range runs {
		b.Summary.Add(r.SiteKind, r.State, r.NewlySigned, r.Reward, r.RewardValue, r.RewardSource)
		s := b.Sites[r.SiteID]
		s.Add(r.SiteKind, r.State, r.NewlySigned, r.Reward, r.RewardValue, r.RewardSource)
		b.Sites[r.SiteID] = s
	}
	return b
}

func (w Runner) Execute(ctx context.Context, siteID, accountID string, scheduled bool) (Batch, error) {
	switch {
	case scheduled && (siteID != "" || accountID != ""), !scheduled && (siteID == "") == (accountID == ""):
		return Batch{}, errors.New("请选择一个执行范围：到期任务、站点或账号")
	}
	var items []item
	var err error
	mode := "manual"
	if scheduled {
		mode = "auto"
		items, err = w.due(ctx)
	} else {
		items, err = w.manual(ctx, siteID, accountID)
	}
	if err != nil {
		return Batch{}, err
	}
	out, err := w.processItems(ctx, items, mode, nil)
	err = errors.Join(err, w.markFirstPass(ctx, items))
	if !scheduled {
		w.priceHistoricalRewards(ctx, out)
	}
	return summarize(out), err
}

// processItems runs each site's accounts in order, up to four sites at a time.
// done, when set, receives every run as soon as it finishes.
func (w Runner) processItems(ctx context.Context, items []item, mode string, done func(Run)) ([]Run, error) {
	groups := map[string][]item{}
	for _, i := range items {
		groups[i.site] = append(groups[i.site], i)
	}
	out := make([]Run, 0, len(items))
	var err error
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, group := range groups {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			cache := probeCache{}
			for _, i := range group {
				r, x := w.process(ctx, i.id, mode, &cache, nil)
				mu.Lock()
				if x != nil {
					err = errors.Join(err, x)
				} else {
					out = append(out, r)
				}
				mu.Unlock()
				if x == nil && done != nil {
					done(r)
				}
				if ctx.Err() != nil {
					break
				}
			}
		})
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// markFirstPass records that the notification batch created with these runs
// has had one complete execution pass.
func (w Runner) markFirstPass(ctx context.Context, items []item) error {
	var err error
	for _, i := range items {
		if i.batch == "" {
			continue
		}
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, x := w.DB.ExecContext(commitCtx, "UPDATE notification_batches SET first_pass_at=COALESCE(first_pass_at,?) WHERE id=?", w.Now().Unix(), i.batch)
		cancel()
		if x == nil {
			w.NotificationWake.Notify()
		}
		err = errors.Join(err, x)
	}
	return err
}
func (w Runner) Verify(ctx context.Context, id int64) (Run, error) {
	r, err := w.process(ctx, id, "verify", &probeCache{}, nil)
	if err != nil {
		return r, err
	}
	runs := []Run{r}
	w.priceHistoricalRewards(ctx, runs)
	return runs[0], nil
}
