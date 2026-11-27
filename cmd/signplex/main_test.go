package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
	"signplex/internal/store"
)

// Invoked by the concurrency test to exercise the real CLI entry point in a fresh process.
func TestCommandProcess(t *testing.T) {
	if os.Getenv("SIGNPLEX_TEST_PROCESS") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Exit(entry(context.Background(), os.Args[i+1:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
	os.Exit(2)
}

func TestCLIWithTwoProcessesAndCredentialRecovery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SIGNPLEX_KEY_FILE", "")
	t.Setenv("SIGNPLEX_LOG_LEVEL", "INFO")
	token := "fictitious-test-personal-token"
	cmd := func(code int, input string, dst any, args ...string) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.WriteString(input); err != nil {
			t.Fatal(err)
		}
		w.Close()
		defer r.Close()
		var out, log bytes.Buffer
		got := entry(t.Context(), append([]string{"--data-dir", dir, "--json"}, args...), r, &out, &log)
		if strings.Contains(out.String()+log.String(), token) {
			t.Fatal("PAT appeared in CLI output")
		}
		if got != code {
			t.Fatalf("%v exit %d wanted %d; %s, %s", args, got, code, out.String(), log.String())
		}
		if dst != nil {
			if err = json.Unmarshal(out.Bytes(), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd(0, "", nil, "init")
	keyPath := filepath.Join(dir, "master.key")
	key, err := os.ReadFile(keyPath)
	if err != nil || len(key) != 32 {
		t.Fatal("missing master key")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`)
			return
		}
		if posts.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, `{"success":true,"data":{"checkin_date":%q,"quota_awarded":7}}`, time.Now().UTC().Format(time.DateOnly))
	}))
	defer srv.Close()
	var s service.Site
	cmd(0, "", &s, "site", "add", "--url", srv.URL, "--allow-http", "--name", "site", "--timezone", "UTC", "--cron", "* * * * *")
	var a service.Account
	cmd(0, token+"\n", &a, "account", "add", "--site", s.ID, "--name", "work", "--token-stdin")
	cmd(2, token+"\n", nil, "account", "add", "--site", s.ID, "--name", "alias", "--token-stdin")
	var test checkin.AccountTest
	cmd(0, "", &test, "account", "test", a.ID)
	if test.Status != "ready" || posts.Load() != 0 {
		t.Fatal("connection test mutates state")
	}
	cmd(2, "", nil, "site", "edit", s.ID, "--url", "https://different.invalid")
	db, err := store.Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	account, err := service.AccountByID(t.Context(), db.DB, a.ID)
	if err != nil || bytes.Contains(account.Box, []byte(token)) {
		t.Fatal("credential not encrypted")
	}
	if _, err = db.DB.Exec("UPDATE accounts SET next_due_at=? WHERE id=?", time.Now().Add(-time.Minute).Unix(), a.ID); err != nil {
		t.Fatal(err)
	}
	db.DB.Close()
	command := func(args ...string) *exec.Cmd {
		args = append([]string{"-test.run=^TestCommandProcess$", "--", "--data-dir", dir, "--json"}, args...)
		bin := exec.CommandContext(t.Context(), os.Args[0], args...)
		bin.Env = append(os.Environ(), "SIGNPLEX_TEST_PROCESS=1", "SIGNPLEX_LOG_LEVEL=WARN")
		return bin
	}
	type response struct {
		data []byte
		err  error
	}
	done := make(chan response, 1)
	go func() { data, err := command("run", "--due").CombinedOutput(); done <- response{data, err} }()
	select {
	case <-entered:
	case res := <-done:
		t.Fatalf("scheduled process stopped early %v %s", res.err, res.data)
	case <-time.After(15 * time.Second):
		close(release)
		t.Fatal("scheduled POST missing")
	}
	data, manualErr := command("run", "--account", a.ID).CombinedOutput()
	close(release)
	scheduled := <-done
	var exit *exec.ExitError
	if !errors.As(manualErr, &exit) || exit.ExitCode() != 1 || scheduled.err != nil {
		t.Fatalf("manual %v %s, scheduled %v %s", manualErr, data, scheduled.err, scheduled.data)
	}
	var b1, b2 checkin.Batch
	if json.Unmarshal(data, &b1) != nil || json.Unmarshal(scheduled.data, &b2) != nil || b1.Total != 1 || b2.Total != 1 || b1.Accounts[0].ID != b2.Accounts[0].ID || b2.NewQuota != 7 || posts.Load() != 1 {
		t.Fatalf("unexpected batches %s %s", data, scheduled.data)
	}
	var again checkin.Batch
	cmd(0, "", &again, "run", "--site", s.ID)
	if again.NewQuota != 0 || again.Completed != 1 {
		t.Fatal("repeat counted old reward")
	}
	var history []checkin.Run
	cmd(0, "", &history, "history", "--run", fmt.Sprint(b1.Accounts[0].ID))
	if len(history) != 1 || len(history[0].Attempts) != 2 {
		t.Fatalf("history %+v", history)
	}

	if err = os.Rename(keyPath, keyPath+".backup"); err != nil {
		t.Fatal(err)
	}
	cmd(2, "", nil, "init")
	if _, err = os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("init replaced missing key")
	}
	if err = os.WriteFile(keyPath, bytes.Repeat([]byte{1}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	cmd(2, "", nil, "account", "list", "--site", s.ID)
	if err = os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	cmd(0, "", &test, "account", "test", a.ID)
}
