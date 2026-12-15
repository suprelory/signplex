package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/checkin"
	"signplex/internal/newapi"
	"signplex/internal/service"
)

// finishRun starts a manual batch through the API and polls it until the server finishes it.
func finishRun(t *testing.T, call func(method, path, body string, want int, out any), target string) checkin.BatchStatus {
	t.Helper()
	var batch checkin.BatchStatus
	call("POST", target+"/runs", "", http.StatusAccepted, &batch)
	for deadline := time.Now().Add(10 * time.Second); batch.Running; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("batch %s did not finish: %+v", batch.ID, batch)
		}
		var next checkin.BatchStatus
		call("GET", "/runs/batches/"+batch.ID, "", http.StatusOK, &next)
		batch = next
	}
	return batch
}

func TestManualRunReturnsBeforeTheBatchFinishes(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		day := time.Now().UTC().Format(time.DateOnly)
		switch {
		case r.URL.Path == "/api/status":
			w.Write([]byte(`{"success":true,"data":{"checkin_enabled":true,"turnstile_check":false}}`))
		case r.URL.Path == "/api/user/checkin" && r.Method == http.MethodGet:
			w.Write([]byte(`{"success":true,"data":{"stats":{"checked_in_today":false,"records":[]}}}`))
		case r.URL.Path == "/api/user/checkin":
			if posts.Add(1) == 1 {
				close(entered)
			}
			select {
			case <-release:
				json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"checkin_date": day, "quota_awarded": 5}})
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	runner := testRunner(t)
	runner.Client = newapi.New(nil, runner.UserAgent)
	site, err := runner.AddSite(t.Context(), "remote", remote.URL, "UTC", "0 8 * * *", 0, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runner.CreateAccount(t.Context(), site.ID, "work", "", 0, "", service.AccountTokens{Token: "test-secret-token"}); err != nil {
		t.Fatal(err)
	}
	call := credentialRequest(t, New(runner, ""))

	var started checkin.BatchStatus
	call("POST", "/sites/"+site.ID+"/runs", "", http.StatusAccepted, &started)
	if !started.Running || started.ID == "" || started.Total != 1 || started.Completed != 0 {
		t.Fatalf("start %+v", started)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the batch did not continue after its request returned")
	}
	var progress checkin.BatchStatus
	call("GET", "/runs/batches/"+started.ID, "", http.StatusOK, &progress)
	if !progress.Running || progress.Accounts[0].State != "submitting" {
		t.Fatalf("progress %+v", progress)
	}
	close(release)
	var final checkin.BatchStatus
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		call("GET", "/runs/batches/"+started.ID, "", http.StatusOK, &final)
		if !final.Running || time.Now().After(deadline) {
			break
		}
	}
	if final.Running || final.Completed != 1 || final.NewlySigned != 1 || final.NewQuota != 5 || final.Accounts[0].State != "signed" || posts.Load() != 1 {
		t.Fatalf("final %+v", final)
	}
	call("GET", "/runs/batches/unknown", "", http.StatusNotFound, nil)

	protected := httptest.NewRequest("GET", "http://localhost/api/v1/runs/batches/"+started.ID, nil)
	protected.RemoteAddr = "127.0.0.1:1234"
	reply := httptest.NewRecorder()
	New(runner, "admin").ServeHTTP(reply, protected)
	if reply.Code != http.StatusUnauthorized {
		t.Fatalf("batch progress without a session returned HTTP %d", reply.Code)
	}
}
