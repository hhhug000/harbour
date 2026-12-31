package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/rollout"
)

func TestGitHubConnector(t *testing.T) {
	var gh *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	refreshes := 0
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("grant_type") == "refresh_token" {
			refreshes++
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"user-token-%d","refresh_token":"refresh","expires_in":28800,"token_type":"bearer"}`, refreshes)
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"id":7,"login":"octo"}`) })
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"installations":[{"id":55}]}`) })
	mux.HandleFunc("GET /user/installations/55/repositories", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer user-token-") {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"repositories":[{"id":99,"full_name":"octo/site","default_branch":"main","private":true}]}`)
	})
	mux.HandleFunc("POST /app/installations/55/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if strings.Count(r.Header.Get("Authorization"), ".") != 2 {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(201)
		fmt.Fprint(w, `{"token":"clone-token","repositories":[{"id":99,"clone_url":"https://github.com/octo/site.git"}]}`)
	})
	gh = httptest.NewServer(mux)
	defer gh.Close()

	e := newEnv(t, nil)
	ctx := context.Background()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	sealer, _ := crypto.NewSealer(make([]byte, 32))
	publicURL, _ := url.Parse(e.url)
	svc := &github.Service{Pool: e.pool, Sealer: sealer, RedirectURL: e.url + "/auth/github/callback", WebURL: gh.URL, APIURL: gh.URL,
		Config: &config.GitHub{AppID: "1", Slug: "harbour", ClientID: "id", ClientSecret: "s", WebhookSecret: "hook", PrivateKey: key}}
	appsSvc := &apps.Service{Pool: e.pool, Sealer: sealer, Zone: "apps.test", PublicURL: publicURL, RepoAccess: svc.RepoAccess}
	engine := &rollout.Engine{Pool: e.pool, Apps: appsSvc, Registry: config.Registry{Prefix: "r.test"}, GitHubSource: svc.CloneSource}
	h, err := New(Deps{DB: e.pool, Auth: e.auth, Apps: appsSvc, Rollout: engine, GitHub: svc, PublicURL: publicURL, Dist: fstest.MapFS{"index.html": {Data: []byte("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	*e.handler = h

	b := e.browser()
	b.signIn("main", "ada")
	if _, err := e.pool.Exec(ctx, `UPDATE users SET is_admin = true`); err != nil {
		t.Fatal(err)
	}
	link := func() {
		t.Helper()
		var out struct{ URL string }
		b.want(200, "POST", "/api/github/link", e.url, &out)
		if got := b.visit(out.URL); got != "/account" {
			t.Fatalf("landed on %s", got)
		}
	}
	b.want(409, "GET", "/api/github/repos", "", nil)
	link()

	// Tokens are encrypted, and refreshed when they run out.
	var stored []byte
	if err := e.pool.QueryRow(ctx, `SELECT access_token_enc FROM git_connectors`).Scan(&stored); err != nil || bytes.Contains(stored, []byte("user-token")) {
		t.Fatalf("token is not encrypted: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE git_connectors SET token_expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	var repos []github.Repo
	b.want(200, "GET", "/api/github/repos", "", &repos)
	if len(repos) != 1 || repos[0].FullName != "octo/site" || refreshes != 1 {
		t.Fatalf("%+v after %d refreshes", repos, refreshes)
	}

	var node string
	if err := e.pool.QueryRow(ctx, `INSERT INTO nodes (name, token_hash) VALUES ('n', sha256('n')) RETURNING id`).Scan(&node); err != nil {
		t.Fatal(err)
	}
	create := func(repo int, sub string) (int, string) {
		body, _ := json.Marshal(map[string]any{
			"name": sub, "subdomain": sub, "sourceType": "github", "githubRepoId": repo, "gitBranch": "main", "autoDeploy": true, "dockerfilePath": "Dockerfile",
			"containerPort": 80, "memoryMb": 64, "cpuMillis": 100, "strategy": "sequential", "failurePolicy": "abort", "healthPath": "/", "healthTimeout": 5, "nodeIds": []string{node}})
		req, _ := http.NewRequest("POST", e.url+"/api/apps", bytes.NewReader(body))
		req.Header.Set("Origin", e.url)
		res, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ ID string }
		json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out.ID
	}
	if status, _ := create(1234, "stolen"); status != 403 {
		t.Fatalf("a repository the user cannot reach: %d", status)
	}
	status, app := create(99, "site")
	if status != 200 {
		t.Fatalf("create: %d", status)
	}
	if u, tok, err := svc.CloneSource(ctx, app); err != nil || u != "https://github.com/octo/site.git" || tok != "clone-token" {
		t.Fatalf("%s %s %v", u, tok, err)
	}

	push := func(delivery, secret, ref string) int {
		t.Helper()
		body := []byte(`{"ref":"` + ref + `","after":"abc","repository":{"id":99},"head_commit":{"message":"m"}}`)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		req, _ := http.NewRequest("POST", e.url+"/webhooks/github", bytes.NewReader(body))
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-GitHub-Delivery", delivery)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM deployments`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode*100 + n
	}
	for _, tc := range []struct {
		name, delivery, secret, ref string
		want                        int
	}{
		{"forged", "1", "wrong", "refs/heads/main", 40100},
		{"other branch", "2", "hook", "refs/heads/dev", 20200},
		{"tag", "3", "hook", "refs/tags/main", 20400},
		{"push", "4", "hook", "refs/heads/main", 20201},
		{"replay", "4", "hook", "refs/heads/main", 20201},
	} {
		if got := push(tc.delivery, tc.secret, tc.ref); got != tc.want {
			t.Errorf("%s: status and count %d, want %d", tc.name, got, tc.want)
		}
	}

	// Unlinking stops deployments and forgets the tokens; linking the same
	// account again brings the app back.
	b.want(204, "DELETE", "/api/github", e.url, nil)
	if got := push("5", "hook", "refs/heads/main"); got != 20201 {
		t.Errorf("push after unlink: %d", got)
	}
	if _, _, err := svc.CloneSource(ctx, app); err == nil {
		t.Error("an unlinked account still gives access")
	}
	link()
	if _, _, err := svc.CloneSource(ctx, app); err != nil {
		t.Errorf("after linking again: %v", err)
	}
}
