package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/hhhug000/harbour/internal/applogs"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/db"
	"github.com/hhhug000/harbour/internal/dbtest"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/hhhug000/harbour/internal/settings/settingstest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// idp is a provider that signs in whoever `as` names, without asking.
type idp struct {
	*httptest.Server
	as       string
	badNonce bool
	pending  map[string]url.Values
}

func newIDP(t *testing.T) *idp {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	base := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k", Algorithm: oidc.RS256}}}
	p := &idp{pending: map[string]url.Values{}}
	mux := http.NewServeMux()
	mux.Handle("/", base)
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := rand.Text()
		p.pending[code] = q
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		q := p.pending[r.FormValue("code")]
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if q == nil || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		nonce := q.Get("nonce")
		if p.badNonce {
			nonce = "other"
		}
		claims, _ := json.Marshal(map[string]any{
			"iss": p.URL, "aud": "client", "sub": "sub-" + p.as, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(),
			"name": p.as, "email": p.as + "@example.com", "email_verified": p.as != "unverified",
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "a", "token_type": "Bearer", "id_token": oidctest.SignIDToken(key, "k", oidc.RS256, string(claims)),
		})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id": 12345678901234567, "login": %q, "name": null}`, p.as)
	})
	p.Server = httptest.NewServer(mux)
	base.SetIssuer(p.URL)
	t.Cleanup(p.Close)
	return p
}

type env struct {
	t       *testing.T
	idp     *idp
	url     string
	pool    *pgxpool.Pool
	auth    *auth.Service
	store   *settings.Store
	handler *http.Handler
}

// newEnv starts a dashboard without agents. admin is HARBOUR_BOOTSTRAP_ADMIN,
// which also closes sign-up.
func newEnv(t *testing.T, admin string) *env {
	pool := dbtest.Pool(t)
	if err := db.Migrate(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	p := newIDP(t)
	var handler http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	oidcProvider := config.Provider{Key: "main", Name: "Main", ClientID: "client", ClientSecret: "s", Issuer: p.URL, Scopes: []string{"openid"}}
	plain := config.Provider{
		Key: "plain", Type: "oauth2", Name: "Plain", ClientID: "client", ClientSecret: "s", SubjectField: "id", NameField: "name", EmailField: "email",
		AuthURL: p.URL + "/auth", TokenURL: p.URL + "/token", UserinfoURL: p.URL + "/user",
	}
	sealer, _ := crypto.NewSealer(make([]byte, 32))
	store := settingstest.Store(t, pool, sealer, srv.URL, func(s *settings.Settings) {
		s.Login.OpenSignup, s.Login.Providers = admin == "", []config.Provider{oidcProvider, plain}
	})
	svc := auth.New(pool, sealer, store, config.Control{BootstrapAdmin: admin})
	store.CheckProvider = svc.CheckProvider
	appsSvc := &apps.Service{Pool: pool, Sealer: sealer, Config: store}
	var err error
	handler, err = New(Deps{DB: pool, Settings: store, Auth: svc, Apps: appsSvc, Rollout: &rollout.Engine{Pool: pool, Apps: appsSvc}, Logs: applogs.NewHub(), Dist: fstest.MapFS{"index.html": {Data: []byte("home")}}})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t, p, srv.URL, pool, svc, store, &handler}
}

type browser struct {
	*env
	http.Client
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e, http.Client{Jar: jar}}
}

// signIn follows every redirect and returns the final dashboard URL.
func (b *browser) signIn(provider, as string) string {
	b.t.Helper()
	b.idp.as = as
	return b.visit(b.url + "/auth/login/" + provider)
}

func (b *browser) visit(u string) string {
	b.t.Helper()
	res, err := b.Get(u)
	if err != nil {
		b.t.Fatal(err)
	}
	res.Body.Close()
	return strings.TrimPrefix(res.Request.URL.String(), b.url)
}

func (b *browser) call(method, path, origin string, out any) int {
	b.t.Helper()
	return b.send(method, path, origin, "", out)
}

func (b *browser) send(method, path, origin, in string, out any) int {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.url+path, strings.NewReader(in))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res, err := b.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			b.t.Fatalf("%s %s: %s", method, path, body)
		}
	}
	return res.StatusCode
}

