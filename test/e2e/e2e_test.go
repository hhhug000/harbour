//go:build e2e

// Package e2e runs the control plane, the router and three agents against the
// local Docker daemon. Run it with scripts/test.sh.
package e2e

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhhug000/harbour/internal/agent"
	"github.com/hhhug000/harbour/internal/api"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/db"
	"github.com/hhhug000/harbour/internal/dbtest"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/router"
	"github.com/hhhug000/harbour/internal/source"
	"github.com/jackc/pgx/v5/pgxpool"
)

type world struct {
	t         *testing.T
	pool      *pgxpool.Pool
	engine    *rollout.Engine
	control   *httptest.Server
	front     *httptest.Server
	agents    []context.CancelFunc
	agentDone []chan struct{}
	nodes     []apps.Node
	cookie    string
	stop      func() // stops the rollout workers
}

const loopback = "127.0.0.1"

func setup(t *testing.T) *world {
	registry := os.Getenv("HARBOUR_TEST_REGISTRY")
	if registry == "" {
		t.Fatal("HARBOUR_TEST_REGISTRY is not set; use scripts/test.sh")
	}
	ctx := context.Background()
	w := &world{t: t, pool: dbtest.Pool(t)}
	if err := db.Migrate(ctx, w.pool); err != nil {
		t.Fatal(err)
	}
	var handler http.Handler
	w.control = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { handler.ServeHTTP(rw, r) }))
	publicURL, _ := url.Parse(w.control.URL)
	sealer, _ := crypto.NewSealer(make([]byte, 32))
	appsSvc := &apps.Service{Pool: w.pool, Sealer: sealer, Zone: "apps.test", PublicURL: publicURL}
	w.engine = &rollout.Engine{
		Pool: w.pool, Apps: appsSvc, Registry: config.Registry{Prefix: registry}, DataDir: t.TempDir(),
		Build: config.Build{MemoryMB: 1024, CPUMillis: 2000, PIDs: 1024, TimeoutMinutes: 3},
		Git:   &source.Git{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}},
		Drain: time.Second, ClaimTimeout: 4 * time.Second,
	}
	authSvc := auth.New(w.pool, sealer, config.Control{PublicURL: publicURL})
	var err error
	handler, err = api.New(api.Deps{
		DB: w.pool, Auth: authSvc, Apps: appsSvc, Rollout: w.engine, GitHub: &github.Service{}, PublicURL: publicURL,
		RouterToken: "router", MaxUploadBytes: 10 << 20, Dist: fstest.MapFS{"index.html": {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	if err := w.pool.QueryRow(ctx, `INSERT INTO users (display_name, is_admin) VALUES ('admin', true) RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	w.cookie = w.session(authSvc, admin)

	w.startEngine()
	tokens := map[string]string{}
	for i := range 3 {
		tokens[fmt.Sprintf("server-%d", i+1)] = strings.Repeat(fmt.Sprint(i), 32)
	}
	if err := appsSvc.EnsureNodes(ctx, tokens); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		w.agents, w.agentDone = append(w.agents, nil), append(w.agentDone, nil)
		w.startAgent(i)
	}
	if w.nodes, err = appsSvc.Nodes(ctx); err != nil {
		t.Fatal(err)
	}

	r := router.New(nil, nil)
	followCtx, stopFollow := context.WithCancel(ctx)
	followed := make(chan struct{})
	go func() { r.Follow(followCtx, publicURL, "router", t.TempDir()); close(followed) }()
	w.front = httptest.NewServer(r)

	t.Cleanup(func() {
		for i := range w.agents {
			w.stopAgent(i)
		}
		stopFollow()
		<-followed
		w.stop()
		w.front.Close()
		w.control.CloseClientConnections()
		w.control.Close()
		for _, n := range w.nodes { // only containers of this run
			out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=harbour.node="+n.ID).Output()
			if ids := strings.Fields(string(out)); len(ids) > 0 {
				exec.Command("docker", append([]string{"rm", "-fv"}, ids...)...).Run()
			}
		}
		rows, _ := w.pool.Query(ctx, `SELECT id::text FROM apps`)
		for rows.Next() {
			var id string
			rows.Scan(&id)
			exec.Command("docker", "network", "rm", "harbour-app-"+id).Run()
		}
	})
	return w
}

func (w *world) session(svc *auth.Service, user string) string {
	token, err := svc.StartSession(context.Background(), user, "test", "")
	if err != nil {
		w.t.Fatal(err)
	}
	return "harbour_session=" + token
}

func (w *world) startEngine() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.engine.Run(ctx, 4); close(done) }()
	w.stop = sync.OnceFunc(func() { cancel(); <-done })
}

func (w *world) startAgent(i int) {
	u, _ := url.Parse(w.control.URL)
	ctx, cancel := context.WithCancel(context.Background())
	a, err := agent.New(ctx, u, strings.Repeat(fmt.Sprint(i), 32), netip.MustParseAddr(loopback))
	if err != nil {
		w.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { a.Run(ctx); a.Close(); close(done) }()
	w.agents[i], w.agentDone[i] = cancel, done
}

func (w *world) stopAgent(i int) { w.agents[i](); <-w.agentDone[i] }

func (w *world) callAs(cookie, method, path string, in, out any) int {
	w.t.Helper()
	var body io.Reader
	switch v := in.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(v)
	default:
		b, _ := json.Marshal(v)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, w.control.URL+path, body)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Origin", w.control.URL)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			w.t.Fatalf("%s %s: %s", method, path, raw)
		}
	} else if res.StatusCode >= 400 {
		w.t.Logf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	return res.StatusCode
}

func (w *world) call(method, path string, in, out any) {
	w.t.Helper()
	if status := w.callAs(w.cookie, method, path, in, out); status >= 300 {
		w.t.Fatalf("%s %s: status %d", method, path, status)
	}
}

func (w *world) settings(name string) map[string]any {
	ids := []string{}
	for _, n := range w.nodes {
		ids = append(ids, n.ID)
	}
	return map[string]any{
		"name": name, "subdomain": name, "sourceType": "zip", "dockerfilePath": "Dockerfile", "containerPort": 80, "memoryMb": 64, "cpuMillis": 500,
		"strategy": "sequential", "soakSeconds": 0, "failurePolicy": "rollback", "healthPath": "/", "healthTimeout": 20, "nodeIds": ids, "autoDeploy": true,
	}
}

func (w *world) create(settings map[string]any) string {
	w.t.Helper()
	var out struct{ ID string }
	w.call("POST", "/api/apps", settings, &out)
	return out.ID
}

func site(files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		f, _ := zw.Create(name)
		io.WriteString(f, body)
	}
	zw.Close()
	return buf.Bytes()
}

func page(text string) []byte { return site(map[string]string{"index.html": text}) }

func (w *world) upload(app string, zip []byte) string {
	w.t.Helper()
	var out struct{ ID string }
	w.call("POST", "/api/apps/"+app+"/upload", zip, &out)
	return out.ID
}

func (w *world) status(id string) rollout.Deployment {
	w.t.Helper()
	d, err := w.engine.Get(context.Background(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return d
}

func (w *world) waitFor(id, want string) {
	w.t.Helper()
	for deadline := time.Now().Add(100 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if d := w.status(id); d.FinishedAt != nil {
			if d.Status != want {
				w.dump(id)
				w.t.Fatalf("deployment %d ended %s, want %s", d.Number, d.Status, want)
			}
			return
		}
	}
	w.dump(id)
	w.t.Fatal("deployment did not finish")
}

func (w *world) dump(id string) {
	steps, _ := w.engine.Steps(context.Background(), id)
	for _, s := range steps {
		msg := ""
		if s.Error != nil {
			msg = *s.Error
		}
		w.t.Logf("step %-8s %-9s %s", s.Kind, s.State, msg)
	}
	lines, _ := w.engine.Logs(context.Background(), id, 0)
	for _, l := range lines[max(0, len(lines)-40):] {
		w.t.Log(l.Stream, l.Line)
	}
}

// waitStep waits until a step of the given kind reaches a state.
func (w *world) waitStep(id, kind, state string) {
	w.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		steps, err := w.engine.Steps(context.Background(), id)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, s := range steps {
			if s.Kind == kind && s.State == state {
				return
			}
		}
	}
	w.dump(id)
	w.t.Fatalf("no %s step became %s", kind, state)
}

func (w *world) get(host string) (int, string) {
	req, _ := http.NewRequest("GET", w.front.URL, nil)
	req.Host = host
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// serves asserts the versions running on the servers, in server order.
func (w *world) serves(app string, want ...string) {
	w.t.Helper()
	var a apps.App
	w.call("GET", "/api/apps/"+app, nil, &a)
	rows, err := w.pool.Query(context.Background(), `
		SELECT i.host_port FROM app_instances i JOIN nodes n ON n.id = i.node_id WHERE i.app_id = $1 AND i.state = 'live' ORDER BY n.name`, app)
	if err != nil {
		w.t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var port int
		rows.Scan(&port)
		res, err := http.Get(fmt.Sprintf("http://%s:%d/", loopback, port))
		if err != nil {
			w.t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		got = append(got, string(b))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		w.t.Fatalf("servers run %v, want %v", got, want)
	}
	// Nothing may be left behind beside the live containers.
	out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=harbour.app="+app).Output()
	if n := len(strings.Fields(string(out))); n != len(want) {
		w.t.Fatalf("%d containers exist, want %d", n, len(want))
	}
}

// load sends constant traffic and reports every response that is not 200.
func (w *world) load(host string) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var total, bad atomic.Int64
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				if status, body := w.get(host); status != 200 {
					if bad.Add(1) <= 5 && ctx.Err() == nil {
						w.t.Logf("request failed: %d %s", status, body)
					}
				}
				total.Add(1)
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	halt := sync.OnceFunc(func() { cancel(); wg.Wait() })
	w.t.Cleanup(halt)
	return func() {
		w.t.Helper()
		halt()
		if bad.Load() > 0 || total.Load() < 50 {
			w.t.Errorf("%d of %d requests failed", bad.Load(), total.Load())
		}
	}
}

func TestRolloutLifecycle(t *testing.T) {
	t.Parallel()
	w := setup(t)
	app := w.create(w.settings("site"))
	host := "site.apps.test"

	// First deployment, watched through the event stream.
	v1 := w.upload(app, page("v1"))
	req, _ := http.NewRequest("GET", w.control.URL+"/api/deployments/"+v1+"/events", nil)
	req.Header.Set("Cookie", w.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	events := map[string]int{}
	var text strings.Builder
	for sc := bufio.NewScanner(res.Body); sc.Scan(); {
		if e, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			events[e]++
		}
		text.WriteString(sc.Text())
	}
	res.Body.Close()
	if events["log"] < 5 || events["state"] < 3 || events["done"] != 1 || !strings.Contains(text.String(), "static site") {
		t.Fatalf("event stream: %v", events)
	}
	w.waitFor(v1, "succeeded")
	w.serves(app, "v1", "v1", "v1")

	// An update under load drops nothing.
	stop := w.load(host)
	w.waitFor(w.upload(app, page("v2")), "succeeded")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// Going back to an older image needs no build.
	var again struct{ ID string }
	w.call("POST", "/api/deployments/"+v1+"/redeploy", nil, &again)
	w.waitFor(again.ID, "succeeded")
	w.serves(app, "v1", "v1", "v1")

	// Dropping servers removes the app from them.
	s := w.settings("site")
	s["nodeIds"] = []string{w.nodes[2].ID}
	w.call("PUT", "/api/apps/"+app, s, nil)
	stop = w.load(host)
	w.waitFor(w.upload(app, page("v3")), "succeeded")
	stop()
	w.serves(app, "v3")

	// Deleting the app removes everything.
	w.call("DELETE", "/api/apps/"+app, nil, nil)
	for range 200 {
		if w.callAs(w.cookie, "GET", "/api/apps/"+app, nil, nil) == 404 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=harbour.app="+app).Output(); len(out) > 0 {
		t.Fatal("containers survived the app")
	}
	time.Sleep(time.Second)
	if status, _ := w.get(host); status != 404 {
		t.Fatalf("deleted app answers %d", status)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	w := setup(t)
	s := w.settings("site")
	s["healthTimeout"] = 5
	app := w.create(s)
	host := "site.apps.test"
	w.waitFor(w.upload(app, page("v2")), "succeeded")

	// A version that never becomes healthy never gets traffic.
	stop := w.load(host)
	w.waitFor(w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN rm /usr/share/nginx/html/index.html"})), "failed")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// Server 2 disappears after server 1 was switched: roll back.
	w.stopAgent(1)
	stop = w.load(host)
	w.waitFor(w.upload(app, page("v3")), "rolled_back")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// The same with abort leaves server 1 on the new version.
	s["failurePolicy"] = "abort"
	w.call("PUT", "/api/apps/"+app, s, nil)
	w.waitFor(w.upload(app, page("v4")), "failed")
	w.serves(app, "v4", "v2", "v2")

	// Once the server is back, the next deployment evens things out.
	w.startAgent(1)
	w.waitFor(w.upload(app, page("v5")), "succeeded")
	w.serves(app, "v5", "v5", "v5")
}

func TestCanaryAndRestart(t *testing.T) {
	t.Parallel()
	w := setup(t)
	s := w.settings("canary")
	s["strategy"], s["soakSeconds"] = "canary", 3
	app := w.create(s)
	w.call("PATCH", "/api/apps/"+app+"/env", map[string]any{"set": map[string]string{"GREETING": "from env"}}, nil)

	// The control plane stops during the build and again during the rollout.
	image := site(map[string]string{"Dockerfile": "FROM nginx:alpine\nCMD [\"sh\", \"-c\", \"printf \\\"$GREETING\\\" > /usr/share/nginx/html/index.html; exec nginx -g 'daemon off;'\"]"})
	first := w.upload(app, image)
	w.waitStep(first, "build", "running")
	w.stop()
	w.startEngine()
	w.waitStep(first, "soak", "running")
	w.stop()
	w.startEngine()
	w.waitFor(first, "succeeded")
	w.serves(app, "from env", "from env", "from env")

	// Cancelling while the canary is watched puts the old version back.
	s["soakSeconds"] = 60
	w.call("PUT", "/api/apps/"+app, s, nil)
	stop := w.load("canary.apps.test")
	second := w.upload(app, page("new"))
	w.waitStep(second, "soak", "running")
	time.Sleep(500 * time.Millisecond)
	seen := map[string]bool{}
	for range 12 {
		_, body := w.get("canary.apps.test")
		seen[body] = true
	}
	if !seen["new"] || !seen["from env"] {
		t.Errorf("a canary should share traffic with the old version, saw %v", seen)
	}
	w.call("POST", "/api/deployments/"+second+"/cancel", nil, nil)
	w.waitFor(second, "cancelled")
	stop()
	w.serves(app, "from env", "from env", "from env")

	// A canary that breaks while watched is rolled back too.
	third := w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nCMD [\"sh\", \"-c\", \"(sleep 6; rm /usr/share/nginx/html/index.html) & exec nginx -g 'daemon off;'\"]"}))
	w.waitFor(third, "rolled_back")
	w.serves(app, "from env", "from env", "from env")
}

func TestSourcesAndPermissions(t *testing.T) {
	t.Parallel()
	w := setup(t)

	// A git repository, with a branch.
	root := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q", "-b", "live", "work")
	os.MkdirAll(filepath.Join(root, "work/public"), 0o755)
	os.WriteFile(filepath.Join(root, "work/public/index.html"), []byte("from git"), 0o644)
	git("-C", "work", "add", ".")
	git("-C", "work", "commit", "-q", "-m", "hello")
	git("clone", "-q", "--bare", "work", "repo.git")
	path, _ := exec.Command("git", "--exec-path").Output()
	srv := httptest.NewServer(&cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(path)), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}})
	defer srv.Close()
	s := w.settings("repo")
	s["sourceType"], s["gitUrl"], s["gitBranch"], s["containerPort"] = "git", srv.URL+"/repo.git", "live", 8080
	app := w.create(s)
	var out struct{ ID string }
	w.call("POST", "/api/apps/"+app+"/deploy", nil, &out)
	w.waitFor(out.ID, "succeeded")
	w.serves(app, "from git", "from git", "from git")
	if d := w.status(out.ID); d.Message == nil || *d.Message != "hello" {
		t.Fatalf("commit was not recorded: %+v", d)
	}

	// A build error ends the deployment and leaves the app running.
	zipApp := w.create(w.settings("broken"))
	id := w.upload(zipApp, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN echo reason-for-failure && false"}))
	w.waitFor(id, "failed")
	lines, _ := w.engine.Logs(context.Background(), id, 0)
	if !strings.Contains(fmt.Sprint(lines), "reason-for-failure") {
		t.Fatal("the build output is missing from the log")
	}

	// Permissions.
	ctx := context.Background()
	var user string
	if err := w.pool.QueryRow(ctx, `INSERT INTO users (display_name) VALUES ('eve') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	publicURL, _ := url.Parse(w.control.URL)
	eve := w.session(auth.New(w.pool, nil, config.Control{PublicURL: publicURL}), user)
	expect := func(want int, method, path string, in any) {
		t.Helper()
		if got := w.callAs(eve, method, path, in, nil); got != want {
			t.Errorf("%s %s: %d, want %d", method, path, got, want)
		}
	}
	expect(403, "POST", "/api/apps", w.settings("team-x"))
	w.call("POST", "/api/grants", map[string]any{"pattern": "team-*", "userId": user}, nil)
	expect(200, "POST", "/api/apps", w.settings("team-x"))
	expect(403, "POST", "/api/apps", w.settings("other"))
	expect(409, "POST", "/api/apps", w.settings("team-x"))
	w.call("POST", "/api/reserved", map[string]any{"label": "team-secret"}, nil)
	expect(409, "POST", "/api/apps", w.settings("team-secret"))
	expect(404, "GET", "/api/apps/"+app, nil)
	expect(404, "POST", "/api/apps/"+app+"/deploy", nil)
	expect(404, "GET", "/api/deployments/"+id+"/events", nil)
	expect(403, "GET", "/api/users", nil)
	expect(403, "POST", "/api/nodes", map[string]any{"name": "rogue"})

	// Withdrawing the grant stops further deployments.
	var mine []apps.App
	w.callAs(eve, "GET", "/api/apps", nil, &mine)
	if len(mine) != 1 {
		t.Fatalf("eve sees %d apps", len(mine))
	}
	if _, err := w.pool.Exec(ctx, `DELETE FROM domain_acls`); err != nil {
		t.Fatal(err)
	}
	expect(403, "POST", "/api/apps/"+mine[0].ID+"/upload", page("x"))
	if got := w.callAs(w.cookie, "POST", "/api/apps/"+zipApp+"/upload", site(map[string]string{"../evil": ""}), nil); got != 400 {
		t.Errorf("malicious ZIP: %d", got)
	}
}
