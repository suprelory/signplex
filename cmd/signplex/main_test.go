package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/service"
	"signplex/internal/store"
)

func TestHelpAndVersionDoNotInitialize(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SIGNPLEX_DATA_DIR", dir)
	for _, arg := range []string{"help", "--help", "-h", "version", "--version"} {
		var out bytes.Buffer
		if entry(t.Context(), []string{arg}, &out, io.Discard) != 0 || out.Len() == 0 {
			t.Fatalf("no output for %s", arg)
		}
	}
	if entry(t.Context(), []string{"site", "list"}, io.Discard, io.Discard) != 2 {
		t.Fatal("business command still enabled")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("unexpected initialization: %v %v", files, err)
	}
}

func TestServerProcess(t *testing.T) {
	if os.Getenv("SIGNPLEX_TEST_SERVER") == "1" {
		os.Exit(entry(context.Background(), nil, os.Stdout, os.Stderr))
	}
}

func startServer(t *testing.T) (string, func()) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestServerProcess$")
	cmd.Env = append(os.Environ(), "SIGNPLEX_TEST_SERVER=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(stop)
	line := make(chan string, 1)
	go func() { s, _ := bufio.NewReader(pipe).ReadString('\n'); line <- strings.TrimSpace(s) }()
	select {
	case s := <-line:
		prefix := "SignPlex · http://"
		if !strings.HasPrefix(s, prefix) {
			t.Fatalf("server startup: %q", s)
		}
		return strings.TrimPrefix(s, "SignPlex · "), stop
	case <-time.After(15 * time.Second):
		t.Fatal("server did not start")
	}
	return "", stop
}