func (b *browser) want(status int, method, path, origin string, out any) {
	b.t.Helper()
	if got := b.call(method, path, origin, out); got != status {
		b.t.Fatalf("%s %s: status %d, want %d", method, path, got, status)
	}
}

func TestSignInAndOut(t *testing.T) {
	e := newEnv(t, "")
	b := e.browser()
	b.want(401, "GET", "/api/me", "", nil)
	if got := b.signIn("main", "ada"); got != "/" {
		t.Fatalf("landed on %s", got)
	}
	var me auth.User
	b.want(200, "GET", "/api/me", "", &me)
	if me.Name != "ada" || me.IsAdmin {
		t.Fatalf("unexpected user %+v", me)
	}

	// The database holds only a hash of the cookie.
	u, _ := url.Parse(e.url)
	token := b.Jar.Cookies(u)[0].Value
	var found bool
	sum := sha256.Sum256([]byte(token))
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) = 1 FROM sessions WHERE token_hash = $1`, sum[:]).Scan(&found); err != nil || !found {
		t.Fatalf("session hash: %v, %v", found, err)
	}

	// Signing in again reuses the account and replaces the session.
	b.signIn("main", "ada")
	var again auth.User
	var sessions []auth.Session
	b.want(200, "GET", "/api/me", "", &again)
	b.want(200, "GET", "/api/sessions", "", &sessions)
	if again.ID != me.ID || len(sessions) != 1 || !sessions[0].Current {
		t.Fatalf("user %s then %s, sessions %+v", me.ID, again.ID, sessions)
	}

	old := b.Jar.Cookies(u)
	b.want(204, "POST", "/api/logout", e.url, nil)
	b.Jar.SetCookies(u, old) // a stolen cookie must be dead too
	b.want(401, "GET", "/api/me", "", nil)
}

func TestSessionsEnd(t *testing.T) {
	e := newEnv(t, "")
	for name, sql := range map[string]string{
		"expired":  `UPDATE sessions SET expires_at = now()`,
		"idle":     `UPDATE sessions SET last_seen_at = now() - interval '8 days'`,
		"disabled": `UPDATE users SET disabled_at = now()`,
	} {
		b := e.browser()
		b.signIn("main", name)
		b.want(200, "GET", "/api/me", "", nil)
		if _, err := e.pool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
		if got := b.call("GET", "/api/me", "", nil); got != 401 {
			t.Errorf("%s session: status %d", name, got)
		}
	}
	b := e.browser()
	if got := b.signIn("main", "disabled"); got != "/?error=account_disabled" {
		t.Errorf("disabled user landed on %s", got)
	}
}

func TestRevokeAnotherSession(t *testing.T) {
	e := newEnv(t, "")
	laptop, phone, stranger := e.browser(), e.browser(), e.browser()
	laptop.signIn("main", "ada")
	phone.signIn("main", "ada")
	stranger.signIn("main", "eve")
	var list []auth.Session
	laptop.want(200, "GET", "/api/sessions", "", &list)
	if len(list) != 2 {
		t.Fatalf("got %d sessions", len(list))
	}
	for _, s := range list {
		if !s.Current {
			stranger.want(404, "DELETE", "/api/sessions/"+s.ID, e.url, nil)
			phone.want(200, "GET", "/api/me", "", nil)
			laptop.want(204, "DELETE", "/api/sessions/"+s.ID, e.url, nil)
		}
	}
	phone.want(401, "GET", "/api/me", "", nil)
	laptop.want(200, "GET", "/api/me", "", nil)
	laptop.want(404, "DELETE", "/api/sessions/not-a-uuid", e.url, nil)
}

func TestWritesNeedDashboardOrigin(t *testing.T) {
	e := newEnv(t, "")
	b := e.browser()
	b.signIn("main", "ada")
	for _, origin := range []string{"", "null", "https://app.example.com", e.url + ".example.com"} {
		b.want(403, "POST", "/api/logout", origin, nil)
	}
	b.want(200, "GET", "/api/me", "", nil)
}

func TestCallbackIsBoundToTheBrowser(t *testing.T) {
	e := newEnv(t, "")
	attacker, victim := e.browser(), e.browser()
	e.idp.as = "attacker"
	var callback string
	attacker.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasPrefix(req.URL.Path, "/auth/callback/") {
			callback = req.URL.String()
			return http.ErrUseLastResponse
		}
		return nil
	}
	attacker.visit(e.url + "/auth/login/main")
	if got := victim.visit(callback); got != "/?error=login_expired" {
		t.Fatalf("no flow cookie: landed on %s", got)
	}
	victim.want(401, "GET", "/api/me", "", nil)
	attacker.CheckRedirect = nil
	if got := attacker.visit(callback + "x"); got != "/?error=login_expired" { // state is last
		t.Fatalf("wrong state: landed on %s", got)
	}

	e.idp.badNonce = true
	if got := e.browser().signIn("main", "ada"); got != "/?error=login_failed" {
		t.Fatalf("wrong nonce: landed on %s", got)
	}
	if got := e.browser().signIn("nope", "ada"); got != "/?error=unknown_provider" {
		t.Fatalf("unknown provider: landed on %s", got)
	}
}

func TestClosedSignupAndBootstrapAdmin(t *testing.T) {
	for _, admin := range []string{"main:sub-boss", "main:boss@example.com"} {
		e := newEnv(t, admin)
		b := e.browser()
		if got := b.signIn("main", "eve"); got != "/?error=signup_closed" {
			t.Fatalf("landed on %s", got)
		}
		b.signIn("main", "boss")
		var me auth.User
		b.want(200, "GET", "/api/me", "", &me)
		if !me.IsAdmin {
			t.Fatalf("%s: not an admin", admin)
		}
	}
	e := newEnv(t, "main:unverified@example.com")
	if got := e.browser().signIn("main", "unverified"); got != "/?error=signup_closed" {
		t.Fatalf("an unverified email became admin: %s", got)
	}
}

func TestLinkAndUnlink(t *testing.T) {
	e := newEnv(t, "")
	b := e.browser()
	b.signIn("main", "ada")
	link := func(b *browser, as string) string {
		b.idp.as = as
		var out struct{ URL string }
		b.want(200, "POST", "/api/identities/link/plain", e.url, &out)
		return b.visit(out.URL)
	}
	if got := link(b, "ada-plain"); got != "/" {
		t.Fatalf("landed on %s", got)
	}
	var me, viaPlain auth.User
	b.want(200, "GET", "/api/me", "", &me)

	// The second provider now opens the same account.
	other := e.browser()
	other.signIn("plain", "ada-plain")
	other.want(200, "GET", "/api/me", "", &viaPlain)
	if viaPlain.ID != me.ID {
		t.Fatal("the linked identity opened a different account")
	}
	var subject string
	if err := e.pool.QueryRow(context.Background(), `SELECT subject FROM oauth_identities WHERE provider = 'plain'`).Scan(&subject); err != nil || subject != "12345678901234567" {
		t.Fatalf("subject %q, %v", subject, err)
	}

	stranger := e.browser()
	stranger.signIn("main", "eve")
	if got := link(stranger, "ada-plain"); got != "/?error=identity_in_use" {
		t.Fatalf("landed on %s", got)
	}

	var ids []auth.LinkedIdentity
	b.want(200, "GET", "/api/identities", "", &ids)
	if len(ids) != 2 {
		t.Fatalf("got %d identities", len(ids))
	}
	stranger.want(404, "DELETE", "/api/identities/"+ids[0].ID, e.url, nil)
	b.want(204, "DELETE", "/api/identities/"+ids[0].ID, e.url, nil)
	b.want(409, "DELETE", "/api/identities/"+ids[1].ID, e.url, nil)
}

func TestHTTPSCookies(t *testing.T) {
	h := &authHandler{settings: settingstest.Store(t, nil, nil, "https://harbour.example.com", nil)}
	w := httptest.NewRecorder()
	c := ginContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	h.setCookie(c, sessionCookie, "v", time.Hour)
	got := w.Header().Get("Set-Cookie")
	if got != "__Host-harbour_session=v; Path=/; Max-Age=3600; HttpOnly; Secure; SameSite=Lax" {
		t.Fatal(got)
	}
}
