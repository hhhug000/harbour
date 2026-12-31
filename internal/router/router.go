// Package router proxies requests to upstreams chosen by Host header.
package router

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Table maps a lower-case host name to its upstreams. It is never modified
// once stored.
type Table map[string][]*url.URL

type Router struct {
	static  Table
	table   atomic.Pointer[Table]
	initial []netip.Prefix // trusted proxies from the stack
	trusted atomic.Pointer[[]netip.Prefix]
	proxy   *httputil.ReverseProxy
}

type targetsKey struct{}

// New creates a router. Static routes always win over the ones in Store.
func New(static map[string]*url.URL, trusted []netip.Prefix) *Router {
	r := &Router{static: Table{}, initial: trusted}
	r.trusted.Store(&trusted)
	for host, u := range static {
		r.static[host] = []*url.URL{u}
	}
	r.Store(Table{})
	r.proxy = &httputil.ReverseProxy{
		Rewrite:       r.rewrite,
		FlushInterval: -1, // stream every write
		Transport: &balancer{next: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 64,
			IdleConnTimeout:     90 * time.Second,
			DisableCompression:  true, // pass bodies through untouched
		}},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return // the client went away
			}
			slog.Warn("upstream failed", "host", req.Host, "error", err)
			http.Error(w, "The application is not responding.", http.StatusBadGateway)
		},
	}
	return r
}

// Store replaces the whole table; requests in flight keep their upstream.
func (r *Router) Store(t Table) { r.table.Store(&t) }

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	host := hostname(req.Host)
	targets := r.static[host]
	if targets == nil {
		targets = (*r.table.Load())[host]
	}
	if len(targets) == 0 {
		http.Error(w, "No application is deployed here.", http.StatusNotFound)
		return
	}
	r.proxy.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), targetsKey{}, targets)))
}

// balancer spreads requests over an app's servers. It moves on to another
// server only when no connection was made, so no request is ever sent twice.
type balancer struct {
	next    http.RoundTripper
	counter atomic.Uint64
	down    sync.Map // upstream host to the time it may be tried again
}

const cooldown = 5 * time.Second

func (b *balancer) RoundTrip(req *http.Request) (*http.Response, error) {
	targets := req.Context().Value(targetsKey{}).([]*url.URL)
	offset := int(b.counter.Add(1) % uint64(len(targets)))
	var up, resting []*url.URL
	for i := range targets {
		t := targets[(i+offset)%len(targets)]
		if until, ok := b.down.Load(t.Host); ok && time.Now().Before(until.(time.Time)) {
			resting = append(resting, t)
		} else {
			up = append(up, t)
		}
	}
	var err error
	for _, t := range append(up, resting...) {
		attempt := req.Clone(req.Context())
		attempt.URL.Scheme, attempt.URL.Host = t.Scheme, t.Host
		if req.Body != nil { // a failed dial closes the body; keep it for the next try
			attempt.Body = io.NopCloser(req.Body)
		}
		var res *http.Response
		if res, err = b.next.RoundTrip(attempt); err == nil {
			b.down.Delete(t.Host)
			return res, nil
		}
		var op *net.OpError
		if !errors.As(err, &op) || op.Op != "dial" || req.Context().Err() != nil {
			return nil, err
		}
		b.down.Store(t.Host, time.Now().Add(cooldown))
	}
	return nil, err
}

// rewrite keeps the original Host. ReverseProxy has already removed the
// forwarding headers from Out; they come back only if NPM sent them.
func (r *Router) rewrite(p *httputil.ProxyRequest) {
	p.SetURL(p.In.Context().Value(targetsKey{}).([]*url.URL)[0]) // balancer picks the host
	p.Out.Host = p.In.Host
	if !r.isTrusted(p.In.RemoteAddr) {
		p.Out.Header.Del("X-Real-Ip")
		p.SetXForwarded()
		return
	}
	p.Out.Header["X-Forwarded-For"] = p.In.Header["X-Forwarded-For"]
	p.SetXForwarded() // appends NPM's own address
	for _, h := range []string{"X-Forwarded-Proto", "X-Forwarded-Host"} {
		if v := p.In.Header.Get(h); v != "" {
			p.Out.Header.Set(h, v)
		}
	}
}

func (r *Router) isTrusted(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	addr := ap.Addr().Unmap()
	for _, p := range *r.trusted.Load() {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
