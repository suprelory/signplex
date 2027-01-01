package checkin

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"signplex/internal/diagnostics"
	"signplex/internal/newapi"
	"signplex/internal/outbound"
	"signplex/internal/store"
	"signplex/internal/verification"
)

type VerificationTask struct {
	Provider     string `json:"provider"`
	PlatformName string `json:"platform_name"`
	Started      int64  `json:"started_at"`
	Finished     *int64 `json:"finished_at,omitempty"`
	Code         string `json:"result_code"`
	HTTP         int    `json:"http_status,omitempty"`
}

func verificationHistory(ctx context.Context, q store.Queryer, id int64) ([]VerificationTask, error) {
	rows, err := q.QueryContext(ctx, "SELECT provider,platform_name,started_at,finished_at,result_code,http_status FROM verification_tasks WHERE run_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []VerificationTask
	for rows.Next() {
		var task VerificationTask
		if err := rows.Scan(&task.Provider, &task.PlatformName, &task.Started, &task.Finished, &task.Code, &task.HTTP); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func turnstileFailure(code string) *outbound.Failure {
	return &outbound.Failure{Code: code, Challenge: outbound.Turnstile}
}

// Extend the run and cookie-session leases before each bounded platform request.
// The account/site state and credential version are checked again before submission.
func (w Runner) verificationFence(ctx context.Context, j *claim, provider string, revision int64) error {
	return w.Write(ctx, func(tx *sql.Tx) error {
		var valid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM verification_platforms WHERE provider=? AND enabled=1 AND revision=?)`, provider, revision).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return errors.New("verification configuration changed")
		}
		if err := requireChange(tx.ExecContext(ctx, `UPDATE runs SET lease_until=? WHERE id=? AND lease_id=? AND lease_until>?
 AND EXISTS(SELECT 1 FROM accounts a JOIN sites s ON s.id=a.site_id WHERE a.id=runs.account_id AND a.enabled=1 AND s.enabled=1 AND a.credential_version=? AND s.base_url=?)`,
			w.Now().Add(90*time.Second).Unix(), j.ID, j.lease, w.Now().Unix(), j.account.Version, j.site.BaseURL)); err != nil {
			return err
		}
		if j.anyRouterSession != nil {
			return j.anyRouterSession.Fence(ctx, tx)
		}
		if j.agent != nil {
			return j.agent.Fence(ctx, tx)
		}
		return nil
	})
}

func (w Runner) solveTurnstile(ctx context.Context, j *claim, siteKey string) (outbound.TurnstileToken, *outbound.Failure, error) {
	if j.verify {
		return outbound.TurnstileToken{}, turnstileFailure("interaction_required"), nil
	}
	challenge := verification.Challenge{PageURL: j.site.BaseURL + "/", SiteKey: siteKey}
	if j.site.Sub2API != nil && j.site.Sub2API.Turnstile != nil {
		cfg := j.site.Sub2API.Turnstile
		challenge.SiteKey, challenge.Action, challenge.CData = cfg.SiteKey, cfg.Action, cfg.CData
		if cfg.PagePath != "" {
			challenge.PageURL = j.site.BaseURL + cfg.PagePath
		}
	}
	if j.site.CustomHTTP != nil && j.site.CustomHTTP.Turnstile != nil {
		cfg := j.site.CustomHTTP.Turnstile
		challenge.SiteKey, challenge.Action, challenge.CData = cfg.SiteKey, cfg.Action, cfg.CData
		if cfg.PagePath != "" {
			challenge.PageURL = j.site.BaseURL + cfg.PagePath
		}
	}
	client := verification.TaskClient{UserAgent: w.UserAgent}
	if w.Verification != nil {
		client = *w.Verification
		client.UserAgent = w.UserAgent
	}
	tried := false
	// Snapshot only the order. Never hold a database cursor or decrypt the
	// next platform's key while waiting for the current one.
	providers, err := w.verificationOrder(ctx)
	if err != nil {
		return outbound.TurnstileToken{}, nil, err
	}
	budget, cancelBudget := context.WithTimeout(ctx, 3*verification.TaskTimeout)
	defer cancelBudget()
	for _, provider := range providers {
		if budget.Err() != nil {
			break
		}
		platform, revision, err := w.VerificationCredential(ctx, provider)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return outbound.TurnstileToken{}, turnstileFailure("credential_unreadable"), nil
		}
		if challenge.SiteKey == "" {
			if j.site.Kind == "sub2api" || j.site.Kind == "custom-http" {
				return outbound.TurnstileToken{}, turnstileFailure("turnstile_config_required"), nil
			}
			c := w.Client
			if c == nil {
				c = newapi.New(nil, w.UserAgent)
			}
			var f *outbound.Failure
			challenge.SiteKey, f = c.Via(j.route).TurnstileSiteKey(ctx, j.site.BaseURL)
			if f != nil {
				return outbound.TurnstileToken{}, turnstileFailure("turnstile_sitekey_missing"), nil
			}
		}
		if err = w.verificationFence(ctx, j, provider, revision); err != nil {
			return outbound.TurnstileToken{}, turnstileFailure("verification_config_changed"), nil
		}
		started := w.Now()
		res, err := w.DB.ExecContext(ctx, "INSERT INTO verification_tasks(run_id,provider,platform_name,started_at) VALUES(?,?,?,?)", j.ID, provider, platform.Name, started.Unix())
		if err != nil {
			return outbound.TurnstileToken{}, nil, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return outbound.TurnstileToken{}, nil, err
		}
		tried = true
		token, outcome := client.Solve(budget, platform, challenge, func(ctx context.Context) error { return w.verificationFence(ctx, j, provider, revision) })
		// Configuration may change during the final (including failed) response.
		// Do not use its token or start another provider after that change.
		if ctx.Err() != nil {
			outcome.Code = "canceled"
		} else if outcome.Code != "config_changed" {
			if err := w.verificationFence(ctx, j, provider, revision); err != nil {
				outcome.Code = "config_changed"
			}
		}
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, err = w.DB.ExecContext(persist, "UPDATE verification_tasks SET finished_at=?,result_code=?,http_status=? WHERE id=? AND run_id=?", w.Now().Unix(), outcome.Code, outcome.HTTP, id, j.ID)
		cancel()
		if err != nil {
			return outbound.TurnstileToken{}, nil, err
		}
		outcome.Log(ctx, w.Logger, "verification task finished",
			slog.Int64("run_id", j.ID), slog.String("site_id", j.SiteID), slog.String("account_id", j.AccountID),
			slog.String("provider", provider), slog.Int64("elapsed_ms", w.Now().Sub(started).Milliseconds()))
		if outcome.Code == "ok" {
			return token, nil, nil
		}
		if ctx.Err() != nil {
			return outbound.TurnstileToken{}, turnstileFailure("verification_canceled"), nil
		}
		if outcome.Code == "config_changed" {
			return outbound.TurnstileToken{}, turnstileFailure("verification_config_changed"), nil
		}
	}
	code := "interaction_required"
	if tried {
		code = "verification_failed"
	}
	return outbound.TurnstileToken{}, turnstileFailure(code), nil
}

func (w Runner) verificationOrder(ctx context.Context) ([]string, error) {
	rows, err := w.DB.QueryContext(ctx, "SELECT provider FROM verification_platforms WHERE enabled=1 ORDER BY sort_order,provider")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (w Runner) hasVerification(ctx context.Context) bool {
	var enabled bool
	err := w.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM verification_platforms WHERE enabled=1)").Scan(&enabled)
	if err != nil && w.Logger != nil && ctx.Err() == nil {
		w.Logger.ErrorContext(ctx, "could not read verification platform configuration", diagnostics.Error(err))
	}
	return enabled
}

func turnstileRead[T any](ctx context.Context, w Runner, j *claim, endpoint string, value T, f *outbound.Failure, fetch func(context.Context) (T, *outbound.Failure)) (T, *outbound.Failure, error) {
	if j.verify || !safeTurnstileRejection(f) || !w.hasVerification(ctx) {
		return value, f, nil
	}
	token, failure, err := w.solveTurnstile(ctx, j, "")
	if err != nil || failure != nil {
		return value, failure, err
	}
	value, f = fetch(outbound.WithTurnstile(ctx, http.MethodGet, j.site.BaseURL+endpoint, token))
	return value, f, nil
}

func safeTurnstileRejection(f *outbound.Failure) bool {
	return f != nil && f.Challenge == outbound.Turnstile && !f.UncertainWrite &&
		(f.HTTP == 200 || f.HTTP == 400 || f.HTTP == 401 || f.HTTP == 403 || f.HTTP == 422)
}

// Only a definite application rejection can undo the submit boundary. HTML,
// network failures and server errors retain the original read-only recovery.
func (w Runner) rejectTurnstile(ctx context.Context, j *claim, f *outbound.Failure) error {
	err := w.Write(ctx, func(tx *sql.Tx) error {
		now := w.Now().Unix()
		if err := requireChange(tx.ExecContext(ctx, "UPDATE runs SET state='checking',submit_version=NULL,verify_config=NULL,lease_until=? WHERE id=? AND state='submitting' AND lease_id=? AND lease_until>?", now+90, j.ID, j.lease, now)); err != nil {
			return err
		}
		if err := requireChange(tx.ExecContext(ctx, "UPDATE attempts SET finished_at=?,result_code='interaction_required',challenge='turnstile',http_status=? WHERE id=? AND finished_at IS NULL", now, f.HTTP, j.attempt)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO attempts(run_id,step,credential_version,started_at) VALUES(?,'status',?,?)", j.ID, j.account.Version, now)
		if err != nil {
			return err
		}
		j.attempt, err = res.LastInsertId()
		return err
	})
	if err == nil {
		j.State, j.version, j.readEndpoint = "checking", nil, ""
	}
	return err
}

func (w Runner) retryTurnstile(ctx context.Context, j *claim, f *outbound.Failure, endpoint, siteKey string) (context.Context, result, error) {
	if err := w.rejectTurnstile(context.WithoutCancel(ctx), j, f); err != nil {
		return ctx, result{}, err
	}
	token, failure, err := w.solveTurnstile(ctx, j, siteKey)
	if err != nil {
		return ctx, result{}, err
	}
	if failure != nil {
		return ctx, w.readFailure(*j, failure), nil
	}
	blocked, err := w.beginSubmitAt(ctx, j, f.HTTP, endpoint)
	return outbound.WithTurnstile(ctx, http.MethodPost, j.site.BaseURL+endpoint, token), blocked, err
}