func TestWebProcessesShareOneDailyRunAndRecoverKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SIGNPLEX_DATA_DIR", dir)
	t.Setenv("SIGNPLEX_LISTEN", "127.0.0.1:0")
	t.Setenv("SIGNPLEX_KEY_FILE", "")
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "")
	t.Setenv("SIGNPLEX_TRUSTED_PROXIES", "")
	t.Setenv("SIGNPLEX_LOG_LEVEL", "WARN")

	const token = "test-only-personal-token"
	const remoteID = "9007199254740993"
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var posts atomic.Int32
	var expectedAgent atomic.Value
	expectedAgent.Store(service.DefaultUserAgent)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if want := expectedAgent.Load().(string); r.UserAgent() != want {
			t.Errorf("%s %s User-Agent = %q, want %q", r.Method, r.URL.Path, r.UserAgent(), want)
		}
		if r.URL.Path == "/api/status" {
			if r.Header.Get("New-Api-User") != "" || r.Header.Get("Authorization") != "" {
				t.Error("public status received account headers")
			}
			fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("New-Api-User") != remoteID {
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			fmt.Fprint(w, `{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`)
			return
		}
		if posts.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintf(w, `{"success":true,"data":{"checkin_date":%q,"quota_awarded":7}}`, time.Now().UTC().Format(time.DateOnly))
	}))
	defer remote.Close()
	defer unblock()
	url, stopFirst := startServer(t)
	call := func(method, path string, body any, status int, dst any) {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url+"/api/v1"+path, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || bytes.Contains(b, []byte(token)) {
			t.Fatalf("%s %s: status %d, error %v, sanitized %t", method, path, resp.StatusCode, err, !bytes.Contains(b, []byte(token)))
		}
		if dst != nil {
			if err = json.Unmarshal(b, dst); err != nil {
				t.Fatal(err)
			}
		}
	}

	var site service.Site
	call("POST", "/sites", map[string]any{"name": "主站", "base_url": "https://original.invalid", "timezone": "UTC", "default_cron": "* * * * *"}, 201, &site)
	accounts := "/sites/" + site.ID + "/accounts"
	var account service.Account
	payload := map[string]any{"name": "工作", "token": token, "remote_user_id": remoteID}
	call("POST", accounts, payload, 201, &account)
	payload["name"] = "重复"
	call("POST", accounts, payload, 409, nil)
	var moved service.Site
	call("PATCH", "/sites/"+site.ID, map[string]string{"base_url": remote.URL}, 400, nil)
	call("PATCH", "/sites/"+site.ID, map[string]any{"base_url": remote.URL + "/", "allow_http": true}, 200, &moved)
	if moved.ID != site.ID || moved.BaseURL != remote.URL || moved.Kind != site.Kind {
		t.Fatal("moving the site changed its identity or lost the new address")
	}
	path := accounts + "/" + account.ID
	var test checkin.AccountTest
	call("POST", path+"/test", nil, 200, &test)
	if test.Status != "ready" || posts.Load() != 0 {
		t.Fatal("read-only test did not stay read-only")
	}
	const customAgent = "Global Test Agent/1.0"
	call("PUT", "/settings", map[string]string{"user_agent": customAgent}, 200, nil)
	expectedAgent.Store(customAgent)
	call("POST", path+"/test", nil, 200, &test)
	call("GET", "/overview", nil, 200, nil)
	call("PATCH", "/sites/"+site.ID, map[string]string{"kind": "anyrouter"}, 409, nil)
	call("POST", "/sites/other/accounts/"+account.ID+"/runs", nil, 404, nil)

	db, err := store.Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	a, err := service.AccountByID(t.Context(), db.DB, account.ID)
	if err != nil || len(a.Box) == 0 || bytes.Contains(a.Box, []byte(token)) {
		t.Fatal("missing encrypted credential")
	}
	_, err = db.DB.Exec("UPDATE accounts SET next_due_at=? WHERE id=?", time.Now().Add(-time.Minute).Unix(), a.ID)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, stopSecond := startServer(t)
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("startup scheduler did not submit")
	}
	// A manual batch returns at once and reports the scheduler's in-flight submission.
	finish := func(target string) checkin.BatchStatus {
		t.Helper()
		var batch checkin.BatchStatus
		call("POST", target+"/runs", nil, 202, &batch)
		for deadline := time.Now().Add(10 * time.Second); batch.Running; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("unfinished batch %+v", batch)
			}
			var next checkin.BatchStatus
			call("GET", "/runs/batches/"+batch.ID, nil, 200, &next)
			batch = next
		}
		return batch
	}
	concurrent := finish(path)
	if concurrent.Total != 1 || concurrent.Completed != 0 || concurrent.Accounts[0].State != "submitting" {
		t.Fatalf("unexpected concurrent batch %+v", concurrent)
	}
	unblock()
	id := concurrent.Accounts[0].ID
	var run checkin.Run
	deadline := time.Now().Add(10 * time.Second)
	for {
		call("GET", fmt.Sprintf("/runs/%d", id), nil, 200, &run)
		if run.Complete() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("unfinished run %+v", run)
		}
		time.Sleep(20 * time.Millisecond)
	}
	again := finish("/sites/" + site.ID)
	if len(run.Attempts) != 2 || run.Reward == nil || *run.Reward != 7 || posts.Load() != 1 || again.Completed != 1 || again.NewQuota != 0 || again.Accounts[0].ID != id {
		t.Fatalf("unexpected run %+v, batch %+v, posts %d", run, again, posts.Load())
	}
	stopSecond()
	stopFirst()

	keyPath := filepath.Join(dir, "master.key")
	key, err := os.ReadFile(keyPath)
	if err != nil || len(key) != 32 {
		t.Fatal("missing key")
	}
	if err = os.Rename(keyPath, keyPath+".backup"); err != nil {
		t.Fatal(err)
	}
	if code := entry(t.Context(), nil, io.Discard, io.Discard); code != 1 {
		t.Fatal("started without original key")
	}
	if _, err = os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replaced missing key")
	}
	if err = os.WriteFile(keyPath, bytes.Repeat([]byte{1}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	if code := entry(t.Context(), nil, io.Discard, io.Discard); code != 1 {
		t.Fatal("started with mismatched key")
	}
	if err = os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	url, _ = startServer(t)
	call("POST", path+"/test", nil, 200, &test)
	if test.Status != "ready" {
		t.Fatalf("restored account status %s", test.Status)
	}
}

func TestRemoteListenRequiresManagementToken(t *testing.T) {
	t.Setenv("SIGNPLEX_LISTEN", "0.0.0.0:0")
	t.Setenv("SIGNPLEX_ADMIN_TOKEN", "")
	var log bytes.Buffer
	if code := entry(t.Context(), nil, io.Discard, &log); code != 1 || !strings.Contains(log.String(), "SIGNPLEX_ADMIN_TOKEN") {
		t.Fatalf("unexpected startup: %s", log.String())
	}
}
