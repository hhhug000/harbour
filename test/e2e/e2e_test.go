//go:build e2e

// Package e2e runs the control plane, the router and three agents against the
// local Docker daemon. Run it with scripts/test.sh.
package e2e

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhhug000/harbour/internal/agent"
	"github.com/hhhug000/harbour/internal/api"
	"github.com/hhhug000/harbour/internal/applogs"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/db"
	"github.com/hhhug000/harbour/internal/dbtest"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/router"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/hhhug000/harbour/internal/settings/settingstest"
	"github.com/jackc/pgx/v5/pgxpool"
)

type world struct {
	t         *testing.T
	pool      *pgxpool.Pool
	store     *settings.Store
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

func setup(t *testing.T, change ...func(*settings.Settings)) *world {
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
	store := settingstest.Store(t, w.pool, sealer, w.control.URL, func(s *settings.Settings) {
		s.Builds.Registry, s.Builds.AllowPrivate = registry, []string{"127.0.0.0/8"}
		s.Rollout.DrainSeconds, s.Rollout.OfflineSeconds = 1, 4
		s.Limits.MemoryMB, s.Limits.CPUMillis, s.Limits.HealthTimeout = 64, 500, 20
		s.Scaling.Enabled, s.Scaling.MinCopies = false, 3 // one per server
		s.General.Screenshots = false
		for _, f := range change {
			f(s)
		}
	})
	w.store = store
	appsSvc := &apps.Service{Pool: w.pool, Sealer: sealer, Config: store}
	w.engine = &rollout.Engine{Pool: w.pool, Apps: appsSvc, DataDir: t.TempDir()}
	authSvc := auth.New(w.pool, sealer, store, config.Control{})
	var err error
	handler, err = api.New(api.Deps{
		DB: w.pool, Auth: authSvc, Apps: appsSvc, Rollout: w.engine, GitHub: &github.Service{}, Settings: store, Logs: applogs.NewHub(),
		RouterToken: "router", Dist: fstest.MapFS{"index.html": {}},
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
	return map[string]any{
		"name": name, "subdomain": name, "sourceType": "zip", "dockerfilePath": "Dockerfile", "containerPort": 80,
		"healthPath": "/", "multiServer": true, "autoDeploy": true,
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

// Without a Dockerfile, a port or a health check path, Harbour finds out how to
// run a project. The variables are there while it is built, too.
func TestDetection(t *testing.T) {
	t.Parallel()
	w := setup(t)
	s := w.settings("auto")
	s["dockerfilePath"], s["containerPort"], s["healthPath"] = "", 0, ""
	app := w.create(s)
	w.call("PATCH", "/api/apps/"+app+"/env", map[string]any{"set": map[string]string{"WORD": "it's $HOME"}}, nil)
	id := w.upload(app, site(map[string]string{
		"README.md":        "",
		"web/package.json": `{"scripts":{"build":"node build.js","start":"node server.js"}}`,
		"web/build.js":     `require("fs").writeFileSync("word", "built with " + process.env.WORD + " for " + new URL(process.env.HARBOUR_URL).hostname)`,
		"web/server.js": `const word = require("fs").readFileSync("word", "utf8")
require("http").createServer((q, r) => { r.statusCode = 404; r.end(word) }).listen(4321)`,
	}))
	w.waitFor(id, "succeeded")
	if d := w.status(id); d.Framework == nil || *d.Framework != "Node.js" {
		t.Fatalf("framework: %+v", d)
	}
	built := "built with it's $HOME for auto.apps.test"
	w.serves(app, built, built, built)

	// nginx exposes port 80 itself, but this one listens on 8080.
	id = w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN sed -i 's/ 80;/ 8080;/' /etc/nginx/conf.d/default.conf && echo own > /usr/share/nginx/html/index.html\nEXPOSE 8080"}))
	w.waitFor(id, "succeeded")
	w.serves(app, "own\n", "own\n", "own\n")

	id = w.upload(app, site(map[string]string{"main.rs": ""}))
	w.waitFor(id, "failed")
	if d := w.status(id); d.Error == nil || !strings.Contains(*d.Error, "needs a Dockerfile") {
		t.Fatalf("error: %+v", d)
	}
	w.serves(app, "own\n", "own\n", "own\n")
}

// A server gets its own address in the variable its framework reads, unless the
// project sets one. Placeholder addresses in the code are reported, not changed.
func TestSiteAddress(t *testing.T) {
	t.Parallel()
	w := setup(t)
	s := w.settings("shop")
	s["dockerfilePath"], s["containerPort"], s["healthPath"] = "", 0, ""
	app := w.create(s)
	const config = "export default {\n  paths: { origin: 'https://example.com' },\n}\n"
	code := map[string]string{
		"package.json":     `{"scripts":{"build":"node make.js"},"dependencies":{"@sveltejs/kit":"file:./kit"}}`,
		"kit/package.json": `{"name":"@sveltejs/kit","version":"3.0.0"}`,
		"svelte.config.js": config,
		"make.js": `const fs = require("fs"); fs.mkdirSync("build")
fs.writeFileSync("build/config", fs.readFileSync("svelte.config.js"))
fs.writeFileSync("build/index.js", 'require("http").createServer((q, r) => r.end(new URL(process.env.ORIGIN).hostname + " " + require("fs").readFileSync("build/config"))).listen(process.env.PORT)')`,
	}
	warnings := func(id string) (n int) {
		if err := w.pool.QueryRow(context.Background(), `SELECT count(*) FROM deployment_logs WHERE deployment_id = $1 AND stream = 'stderr'
			AND (line LIKE 'Warning: svelte.config.js line 2 %' OR line = '  Change to: paths: { origin: process.env.HARBOUR_URL || ''https://example.com'' },')`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	id := w.upload(app, site(code))
	w.waitFor(id, "succeeded")
	live := "shop.apps.test " + config
	w.serves(app, live, live, live)
	if n := warnings(id); n != 2 {
		t.Fatalf("%d warning lines", n)
	}

	w.call("PATCH", "/api/apps/"+app+"/env", map[string]any{"set": map[string]string{"ORIGIN": "https://mine.test"}}, nil)
	code["svelte.config.js"] = "export default {}"
	id = w.upload(app, site(code))
	w.waitFor(id, "succeeded")
	own := "mine.test export default {}"
	w.serves(app, own, own, own)
	if n := warnings(id); n != 0 {
		t.Fatalf("%d warning lines", n)
	}
}

// The registry keeps the last successful versions and whatever runs.
func TestRegistryCleanup(t *testing.T) {
	t.Parallel()
	w := setup(t, func(s *settings.Settings) { s.Builds.KeepVersions, s.Scaling.MinCopies = 2, 1 })
	ctx := context.Background()
	app := w.create(w.settings("tidy"))
	type image struct{ id, name, digest string }
	running := image{id: w.upload(app, page("one"))}
	w.waitFor(running.id, "succeeded")
	var ref string
	if err := w.pool.QueryRow(ctx, `SELECT image_ref, image_digest FROM deployments WHERE id = $1`, running.id).Scan(&ref, &running.digest); err != nil {
		t.Fatal(err)
	}
	host, name, _ := strings.Cut(strings.TrimSuffix(ref, ":1"), "/")
	running.name = "running"
	registry := func(method, path, contentType string, body []byte) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, "http://"+host+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	// Later versions are small images pushed by hand; building them is slow.
	version := func(number int, status string) image {
		t.Helper()
		const manifestType = "application/vnd.oci.image.manifest.v1+json"
		config := []byte(fmt.Sprintf(`{"version":%d}`, number))
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(config))
		location, _ := url.Parse(registry("POST", "/v2/"+name+"/blobs/uploads/", "", nil).Header.Get("Location"))
		registry("PUT", location.Path+"?"+location.RawQuery+"&digest="+digest, "application/octet-stream", config)
		res := registry("PUT", fmt.Sprintf("/v2/%s/manifests/%d", name, number), manifestType, fmt.Appendf(nil,
			`{"schemaVersion":2,"mediaType":"%s","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"%s","size":%d},"layers":[]}`, manifestType, digest, len(config)))
		i := image{name: fmt.Sprintf("%d, %s", number, status), digest: res.Header.Get("Docker-Content-Digest")}
		if err := w.pool.QueryRow(ctx, `
			INSERT INTO deployments (app_id, number, trigger, config, status, finished_at, image_ref, image_digest)
			VALUES ($1, $2, 'upload', '{}', $3, now(), $4, $5) RETURNING id`, app, number, status, fmt.Sprintf("%s/%s:%d", host, name, number), i.digest).Scan(&i.id); err != nil {
			t.Fatal(err)
		}
		return i
	}
	stored := func(i image) bool {
		return registry("HEAD", "/v2/"+name+"/manifests/"+i.digest, "", nil).StatusCode == 200
	}
	clean := func() {
		t.Helper()
		if err := w.engine.CleanRegistry(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check := func(i image, want bool) {
		t.Helper()
		if stored(i) != want {
			t.Errorf("image of version %s is stored: %v", i.name, !want)
		}
		if (w.status(i.id).Digest != nil) != want {
			t.Errorf("version %s can be run again: %v", i.name, !want)
		}
	}
	oldest, failed, older := version(2, "succeeded"), version(3, "failed"), version(4, "succeeded")
	newer, newest := version(5, "succeeded"), version(6, "failed")
	if !stored(oldest) || !stored(newest) {
		t.Fatal("the images were not pushed")
	}
	var busy string
	if err := w.pool.QueryRow(ctx, `INSERT INTO deployments (app_id, number, trigger, config) VALUES ($1, 7, 'upload', '{}') RETURNING id`, app).Scan(&busy); err != nil {
		t.Fatal(err)
	}
	clean()
	check(oldest, true) // not while a deployment waits: it may need the image
	if _, err := w.pool.Exec(ctx, `DELETE FROM deployments WHERE id = $1`, busy); err != nil {
		t.Fatal(err)
	}
	clean()
	check(running, true)
	check(oldest, false)
	check(failed, false)
	check(older, true)
	check(newer, true)
	check(newest, true)
	if status := w.callAs(w.cookie, "POST", "/api/deployments/"+oldest.id+"/redeploy", nil, nil); status != 409 {
		t.Errorf("ran a deleted version again: %d", status)
	}

	w.call("DELETE", "/api/apps/"+app, nil, nil)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		var left int
		if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM apps`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the project was not deleted")
		}
	}
	clean()
	for _, i := range []image{running, older, newer, newest} {
		if stored(i) {
			t.Errorf("image of version %s outlived its project", i.name)
		}
	}
}

// The harbour command signs in through the dashboard and deploys a folder.
func TestCommand(t *testing.T) {
	t.Parallel()
	w := setup(t, func(s *settings.Settings) { s.Scaling.MinCopies = 1 })
	command := filepath.Join(t.TempDir(), "harbour")
	if out, err := exec.Command("go", "build", "-o", command, "../../cmd/harbour-cli").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	home, dir := t.TempDir(), filepath.Join(t.TempDir(), "My Site")
	files := map[string]string{"index.html": "from my folder", ".env": "SECRET=1", "node_modules/x": "x"}
	for name, body := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prepare := func(args ...string) *exec.Cmd {
		cmd := exec.Command(command, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")} // no display, so no browser opens
		return cmd
	}
	run := func(wantCode int, args ...string) string {
		t.Helper()
		cmd := prepare(args...)
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != wantCode {
			t.Fatalf("harbour %v ended with %d, want %d:\n%s", args, code, wantCode, out)
		}
		return string(out)
	}
	has := func(out string, want ...string) {
		t.Helper()
		for _, part := range want {
			if !strings.Contains(out, part) {
				t.Fatalf("%q is missing in:\n%s", part, out)
			}
		}
	}

	has(run(1, "deploy", "--name", "x"), "not signed in")
	login := prepare("login", w.control.URL)
	stderr, err := login.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := login.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stderr)
	for lines.Scan() {
		page, err := url.Parse(strings.TrimSpace(lines.Text()))
		if err == nil && page.Path == "/cli" {
			w.call("POST", "/api/cli/approve", map[string]string{"request": page.Query().Get("request"), "name": page.Query().Get("name")}, nil)
		}
	}
	if err := login.Wait(); err != nil {
		t.Fatal(err)
	}
	has(run(0, "whoami"), " at "+w.control.URL)

	has(run(1, "deploy"), "--name") // nobody is there to ask
	out := run(0, "deploy", "--name", "My Site")
	has(out, "Left out .env", "Uploading 1 files", "Detected Static site", "Live at ")
	var list []apps.App
	w.call("GET", "/api/apps", nil, &list)
	if len(list) != 1 || list[0].Name != "My Site" || list[0].Subdomain != "my-site" {
		t.Fatalf("%+v", list)
	}
	w.serves(list[0].ID, "from my folder")
	has(run(0, "projects"), "My Site", "succeeded")

	// A project with a repository takes the folder's files just the same.
	s := w.settings("repo")
	s["sourceType"], s["gitUrl"], s["dockerfilePath"] = "git", "https://git.invalid/x.git", ""
	repo := w.create(s)
	has(run(1, "link", "nothing"), "no project called")
	run(0, "link", "repo")
	has(run(0, "deploy"), "deploys from its repository", "Live at ")
	w.serves(repo, "from my folder")

	run(0, "logout")
	has(run(1, "deploy"), "not signed in")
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
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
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
func (w *world) load(host string, pause time.Duration) (stop func()) {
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
				time.Sleep(pause)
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

// The picture shows the page as a visitor sees it, after its scripts ran.
func TestScreenshot(t *testing.T) {
	t.Parallel()
	w := setup(t, func(s *settings.Settings) { s.General.Screenshots, s.Scaling.MinCopies = true, 1 })
	app := w.create(w.settings("photo"))
	picture := func(want bool) apps.App {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			var a apps.App
			w.call("GET", "/api/apps/"+app, nil, &a)
			var done bool
			w.pool.QueryRow(context.Background(), `SELECT coalesce((SELECT done FROM app_screenshots WHERE app_id = $1 AND version_id = $2), false)`, app, a.Last.ID).Scan(&done)
			if done && (a.Screenshot != nil) == want {
				return a
			}
		}
		t.Fatal("no screenshot in time")
		return apps.App{}
	}
	w.waitFor(w.upload(app, page(`<body><script>
		alert("hello")
		if (location.hostname === "photo.apps.test") setTimeout(() => document.body.style.background = "rgb(0, 80, 200)", 800)
	</script>`)), "succeeded")
	picture(true)
	req, _ := http.NewRequest("GET", w.control.URL+"/api/apps/"+app+"/screenshot", nil)
	req.Header.Set("Cookie", w.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	img, err := jpeg.Decode(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(640, 400).RGBA()
	if size := img.Bounds().Size(); size.X != 1280 || size.Y != 800 || r>>8 > 10 || g>>8 < 70 || g>>8 > 90 || b>>8 < 190 {
		t.Fatalf("%v, colour %d %d %d", size, r>>8, g>>8, b>>8)
	}

	// An API has no page. The old picture must not stay.
	s := w.settings("photo")
	s["healthPath"] = ""
	w.call("PUT", "/api/apps/"+app, s, nil)
	w.waitFor(w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN rm /usr/share/nginx/html/index.html"})), "succeeded")
	picture(false)
	out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=harbour.screenshot", "--filter", "label=harbour.node="+w.nodes[0].ID).Output()
	if len(out) > 0 {
		t.Fatal("a browser is still there")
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
	if events["log"] < 5 || events["state"] < 3 || events["done"] != 1 || !strings.Contains(text.String(), "Detected Static site") {
		t.Fatalf("event stream: %v", events)
	}
	w.waitFor(v1, "succeeded")
	w.serves(app, "v1", "v1", "v1")

	// An update under load drops nothing.
	stop := w.load(host, 5*time.Millisecond)
	w.waitFor(w.upload(app, page("v2")), "succeeded")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// Going back to an older image needs no build.
	var again struct{ ID string }
	w.call("POST", "/api/deployments/"+v1+"/redeploy", nil, &again)
	w.waitFor(again.ID, "succeeded")
	w.serves(app, "v1", "v1", "v1")

	// An administrator pins it to one server, which removes it from the others.
	w.call("PUT", "/api/apps/"+app+"/overrides", map[string]any{"nodeIds": []string{w.nodes[2].ID}, "minCopies": 1, "maxCopies": 1}, nil)
	stop = w.load(host, 5*time.Millisecond)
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
	app := w.create(w.settings("site"))
	w.call("PUT", "/api/apps/"+app+"/overrides", map[string]any{"healthTimeout": 5}, nil)
	host := "site.apps.test"
	first := w.upload(app, page("v2"))
	w.waitFor(first, "succeeded")

	// A version that never becomes healthy never gets traffic.
	stop := w.load(host, 5*time.Millisecond)
	w.waitFor(w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN rm /usr/share/nginx/html/index.html"})), "failed")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// Server 2 disappears after server 1 was switched: roll back.
	w.stopAgent(1)
	stop = w.load(host, 5*time.Millisecond)
	w.waitFor(w.upload(app, page("v3")), "rolled_back")
	stop()
	w.serves(app, "v2", "v2", "v2")

	// It still counts as online for a moment, and is where a copy runs.
	seen := func(ago string) {
		if _, err := w.pool.Exec(context.Background(), `UPDATE nodes SET last_seen_at = now() - $2::interval WHERE id = $1`, w.nodes[1].ID, ago); err != nil {
			t.Fatal(err)
		}
	}
	seen("0")

	// The same with abort leaves server 1 on the new version.
	w.call("PUT", "/api/apps/"+app+"/overrides", map[string]any{"healthTimeout": 5, "failurePolicy": "abort"}, nil)
	w.waitFor(w.upload(app, page("v4")), "failed")
	w.serves(app, "v4", "v2", "v2")

	// A server that has been away for a while is left out.
	w.call("PUT", "/api/apps/"+app+"/overrides", map[string]any{}, nil)
	seen("1 minute")
	var again struct{ ID string }
	w.call("POST", "/api/deployments/"+first+"/redeploy", nil, &again)
	w.waitFor(again.ID, "succeeded")
	time.Sleep(time.Second) // the router follows
	for range 12 {
		if _, body := w.get(host); body != "v2" {
			t.Fatalf("traffic still reaches %q", body)
		}
	}

	// Once the server is back, the next deployment evens things out.
	w.startAgent(1)
	w.waitFor(w.upload(app, page("v5")), "succeeded")
	w.serves(app, "v5", "v5", "v5")
}

func TestCanaryAndRestart(t *testing.T) {
	t.Parallel()
	w := setup(t)
	app := w.create(w.settings("canary"))
	canary := func(seconds int) {
		w.call("PUT", "/api/settings/rollout", map[string]any{
			"strategy": "canary", "soakSeconds": seconds, "failurePolicy": "rollback", "drainSeconds": 1, "offlineSeconds": 4}, nil)
	}
	canary(3)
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
	canary(60)
	stop := w.load("canary.apps.test", 5*time.Millisecond)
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
	eve := w.session(auth.New(w.pool, nil, w.store, config.Control{}), user)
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
	expect(404, "GET", "/api/apps/"+app+"/logs", nil)
	expect(403, "GET", "/api/users", nil)
	expect(403, "GET", "/api/settings", nil)
	expect(403, "GET", "/api/nodes", nil)
	expect(403, "PUT", "/api/apps/"+app+"/overrides", map[string]any{})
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

// logLines follows an app's output until done says so.
func (w *world) logLines(app string, done func(lines []string) bool) {
	w.t.Helper()
	// Long enough for a deployment while the other tests are building.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", w.control.URL+"/api/apps/"+app+"/logs", nil)
	req.Header.Set("Cookie", w.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	var got []string
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		raw, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var event struct {
			Lines []struct {
				Server, Stream, Line string
				Number               int
			}
		}
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			w.t.Fatal(err)
		}
		for _, l := range event.Lines {
			got = append(got, fmt.Sprintf("%s #%d %s %s", l.Server, l.Number, l.Stream, l.Line))
		}
		if done(got) {
			return
		}
	}
	w.t.Fatalf("the log never got there; last lines: %v", got[max(0, len(got)-10):])
}

func has(lines []string, want ...string) bool {
	for _, x := range want {
		if !slices.Contains(lines, x) {
			return false
		}
	}
	return true
}

func TestSingleServerAndLogs(t *testing.T) {
	t.Parallel()
	w := setup(t)
	chatty := func(name string) []byte {
		return site(map[string]string{"Dockerfile": "FROM nginx:alpine\nCMD [\"sh\", \"-c\", \"echo " + name + " out; echo " + name + " err >&2; seq 3000; echo end; exec nginx -g 'daemon off;'\"]"})
	}
	s := w.settings("solo")
	s["multiServer"] = false
	solo := w.create(s)
	first := w.upload(solo, chatty("one"))
	w.waitFor(first, "succeeded")
	where := func(app string) string {
		var a apps.App
		w.call("GET", "/api/apps/"+app, nil, &a)
		if len(a.Live) != 1 {
			t.Fatalf("runs on %d servers", len(a.Live))
		}
		return a.Live[0].NodeName
	}
	home := where(solo)

	// The next app that must not be split goes to an emptier server.
	s = w.settings("other")
	s["multiServer"] = false
	other := w.create(s)
	w.waitFor(w.upload(other, page("other")), "succeeded")
	if got := where(other); got == home {
		t.Fatalf("both apps went to %s", got)
	}

	// The log shows the newest lines first loaded, then follows a deployment
	// into its new container, on the same server.
	second := ""
	w.logLines(solo, func(lines []string) bool {
		if second == "" && has(lines, home+" #1 stdout end") {
			if has(lines, home+" #1 stdout 1") {
				t.Error("the log was not limited to its last lines")
			}
			second = w.upload(solo, chatty("two"))
		}
		return second != "" && has(lines, home+" #2 stdout two out", home+" #2 stderr two err", home+" #2 stdout 1", home+" #2 stdout 3000", home+" #2 stdout end")
	})
	w.waitFor(second, "succeeded")
	if got := where(solo); got != home {
		t.Fatalf("the app moved from %s to %s", home, got)
	}

	// An agent that restarts picks the stream up again without repeating it.
	i := slices.IndexFunc(w.nodes, func(n apps.Node) bool { return n.Name == home })
	restarted := false
	w.logLines(solo, func(lines []string) bool {
		if !restarted && has(lines, home+" #2 stdout end") {
			restarted = true
			w.stopAgent(i)
			w.startAgent(i)
			out, _ := exec.Command("docker", "ps", "-q", "--filter", "label=harbour.app="+solo).Output()
			exec.Command("docker", "exec", strings.TrimSpace(string(out)), "sh", "-c", "echo later > /proc/1/fd/1").Run()
		}
		return has(lines, home+" #2 stdout later") && strings.Count(strings.Join(lines, "\n"), "#2 stdout end") == 1
	})
}

// scaled waits until an app has the given copies, as "server memory cpu".
func (w *world) scaled(app string, ok func(s rollout.Scale) bool) rollout.Scale {
	w.t.Helper()
	var s rollout.Scale
	for deadline := time.Now().Add(80 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		w.call("GET", "/api/apps/"+app+"/scale", nil, &s)
		if len(s.Events) > 0 && s.Events[0].Status == "succeeded" && ok(s) {
			return s
		}
	}
	w.t.Fatalf("the app never got to the wanted size: %+v", s)
	return s
}

func TestScaling(t *testing.T) {
	t.Parallel()
	w := setup(t)
	w.call("PUT", "/api/settings/scaling", map[string]any{"enabled": true, "minCopies": 1, "maxCopies": 0, "maxMemoryMb": 128, "maxCpuMillis": 1000,
		"cpuPercent": 50, "memoryPercent": 80, "upSeconds": 15, "downSeconds": 15}, nil)
	app := w.create(w.settings("busy"))
	// The limit is one copy per server it may use, which is two.
	w.call("PATCH", "/api/nodes/"+w.nodes[2].ID, map[string]any{"name": "server-3", "isBuilder": true, "acceptsApps": false}, nil)
	w.call("PATCH", "/api/apps/"+app+"/env", map[string]any{"set": map[string]string{"GREETING": "first"}}, nil)
	first := w.upload(app, site(map[string]string{"Dockerfile": "FROM nginx:alpine\nRUN sed -i 's/worker_processes.*/worker_processes 1;/' /etc/nginx/nginx.conf\nCMD [\"sh\", \"-c\", \"printf \\\"$GREETING\\\" > /usr/share/nginx/html/index.html; exec nginx -g 'daemon off;'\"]"}))
	w.waitFor(first, "succeeded")
	w.serves(app, "first") // one copy, although there are three servers
	// A changed variable waits for the next deployment, also in new copies.
	w.call("PATCH", "/api/apps/"+app+"/env", map[string]any{"set": map[string]string{"GREETING": "second"}}, nil)

	container := func(slot int) string {
		out, _ := exec.Command("docker", "ps", "-q", "--filter", "label=harbour.app="+app, "--filter", fmt.Sprintf("label=harbour.slot=%d", slot)).Output()
		return strings.TrimSpace(string(out))
	}
	inside := func(script string) {
		t.Helper()
		if out, err := exec.Command("docker", "exec", container(0), "sh", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%s: %s", script, out)
		}
	}
	// Light enough that it does not keep the app busy by itself on a slow computer.
	stop := w.load("busy.apps.test", 25*time.Millisecond)

	// Short of CPU: a second copy on another server, then higher limits.
	inside("touch /tmp/burn; (while [ -e /tmp/burn ]; do :; done) >/dev/null 2>&1 &")
	s := w.scaled(app, func(s rollout.Scale) bool { return len(s.Copies) == 2 })
	if s.Copies[0].Server == s.Copies[1].Server {
		t.Errorf("both copies run on %s while others are free", s.Copies[0].Server)
	}
	w.serves(app, "first", "first")
	w.scaled(app, func(s rollout.Scale) bool { return s.Copies[0].CPUMillis == 1000 && s.Copies[1].CPUMillis == 1000 })
	if out, _ := exec.Command("docker", "inspect", "-f", "{{.HostConfig.NanoCpus}}", container(0)).Output(); strings.TrimSpace(string(out)) != "1000000000" {
		t.Errorf("the container has %s", out)
	}

	// Quiet again: back to where it started.
	inside("rm /tmp/burn")
	w.scaled(app, func(s rollout.Scale) bool { return len(s.Copies) == 1 && s.Copies[0].CPUMillis == 500 })
	w.serves(app, "first")

	// Short of memory: a higher limit, not another copy. This alone is over 80% of
	// 64 MB; with one worker nginx adds little, however many processors there are.
	inside("dd if=/dev/zero of=/dev/shm/fill bs=1M count=52")
	s = w.scaled(app, func(s rollout.Scale) bool { return s.Copies[0].MemoryMB == 128 })
	if len(s.Copies) != 1 {
		t.Errorf("%d copies", len(s.Copies))
	}

	// The next version keeps the size and gets the new variable.
	var again struct{ ID string }
	w.call("POST", "/api/deployments/"+first+"/redeploy", nil, &again)
	w.waitFor(again.ID, "succeeded")
	w.serves(app, "second")
	w.call("GET", "/api/apps/"+app+"/scale", nil, &s)
	if s.Copies[0].MemoryMB != 128 {
		t.Errorf("the new version starts with %d MB", s.Copies[0].MemoryMB)
	}
	stop()

	// Its server disappears: the copy moves, and the old one is removed when
	// the server is back.
	home := s.Copies[0].Server
	i := slices.IndexFunc(w.nodes, func(n apps.Node) bool { return n.Name == home })
	w.stopAgent(i)
	if _, err := w.pool.Exec(context.Background(), `UPDATE nodes SET last_seen_at = now() - interval '1 minute' WHERE name = $1`, home); err != nil {
		t.Fatal(err)
	}
	w.scaled(app, func(s rollout.Scale) bool { return len(s.Copies) == 1 && s.Copies[0].Server != home })
	w.startAgent(i)
	time.Sleep(time.Second)
	w.call("POST", "/api/deployments/"+first+"/redeploy", nil, &again)
	w.waitFor(again.ID, "succeeded")
	w.serves(app, "second")
	var list []rollout.Deployment
	w.call("GET", "/api/apps/"+app+"/deployments", nil, &list)
	if len(list) != 3 {
		t.Errorf("%d deployments are listed; scaling should not be among them", len(list))
	}
}

func TestScalingOnOneServer(t *testing.T) {
	t.Parallel()
	w := setup(t)
	w.call("PUT", "/api/settings/scaling", map[string]any{"enabled": true, "minCopies": 1, "maxCopies": 2, "maxMemoryMb": 64, "maxCpuMillis": 1000,
		"cpuPercent": 50, "memoryPercent": 80, "upSeconds": 15, "downSeconds": 3600}, nil)
	burning := site(map[string]string{"Dockerfile": "FROM nginx:alpine\nCMD [\"sh\", \"-c\", \"(while :; do :; done) & exec nginx -g 'daemon off;'\"]"})
	split, alone := w.settings("split"), w.settings("alone")
	alone["multiServer"] = false
	ids := []string{w.create(split), w.create(alone)}
	for _, id := range ids {
		w.call("PUT", "/api/apps/"+id+"/overrides", map[string]any{"nodeIds": []string{w.nodes[1].ID}}, nil)
	}
	one, two := w.upload(ids[0], burning), w.upload(ids[1], burning)
	w.waitFor(one, "succeeded")
	w.waitFor(two, "succeeded")

	// No other server may be used: the second copy shares it.
	s := w.scaled(ids[0], func(s rollout.Scale) bool { return len(s.Copies) == 2 })
	if s.Copies[0].Server != "server-2" || s.Copies[1].Server != "server-2" {
		t.Errorf("copies run on %s and %s", s.Copies[0].Server, s.Copies[1].Server)
	}
	// An app that must run only once gets higher limits instead.
	s = w.scaled(ids[1], func(s rollout.Scale) bool { return s.Copies[0].CPUMillis == 1000 })
	if len(s.Copies) != 1 {
		t.Errorf("%d copies", len(s.Copies))
	}
}

func TestDeleteFinishesByItself(t *testing.T) {
	t.Parallel()
	w := setup(t)
	app := w.create(w.settings("gone"))
	w.waitFor(w.upload(app, page("here")), "succeeded")
	w.serves(app, "here", "here", "here")
	containers := func() int {
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=harbour.app="+app).Output()
		return len(strings.Fields(string(out)))
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(80 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: never happened; %d containers left", what, containers())
			}
		}
	}

	// The first two servers are away: the third must not wait for them.
	for i := range 2 {
		w.stopAgent(i)
		if _, err := w.pool.Exec(context.Background(), `UPDATE nodes SET last_seen_at = now() - interval '1 minute' WHERE id = $1`, w.nodes[i].ID); err != nil {
			t.Fatal(err)
		}
	}
	if status := w.callAs(w.cookie, "DELETE", "/api/nodes/"+w.nodes[1].ID, nil, nil); status != 409 {
		t.Errorf("removed a server that a project runs on: %d", status)
	}
	w.call("DELETE", "/api/apps/"+app, nil, nil)
	until("cleaning the server that is online", func() bool { return containers() == 2 })
	until("taking the project offline", func() bool { status, _ := w.get("gone.apps.test"); return status == 404 })

	// One server comes back; the other is given up by an administrator.
	w.startAgent(0)
	until("cleaning the server that came back", func() bool { return containers() == 1 })
	until("removing the dead server", func() bool {
		return w.callAs(w.cookie, "DELETE", "/api/nodes/"+w.nodes[1].ID, nil, nil) < 300
	})
	until("deleting the project", func() bool { return w.callAs(w.cookie, "GET", "/api/apps/"+app, nil, nil) == 404 })
}
