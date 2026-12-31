package router

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
)

func start(t *testing.T, h http.HandlerFunc, trusted ...string) (*httptest.Server, *Router) {
	t.Helper()
	up := httptest.NewServer(h)
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	var prefixes []netip.Prefix
	for _, p := range trusted {
		prefixes = append(prefixes, netip.MustParsePrefix(p))
	}
	r := New(nil, prefixes)
	r.Store(Table{"app.example.com": {u}})
	front := httptest.NewServer(r)
	t.Cleanup(front.Close)
	return front, r
}

func get(t *testing.T, front, host string, h http.Header) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", front+"/", nil)
	req.Host = host
	for k, v := range h {
		req.Header[k] = v
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func echo(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "%s|%s|%s|%s", r.Host, r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-For"), r.Header.Get("X-Real-Ip"))
}

func TestForwardingHeaders(t *testing.T) {
	sent := http.Header{"X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"203.0.113.9"}, "X-Real-Ip": {"203.0.113.9"}}

	front, _ := start(t, echo, "127.0.0.0/8")
	if _, body := get(t, front.URL, "app.example.com", sent); body != "app.example.com|https|203.0.113.9, 127.0.0.1|203.0.113.9" {
		t.Errorf("trusted: %s", body)
	}
	front, _ = start(t, echo, "10.0.0.0/8")
	if _, body := get(t, front.URL, "app.example.com", sent); body != "app.example.com|http|127.0.0.1|" {
		t.Errorf("untrusted headers were kept: %s", body)
	}
}

func TestLookup(t *testing.T) {
	front, r := start(t, echo)
	for host, want := range map[string]int{"APP.example.com:443": 200, "app.example.com.": 200, "other.example.com": 404} {
		if got, _ := get(t, front.URL, host, nil); got != want {
			t.Errorf("%s: %d, want %d", host, got, want)
		}
	}
	dead, _ := url.Parse("http://127.0.0.1:1")
	r.Store(Table{"app.example.com": {dead}})
	if got, _ := get(t, front.URL, "app.example.com", nil); got != 502 {
		t.Errorf("dead upstream: %d", got)
	}
}

func TestFailover(t *testing.T) {
	front, r := start(t, func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) })
	live := (*r.table.Load())["app.example.com"][0]
	dead, _ := url.Parse("http://127.0.0.1:1")
	r.Store(Table{"app.example.com": {dead, live, dead}})
	for range 6 {
		req, _ := http.NewRequest("POST", front.URL, strings.NewReader("payload"))
		req.Host = "app.example.com"
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(body) != "payload" {
			t.Fatalf("%d %q", res.StatusCode, body)
		}
	}
}

func TestNoRetryAfterSending(t *testing.T) {
	var hits atomic.Int32
	front, r := start(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		panic(http.ErrAbortHandler)
	})
	live := (*r.table.Load())["app.example.com"][0]
	r.Store(Table{"app.example.com": {live, live}})
	req, _ := http.NewRequest("POST", front.URL, strings.NewReader("order"))
	req.Host = "app.example.com"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 502 || hits.Load() != 1 {
		t.Fatalf("status %d after %d attempts", res.StatusCode, hits.Load())
	}
}

func TestFollowSurvivesControlOutage(t *testing.T) {
	routes := agentapi.Routes{Version: "1", Hosts: map[string][]string{"a.example.com": {"http://10.0.0.1:20000"}}}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Query().Get("version") == "1" {
			<-r.Context().Done()
			return
		}
		json.NewEncoder(w).Encode(routes)
	}))
	u, _ := url.Parse(control.URL)
	dir := t.TempDir()
	has := func(r *Router) bool {
		for range 100 {
			if len((*r.table.Load())["a.example.com"]) == 1 {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	first, done := New(nil, nil), make(chan struct{})
	go func() { first.Follow(ctx, u, "secret", dir); close(done) }()
	if !has(first) {
		t.Fatal("routes did not arrive")
	}
	cancel()
	<-done
	control.CloseClientConnections()
	control.Close()

	ctx, cancel = context.WithCancel(context.Background())
	restarted, done := New(nil, nil), make(chan struct{})
	go func() { restarted.Follow(ctx, u, "secret", dir); close(done) }()
	if !has(restarted) {
		t.Fatal("saved routes were not used")
	}
	cancel()
	<-done
}

func TestStreaming(t *testing.T) {
	release := make(chan struct{})
	front, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "first\n")
		w.(http.Flusher).Flush()
		<-release
	})
	defer close(release)
	req, _ := http.NewRequest("GET", front.URL, nil)
	req.Host = "app.example.com"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || line != "first\n" {
		t.Fatalf("%q, %v", line, err)
	}
}

func TestUpgrade(t *testing.T) {
	front, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		rw.Flush()
		line, _ := rw.ReadString('\n')
		fmt.Fprint(rw, "echo "+line)
		rw.Flush()
	})
	conn, err := net.Dial("tcp", strings.TrimPrefix(front.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: app.example.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil || res.StatusCode != 101 {
		t.Fatalf("%v, %v", res, err)
	}
	fmt.Fprint(conn, "hello\n")
	if line, err := br.ReadString('\n'); err != nil || line != "echo hello\n" {
		t.Fatalf("%q, %v", line, err)
	}
}
