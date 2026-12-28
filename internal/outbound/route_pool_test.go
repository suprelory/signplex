package outbound

import (
	"errors"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func testProxyEndpoint() (int, *url.URL, error) {
	u, err := Parse("http://proxy.invalid")
	return 1, u, err
}

func TestRoutePoolConcurrentLeases(t *testing.T) {
	var pool RoutePool
	defer pool.Close()
	var wg sync.WaitGroup
	routes := make([]Route, 16)
	for i := range routes {
		wg.Go(func() {
			route, err := pool.Acquire("shared", testProxyEndpoint)
			if err != nil {
				t.Error(err)
			}
			routes[i] = route
		})
	}
	wg.Wait()
	for _, route := range routes {
		if route.Transport == nil || route.Transport != routes[0].Transport {
			t.Fatal("concurrent lookup did not share transport")
		}
	}
	release := routes[0].Hold()
	pool.Invalidate("shared", 2)
	for _, route := range routes {
		wg.Go(route.Close)
		wg.Go(route.Close)
	}
	wg.Wait()
	e := routes[0].lease.entry
	if e.refs != 1 || pool.entries["shared"] != nil {
		t.Fatal("retired route should have only the background lookup left")
	}
	release()
	if e.refs != 0 || e.timer != nil {
		t.Fatal("retired route retained after last release")
	}
}

func TestRoutePoolLookupAcrossCommit(t *testing.T) {
	var pool RoutePool
	defer pool.Close()
	entered, resume := make(chan struct{}), make(chan struct{})
	go func() {
		<-entered
		pool.Invalidate("node", 2)
		close(resume)
	}()
	calls := 0
	r, err := pool.Acquire("node", func() (int, *url.URL, error) {
		calls++
		if calls == 1 {
			close(entered)
			<-resume
		}
		_, u, err := testProxyEndpoint()
		return calls, u, err
	})
	if err != nil || r.Key != "node/2" {
		t.Fatalf("stale lookup reused after commit: %q, %v", r.Key, err)
	}
	defer r.Close()
	pool.Invalidate("node", 2)
	if pool.entries["node"] == nil {
		t.Fatal("late invalidation retired current revision")
	}
	pool.Close()
	if _, err = pool.Acquire("node", testProxyEndpoint); !errors.Is(err, errPoolClosed) {
		t.Fatalf("lookup after close: %v", err)
	}
}

func TestRoutePoolCapacityAndIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pool RoutePool
		defer pool.Close()
		acquire := func(id string) Route {
			t.Helper()
			r, err := pool.Acquire(id, testProxyEndpoint)
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		var active []Route
		for i := range maxProxyRoutes {
			active = append(active, acquire(strconv.Itoa(i)))
		}
		overflow := acquire("overflow")
		overflow.Close()
		if len(pool.entries) != maxProxyRoutes || pool.entries["overflow"] != nil {
			t.Fatal("overflow evicted an active transport")
		}
		active[0].Close()
		time.Sleep(time.Second)
		active[1].Close()
		extra := acquire("extra")
		if pool.entries["0"] != nil || pool.entries["1"] == nil || len(pool.entries) != maxProxyRoutes {
			t.Fatal("oldest idle transport was not evicted")
		}
		extra.Close()
		time.Sleep(routeIdleTime / 2)
		reused := acquire("extra")
		reused.Close()
		time.Sleep(routeIdleTime / 2)
		synctest.Wait()
		if pool.entries["1"] != nil || pool.entries["extra"] == nil || reused.Transport != extra.Transport {
			t.Fatal("idle expiry was not measured from the last release")
		}
		for _, r := range active[2:] {
			r.Close()
		}
		time.Sleep(routeIdleTime)
		synctest.Wait()
		if len(pool.entries) != 0 {
			t.Fatal("idle routes not reclaimed")
		}
	})
}
