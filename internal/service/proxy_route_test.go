package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/newapi"
	"signplex/internal/outbound"
)

func TestSavedProxyReuseAndShutdown(t *testing.T) {
	ctx, c := t.Context(), proxyConfig(t, t.TempDir())
	var connections, requests atomic.Int32
	closed := make(chan struct{}, 8)
	node := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strconv.Itoa(int(requests.Add(1)))
		if r.Header.Get("New-Api-User") != user || r.Header.Get("Authorization") != "Bearer account-"+user || r.Header.Get("Cookie") != "" {
			t.Error("account headers or cookies crossed requests")
		}
		w.Header().Set("Set-Cookie", "acw_tc=account-"+user+"; Path=/")
		fmt.Fprint(w, `{"success":true,"data":{"quota":42}}`)
	}))
	node.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			connections.Add(1)
		case http.StateClosed:
			closed <- struct{}{}
		}
	}
	node.Start()
	defer node.Close()
	p, err := c.SaveProxy(ctx, "", ProxyInput{Name: "test", URL: &node.URL})
	if err != nil {
		t.Fatal(err)
	}
	client := newapi.New(nil, func(context.Context) (string, error) { return "Test", nil })
	for i := 1; i <= 5; i++ {
		r, err := c.ProxyRoute(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		quota, failure := client.Via(r).Balance(ctx, "http://site.invalid", newapi.Credentials{
			Token: "account-" + strconv.Itoa(i), UserID: int64(i),
		})
		r.Close()
		if failure != nil || quota != 42 {
			t.Fatal(quota, failure)
		}
	}
	if connections.Load() != 1 || requests.Load() != 5 {
		t.Fatalf("connections %d, requests %d", connections.Load(), requests.Load())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not close the idle connection")
	}
}

func TestProxyChangeDuringRequest(t *testing.T) {
	for _, change := range []string{"replace", "delete"} {
		t.Run(change, func(t *testing.T) {
			ctx, c := t.Context(), proxyConfig(t, t.TempDir())
			resume := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			closed := make(chan struct{}, 1)
			old := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.(http.Flusher).Flush()
				<-resume
				fmt.Fprint(w, "old")
			}))
			old.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateClosed {
					closed <- struct{}{}
				}
			}
			old.Start()
			defer old.Close()
			defer unblock()
			p, err := c.SaveProxy(ctx, "", ProxyInput{Name: "test", URL: &old.URL})
			if err != nil {
				t.Fatal(err)
			}
			open := func(r outbound.Route) io.ReadCloser {
				t.Helper()
				client := http.Client{Transport: r.Transport, Timeout: 5 * time.Second}
				resp, err := client.Get("http://site.invalid/")
				if err != nil {
					t.Fatal(err)
				}
				return resp.Body
			}
			check := func(body io.ReadCloser, want string) {
				t.Helper()
				defer body.Close()
				data, err := io.ReadAll(body)
				if err != nil || string(data) != want {
					t.Fatalf("got %q, want %q, err %v", data, want, err)
				}
			}
			r, err := c.ProxyRoute(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			body := open(r)
			defer body.Close()
			if change == "replace" {
				next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fmt.Fprint(w, "new")
				}))
				defer next.Close()
				if _, err = c.SaveProxy(ctx, p.ID, ProxyInput{Name: p.Name, Revision: &p.Revision, URL: &next.URL}); err != nil {
					t.Fatal(err)
				}
				if _, err = c.savedProxyRoute(ctx, p.ID, p.Revision); !errors.Is(err, ErrProxyChanged) {
					t.Fatalf("old revision error %v", err)
				}
				current, err := c.ProxyRoute(ctx, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer current.Close()
				if current.Transport == r.Transport || current.Key == r.Key {
					t.Fatal("new revision reused old route")
				}
				check(open(current), "new")
			} else {
				if err := c.DeleteProxy(ctx, p.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := c.ProxyRoute(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("lookup after delete: %v", err)
				}
			}
			unblock()
			check(body, "old")
			r.Close()
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("retired connection was not closed")
			}
		})
	}
}
