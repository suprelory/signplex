package outbound

import (
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	maxProxyRoutes = 64
	routeIdleTime  = 90 * time.Second
)

// RoutePool belongs to one store. Only the transport is shared. Callers still
// build their own clients, requests and cookie state.
type RoutePool struct {
	mu      sync.Mutex
	entries map[string]*pooledRoute
	epoch   uint64
	closed  bool
}

type pooledRoute struct {
	pool     *RoutePool
	id       string
	revision int
	route    Route
	refs     int
	idle     time.Time
	timer    *time.Timer
}

// A copied Route still releases its operation's reference only once.
type routeLease struct {
	entry *pooledRoute
	once  sync.Once
}

var errPoolClosed = errors.New("proxy route pool closed")

// Acquire rechecks the database even on hits, since another process can edit
// a proxy. Do not hold the pool lock while waiting for a database connection.
func (p *RoutePool) Acquire(id string, resolve func() (int, *url.URL, error)) (Route, error) {
	for {
		p.mu.Lock()
		epoch, closed := p.epoch, p.closed
		p.mu.Unlock()
		if closed {
			return Route{}, errPoolClosed
		}
		revision, endpoint, err := resolve()
		if err != nil {
			return Route{}, err
		}

		p.mu.Lock()
		if epoch != p.epoch {
			// A commit or shutdown raced the lookup. Don't cache its result.
			p.mu.Unlock()
			continue
		}
		defer p.mu.Unlock()
		return p.acquireLocked(id, revision, endpoint)
	}
}

func (p *RoutePool) acquireLocked(id string, revision int, endpoint *url.URL) (Route, error) {
	e := p.entries[id]
	if e == nil || e.revision != revision {
		r, err := NewRoute(id+"/"+strconv.Itoa(revision), endpoint)
		if err != nil {
			return Route{}, err
		}
		r.Transport.IdleConnTimeout = routeIdleTime
		r.Transport.MaxIdleConns = 16
		if e != nil {
			p.retire(e)
			p.epoch++
		}
		if p.entries == nil {
			p.entries = make(map[string]*pooledRoute)
		}
		if len(p.entries) >= maxProxyRoutes {
			var oldest *pooledRoute
			for _, other := range p.entries {
				if other.refs == 0 && (oldest == nil || other.idle.Before(oldest.idle)) {
					oldest = other
				}
			}
			if oldest != nil {
				p.retire(oldest)
			}
		}
		// When every slot is busy this entry stays private. The last
		// reference closes it, just like an invalidated entry.
		e = &pooledRoute{pool: p, id: id, revision: revision, route: r}
		if len(p.entries) < maxProxyRoutes {
			p.entries[id] = e
		}
	}
	r := e.route
	r.lease = e.borrow()
	return r, nil
}

// Invalidate runs after a successful commit. Keep a newer revision that another
// caller may already have acquired between the commit and this notification.
func (p *RoutePool) Invalidate(id string, revision int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.epoch++
	if e := p.entries[id]; e != nil && (revision == 0 || e.revision < revision) {
		p.retire(e)
	}
}

func (p *RoutePool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.epoch++
	for _, e := range p.entries {
		p.retire(e)
	}
}

// retire and borrow run under the pool lock. Retired transports remain usable
// by their existing callers until the last operation releases them.
func (p *RoutePool) retire(e *pooledRoute) {
	delete(p.entries, e.id)
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	if e.refs == 0 {
		e.route.Close()
	}
}

func (e *pooledRoute) borrow() *routeLease {
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	e.refs++
	return &routeLease{entry: e}
}

func (l *routeLease) release() {
	l.once.Do(func() {
		e := l.entry
		p := e.pool
		p.mu.Lock()
		defer p.mu.Unlock()
		e.refs--
		if e.refs > 0 {
			return
		}
		if p.entries[e.id] != e {
			e.route.Close()
			return
		}
		e.idle = time.Now()
		e.timer = time.AfterFunc(routeIdleTime, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.entries[e.id] == e && e.refs == 0 && time.Since(e.idle) >= routeIdleTime {
				p.retire(e)
			}
		})
	})
}

// Hold lets a shared rate lookup finish after the initiating request leaves.
func (r Route) Hold() func() {
	if r.lease == nil {
		return func() {}
	}
	e := r.lease.entry
	e.pool.mu.Lock()
	lease := e.borrow()
	e.pool.mu.Unlock()
	return lease.release
}
