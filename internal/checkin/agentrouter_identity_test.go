package checkin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"

	"signplex/internal/agentrouter"
	"signplex/internal/service"
)

func TestAgentRouterHistoricalVerificationAfterCredentialChange(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprintf("original identity known=%t", known), func(t *testing.T) {
			var posts, logs atomic.Int32
			var second atomic.Bool
			var original int64
			f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prefix" + agentrouter.LoginPath:
					posts.Add(1)
					if known || second.Load() {
						w.Header().Add("Set-Cookie", "session=ok; Path=/")
					}
					if second.Load() {
						fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
					} else {
						fmt.Fprint(w, `{"success":true,"data":{"checked_in":false}}`)
					}
				case "/prefix" + agentrouter.ProfilePath:
					fmt.Fprint(w, `{"success":true,"data":{"id":17}}`)
				case "/prefix" + agentrouter.LogPath:
					logs.Add(1)
					if !second.Load() {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"created_at":%d,"user_id":"17","content":"签到成功"}]}`, original)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			})
			original = f.Now().Unix()
			a := f.agentAccount(t, "member")
			old := runOne(t, f.Runner, a)
			if old.State != "unknown" {
				t.Fatal(old)
			}
			password := "new password"
			if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Password: &password}); err != nil {
				t.Fatal(err)
			}
			if again := runOne(t, f.Runner, a); again.Complete() || posts.Load() != 1 {
				t.Fatal(again)
			}
			second.Store(true)
			f.clock.Add(86400)
			if !runOne(t, f.Runner, a).Complete() {
				t.Fatal("new day did not run")
			}
			before := logs.Load()
			run, err := f.Verify(t.Context(), old.ID)
			if err != nil || posts.Load() != 2 || run.Complete() != known || (logs.Load() > before) != known {
				t.Fatal(run, err, posts.Load(), logs.Load())
			}
		})
	}
}

func TestAgentRouterRenameRequiresSameIdentityForReceipt(t *testing.T) {
	var stage, posts atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			w.Header().Add("Set-Cookie", "session=ok; Path=/")
			if stage.Load() == 1 {
				fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
			} else {
				fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
			}
		case "/prefix" + agentrouter.ProfilePath:
			id := 17
			if stage.Load() == 1 {
				id = 29
			}
			fmt.Fprintf(w, `{"success":true,"data":{"id":%d}}`, id)
		case "/prefix" + agentrouter.LogPath:
			fmt.Fprint(w, `{"success":true,"items":[]}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.agentAccount(t, "old")
	runOne(t, f.Runner, a)
	username, password := "renamed", "new"
	if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Username: &username, Password: &password}); err != nil {
		t.Fatal(err)
	}
	stage.Store(1)
	f.clock.Add(86400)
	other := runOne(t, f.Runner, a)
	if other.State != "unknown" || other.accepted || other.Reason != "identity_changed" {
		t.Fatal(other)
	}
	acc, err := service.AccountByID(t.Context(), f.DB, a.ID)
	if err != nil || acc.VerifiedUserID != 17 || acc.SessionStatus != "identity_changed" {
		t.Fatal(acc.ID, acc.SessionStatus, err)
	}
	stage.Store(2)
	f.clock.Add(86400)
	if run := runOne(t, f.Runner, a); !run.Complete() {
		t.Fatal(run)
	}
	later, err := f.Verify(t.Context(), other.ID)
	if err != nil || later.Complete() || later.accepted || posts.Load() != 3 {
		t.Fatal("attributed another session's receipt", later, err)
	}
}

func TestAgentRouterRewardAfterReceiptIdentityCheck(t *testing.T) {
	var f *fixture
	var renamed atomic.Bool
	var posts atomic.Int32
	var loginAt atomic.Int64
	f = agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			loginAt.Store(f.Now().Unix())
			w.Header().Add("Set-Cookie", "session=member; Path=/prefix")
			if renamed.Load() {
				// Identity verification happens later than the dated reward log.
				f.clock.Add(1)
				fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
			} else {
				fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
			}
		case "/prefix" + agentrouter.ProfilePath:
			fmt.Fprint(w, `{"success":true,"data":{"id":17}}`)
		case "/prefix" + agentrouter.LogPath:
			fmt.Fprintf(w, `{"success":true,"items":[{"type":4,"user_id":17,"created_at":%d,"content":"每日签到成功，增加额度 ＄25.000000 额度。"}]}`, loginAt.Load())
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	a := f.agentAccount(t, "old")
	runOne(t, f.Runner, a)
	username, password := "renamed", "new"
	if err := f.SetCredentials(t.Context(), a.ID, service.AccountTokens{Username: &username, Password: &password}); err != nil {
		t.Fatal(err)
	}
	renamed.Store(true)
	f.clock.Add(86400)
	run := runOne(t, f.Runner, a)
	if run.State != "confirmed" || run.Reason != "login_receipt" || !run.accepted || posts.Load() != 2 || run.NewlySigned || run.RewardValue == nil || *run.RewardValue != "25.000000" || run.RewardSource != "log_usd" {
		t.Fatal("identity-confirmed receipt did not retain its log reward", run)
	}
	stored, err := get(t.Context(), f.DB, run.ID)
	if err != nil || stored.RewardValue == nil || *stored.RewardValue != "25.000000" || stored.RewardSource != "log_usd" {
		t.Fatal(stored, err)
	}
}

