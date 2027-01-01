package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhhug000/harbour/internal/auth"
)

// command sends a request the way the harbour command does.
func (e *env) command(method, path, token, body string, out any) int {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.url+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: %s", method, path, raw)
		}
	}
	return res.StatusCode
}

func TestCommandSignIn(t *testing.T) {
	e := newEnv(t, "main:sub-ada") // an administrator
	ctx := context.Background()
	b := e.browser()
	b.signIn("main", "ada")

	const secret = "a secret of the command"
	sum := sha256.Sum256([]byte(secret))
	approval := `{"request":"` + hex.EncodeToString(sum[:]) + `","name":"lap\ntop"}`
	collect := `{"secret":"` + secret + `"}`
	var got struct {
		Token string
		User  auth.User
	}
	status := func(want, got int, what string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: status %d, want %d", what, got, want)
		}
	}
	status(404, e.command("POST", "/api/cli/token", "", collect, nil), "collect before it is approved")
	status(403, b.send("POST", "/api/cli/approve", "https://evil.test", approval, nil), "approve from another site")
	status(400, b.send("POST", "/api/cli/approve", e.url, `{"request":"abc"}`, nil), "approve nonsense")
	status(401, e.command("POST", "/api/cli/approve", "x", approval, nil), "approve signed out")
	status(204, b.send("POST", "/api/cli/approve", e.url, approval, nil), "approve")
	status(404, e.command("POST", "/api/cli/token", "", `{"secret":"`+hex.EncodeToString(sum[:])+`"}`, nil), "collect with what the browser knows")
	status(200, e.command("POST", "/api/cli/token", "", collect, &got), "collect")
	if got.Token == "" || got.User.Name != "ada" {
		t.Fatalf("%+v", got)
	}
	status(404, e.command("POST", "/api/cli/token", "", collect, nil), "collect twice")

	status(200, e.command("GET", "/api/me", got.Token, "", nil), "use the token")
	status(200, e.command("GET", "/api/apps", got.Token, "", nil), "list projects")
	status(400, e.command("POST", "/api/apps", got.Token, "{}", nil), "write without an origin")
	status(401, e.command("GET", "/api/me", got.Token+"x", "", nil), "use a wrong token")
	// An administrator's token is good for projects only.
	for _, path := range []string{"/api/settings", "/api/users", "/api/nodes", "/api/sessions", "/api/identities", "/api/github"} {
		status(403, e.command("GET", path, got.Token, "", nil), path)
	}
	status(403, e.command("POST", "/api/cli/approve", got.Token, approval, nil), "approve with a command's token")

	// The two kinds of token do not work in each other's place.
	browserToken, err := e.auth.StartSession(ctx, got.User.ID, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	status(401, e.command("GET", "/api/me", browserToken, "", nil), "a browser's token in the command")
	req, _ := http.NewRequest("GET", e.url+"/api/me", nil)
	req.Header.Set("Cookie", sessionCookie+"="+got.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	status(401, res.StatusCode, "a command's token in a browser")

	// It outlasts a browser's idle time, and each use extends it.
	if _, err := e.pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() - interval '80 days', expires_at = now() + interval '10 days' WHERE cli`); err != nil {
		t.Fatal(err)
	}
	status(200, e.command("GET", "/api/me", got.Token, "", nil), "use it after 80 days")
	var extended bool
	if err := e.pool.QueryRow(ctx, `SELECT expires_at > now() + interval '80 days' FROM sessions WHERE cli`).Scan(&extended); err != nil || !extended {
		t.Fatalf("extended: %v, %v", extended, err)
	}

	var sessions []auth.Session
	b.want(200, "GET", "/api/sessions", "", &sessions)
	var id string
	for _, s := range sessions {
		if s.CLI {
			id = s.ID
			if s.UserAgent == nil || *s.UserAgent != "laptop" {
				t.Fatalf("%+v", s)
			}
		}
	}
	b.want(204, "DELETE", "/api/sessions/"+id, e.url, nil)
	status(401, e.command("GET", "/api/me", got.Token, "", nil), "use it after signing it out")

	// An approval nobody collects runs out.
	b.send("POST", "/api/cli/approve", e.url, approval, nil)
	if _, err := e.pool.Exec(ctx, `UPDATE cli_logins SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	status(404, e.command("POST", "/api/cli/token", "", collect, nil), "collect too late")
}

func TestCommandDownload(t *testing.T) {
	e := newEnv(t, "")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "harbour-linux-amd64"), []byte("binary"), 0o644)
	os.WriteFile(filepath.Join(dir, "other"), []byte("x"), 0o644)
	h, err := New(Deps{DB: e.pool, Settings: e.store, Auth: e.auth, Dist: fstest.MapFS{}, CLIDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	*e.handler = h
	for path, want := range map[string]string{
		"/cli/download/harbour-linux-amd64": "binary", "/cli/download/harbour-linux-arm64": "There is no such download.\n",
		"/cli/download/other": "There is no such download.\n", "/cli/download/..%2fother": `{"error":"not found"}`,
	} {
		res, err := http.Get(e.url + path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if string(raw) != want {
			t.Errorf("%s: %q", path, raw)
		}
	}
	res, err := http.Get(e.url + "/cli/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if raw, _ := io.ReadAll(res.Body); !strings.Contains(string(raw), "url='"+e.url+"'") {
		t.Errorf("install script: %s", raw)
	}
}