func TestAgentRouterUndatedReceiptSurvivesUnavailableProfileUntilIdentityContradictsIt(t *testing.T) {
	var stage, posts atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix" + agentrouter.LoginPath:
			posts.Add(1)
			w.Header().Add("Set-Cookie", "session=active; Path=/")
			if stage.Load() == 0 {
				fmt.Fprint(w, `{"success":true,"data":{"id":17,"checked_in":true}}`)
			} else {
				fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
			}
		case "/prefix" + agentrouter.ProfilePath:
			switch stage.Load() {
			case 0:
				fmt.Fprint(w, `{"success":true,"data":{"id":17}}`)
			case 1:
				w.WriteHeader(503)
			default:
				fmt.Fprint(w, `{"success":true,"data":{"id":29}}`)
			}
		case "/prefix" + agentrouter.LogPath:
			fmt.Fprint(w, `{"success":true,"items":[]}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	a := f.agentAccount(t, "member")
	runOne(t, f.Runner, a)
	f.clock.Add(86400)
	stage.Store(1)
	run := runOne(t, f.Runner, a)
	if run.State != "confirmed" || !run.accepted || run.RemoteDay != run.Day {
		t.Fatal("optional read discarded receipt", run)
	}
	logs := captureLogs(f, slog.LevelWarn)
	stage.Store(2)
	preview, err := f.TestAccount(t.Context(), a.ID)
	if err != nil || preview.Status != "identity_changed" {
		t.Fatal(preview, err)
	}
	updated, err := get(t.Context(), f.DB, run.ID)
	if err != nil || updated.State != "unknown" || updated.Reason != "identity_changed" || updated.accepted || updated.version == nil || posts.Load() != 2 {
		t.Fatal("conflicting identity kept prior attribution", updated, err)
	}
	rows := readLogs(t, logs)
	if len(rows) != 2 || rows[0]["msg"] != "check-in receipt invalidated" || rows[0]["run_id"] != float64(run.ID) || rows[0]["state"] != "unknown" {
		t.Fatal(rows)
	}
}

func TestAgentRouterConcurrentTriggersShareRegisteredLogin(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	f := agentFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix"+agentrouter.LoginPath || posts.Add(1) != 1 {
			t.Error("unexpected request")
			return
		}
		close(arrived)
		<-release
		fmt.Fprint(w, `{"success":true,"data":{"checked_in":true}}`)
	})
	a := f.agentAccount(t, "member")
	done := make(chan error, 1)
	go func() { _, err := f.Execute(t.Context(), "", a.ID, false); done <- err }()
	<-arrived
	// Let the scheduler and a site-level invocation see this account as due while the POST is in flight.
	if _, err := f.DB.Exec("UPDATE accounts SET next_due_at=?,next_scheduled_at=? WHERE id=?", f.Now().Unix(), f.Now().Unix(), a.ID); err != nil {
		close(release)
		t.Fatal(err)
	}
	batch, be := f.Execute(t.Context(), f.site.ID, "", false)
	_, se := f.Execute(t.Context(), "", "", true)
	var state, endpoint, config string
	var version int
	err := f.DB.QueryRow(`SELECT r.state,r.submit_version,r.verify_config,t.endpoint FROM runs r JOIN attempts t ON t.run_id=r.id AND t.step='submit' WHERE r.account_id=?`, a.ID).Scan(&state, &version, &config, &endpoint)
	close(release)
	fe := <-done
	var snap service.LoginSnapshot
	if err != nil || be != nil || se != nil || fe != nil || len(batch.Accounts) != 1 || batch.Accounts[0].State != "submitting" || state != "submitting" || version != 1 || endpoint != agentrouter.LoginPath || json.Unmarshal([]byte(config), &snap) != nil || snap.Protocol != 1 || len(snap.LoginFingerprint) == 0 || posts.Load() != 1 {
		t.Fatal("incorrect concurrent submission", err, be, se, fe, batch)
	}
	if run := runOne(t, f.Runner, a); run.State != "confirmed" || posts.Load() != 1 {
		t.Fatal(run)
	}
}
