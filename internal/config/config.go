// Package config reads and validates the environment of each Harbour binary.
package config

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Control configures harbour-control. PostgreSQL settings come from the
// standard PG* variables, which pgx reads itself.
type Control struct {
	Addr              string
	PublicURL         *url.URL
	AppsDomain        string
	MasterKey         []byte
	PreviousMasterKey []byte // optional, only while rotating keys
	RouterToken       string
	DataDir           string
	Providers         []Provider
	OpenSignup        bool              // anyone a provider accepts gets an account
	FirstUserIsAdmin  bool              // local testing only
	BootstrapAdmin    string            // "provider:subject" or "provider:verified email"
	BootstrapNodes    map[string]string // name to token, created at startup
	LocalGateway      string            // local testing: where "localhost" providers really are

	Registry        Registry
	Build           Build
	MaxUploadBytes  int64
	GitAllowPrivate []netip.Prefix
	GitHub          *GitHub // nil when not configured
}

// Registry is where built images go: a host, optionally with a path.
type Registry struct{ Prefix, Username, Password string }

// Build limits one builder container.
type Build struct {
	MemoryMB, CPUMillis, PIDs int64
	TimeoutMinutes            int
}

// GitHub is the GitHub App behind the connector.
type GitHub struct {
	AppID, Slug, ClientID, ClientSecret, WebhookSecret string
	PrivateKey                                         *rsa.PrivateKey
}

// Provider is a login provider, configured by HARBOUR_AUTH_<KEY>_* variables.
type Provider struct {
	Key          string
	Name         string
	ClientID     string
	ClientSecret string
	Scopes       []string
	Issuer       string // set for OIDC, empty for plain OAuth 2.0

	// Plain OAuth 2.0 only.
	AuthURL, TokenURL, UserinfoURL      string
	SubjectField, NameField, EmailField string
}

type Router struct {
	Addr           string
	ControlURL     *url.URL
	Token          string
	TrustedProxies []netip.Prefix
	StaticRoutes   map[string]*url.URL
	DataDir        string
}

type Agent struct {
	ControlURL    *url.URL
	Token         string
	AdvertiseAddr netip.Addr
}

// loader collects every problem so a misconfigured stack reports them at once.
type loader struct{ errs []error }

func (l *loader) fail(name string, err error) {
	l.errs = append(l.errs, fmt.Errorf("%s: %w", name, err))
}

func (l *loader) require(name string) string {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		l.fail(name, errors.New("is required"))
	}
	return v
}

func optional(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func parseBaseURL(v string) (*url.URL, error) {
	u, err := url.Parse(v)
	if err != nil {
		return nil, errors.New("is not a valid URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("must be an absolute http or https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("must contain only a scheme and host")
	}
	u.Path = ""
	return u, nil
}

func (l *loader) url(name string) *url.URL {
	v := l.require(name)
	if v == "" {
		return nil
	}
	u, err := parseBaseURL(v)
	if err != nil {
		l.fail(name, err)
	}
	return u
}

func (l *loader) secret(name string) string {
	v := l.require(name)
	if v != "" && len(v) < 32 {
		l.fail(name, errors.New("must be at least 32 characters"))
	}
	return v
}

func (l *loader) key(name, v string) []byte {
	if v == "" {
		return nil
	}
	k, err := base64.StdEncoding.DecodeString(v)
	if err != nil || len(k) != 32 {
		l.fail(name, errors.New("must be 32 bytes, base64 encoded (openssl rand -base64 32)"))
		return nil
	}
	return k
}

func LoadControl() (Control, error) {
	var l loader
	c := Control{
		Addr:              optional("HARBOUR_LISTEN_ADDR", ":8080"),
		PublicURL:         l.url("HARBOUR_PUBLIC_URL"),
		AppsDomain:        strings.ToLower(l.require("HARBOUR_APPS_DOMAIN")),
		MasterKey:         l.key("HARBOUR_MASTER_KEY", l.require("HARBOUR_MASTER_KEY")),
		PreviousMasterKey: l.key("HARBOUR_MASTER_KEY_PREVIOUS", optional("HARBOUR_MASTER_KEY_PREVIOUS", "")),
		RouterToken:       l.secret("HARBOUR_ROUTER_TOKEN"),
		DataDir:           optional("HARBOUR_DATA_DIR", "/data"),
	}
	if c.PublicURL != nil && c.PublicURL.Scheme != "https" && !isLocalhost(c.PublicURL.Hostname()) {
		l.fail("HARBOUR_PUBLIC_URL", errors.New("must use https, except on localhost"))
	}
	c.Providers = l.providers(c.PublicURL != nil && isLocalhost(c.PublicURL.Hostname()))
	switch v := optional("HARBOUR_SIGNUP", "closed"); v {
	case "open":
		c.OpenSignup = true
	case "closed":
	default:
		l.fail("HARBOUR_SIGNUP", errors.New("must be open or closed"))
	}
	c.LocalGateway = optional("HARBOUR_LOCAL_GATEWAY", "")
	if c.LocalGateway != "" && c.PublicURL != nil && !isLocalhost(c.PublicURL.Hostname()) {
		l.fail("HARBOUR_LOCAL_GATEWAY", errors.New("is only for testing on localhost"))
	}
	c.BootstrapNodes = map[string]string{}
	for _, item := range splitList(optional("HARBOUR_BOOTSTRAP_NODES", "")) {
		name, token, _ := strings.Cut(item, "=")
		if name == "" || len(token) < 32 {
			l.fail("HARBOUR_BOOTSTRAP_NODES", errors.New("must be name=token pairs, with tokens of at least 32 characters"))
			break
		}
		c.BootstrapNodes[name] = token
	}
	c.Registry = Registry{
		Prefix:   strings.Trim(strings.ToLower(optional("HARBOUR_REGISTRY", "")), "/"),
		Username: optional("HARBOUR_REGISTRY_USERNAME", ""),
		Password: optional("HARBOUR_REGISTRY_PASSWORD", ""),
	}
	c.Build = Build{
		MemoryMB:       l.number("HARBOUR_BUILD_MEMORY_MB", 2048),
		CPUMillis:      l.number("HARBOUR_BUILD_CPU_MILLIS", 2000),
		PIDs:           l.number("HARBOUR_BUILD_PIDS", 2048),
		TimeoutMinutes: int(l.number("HARBOUR_BUILD_TIMEOUT_MINUTES", 20)),
	}
	c.MaxUploadBytes = l.number("HARBOUR_MAX_UPLOAD_MB", 200) << 20
	var err error
	if c.GitAllowPrivate, err = parsePrefixes(optional("HARBOUR_GIT_ALLOW_PRIVATE", "")); err != nil {
		l.fail("HARBOUR_GIT_ALLOW_PRIVATE", err)
	}
	c.GitHub = l.github()
	c.BootstrapAdmin = optional("HARBOUR_BOOTSTRAP_ADMIN", "")
	if c.BootstrapAdmin == "first" && c.PublicURL != nil && isLocalhost(c.PublicURL.Hostname()) {
		c.FirstUserIsAdmin, c.BootstrapAdmin = true, ""
	}
	if key, id, _ := strings.Cut(c.BootstrapAdmin, ":"); c.BootstrapAdmin != "" &&
		(id == "" || !slices.ContainsFunc(c.Providers, func(p Provider) bool { return p.Key == key })) {
		l.fail("HARBOUR_BOOTSTRAP_ADMIN", errors.New("must be provider:subject or provider:email, using a configured provider"))
	}
	if strings.ContainsAny(c.AppsDomain, "*/: ") || strings.HasPrefix(c.AppsDomain, ".") {
		l.fail("HARBOUR_APPS_DOMAIN", errors.New("must be a bare domain such as apps.example.com"))
	}
	return c, errors.Join(l.errs...)
}

func LoadRouter() (Router, error) {
	var l loader
	c := Router{
		Addr:       optional("HARBOUR_LISTEN_ADDR", ":8080"),
		ControlURL: l.url("HARBOUR_CONTROL_URL"),
		Token:      l.secret("HARBOUR_ROUTER_TOKEN"),
		DataDir:    optional("HARBOUR_DATA_DIR", "/data"),
	}
	var err error
	if c.TrustedProxies, err = parsePrefixes(l.require("HARBOUR_TRUSTED_PROXIES")); err != nil {
		l.fail("HARBOUR_TRUSTED_PROXIES", err)
	}
	if c.StaticRoutes, err = parseRoutes(optional("HARBOUR_STATIC_ROUTES", "")); err != nil {
		l.fail("HARBOUR_STATIC_ROUTES", err)
	}
	return c, errors.Join(l.errs...)
}

func LoadAgent() (Agent, error) {
	var l loader
	c := Agent{ControlURL: l.url("HARBOUR_CONTROL_URL"), Token: l.secret("HARBOUR_NODE_TOKEN")}
	if v := l.require("HARBOUR_ADVERTISE_ADDR"); v != "" {
		addr, err := netip.ParseAddr(v)
		if err != nil || addr.IsUnspecified() || addr.IsLoopback() {
			l.fail("HARBOUR_ADVERTISE_ADDR", errors.New("must be this server's private IP address"))
		}
		c.AdvertiseAddr = addr
	}
	return c, errors.Join(l.errs...)
}

func parsePrefixes(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range splitList(v) {
		if addr, err := netip.ParseAddr(item); err == nil {
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR", item)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// parseRoutes reads "host=http://upstream:port,host2=...".
func parseRoutes(v string) (map[string]*url.URL, error) {
	out := map[string]*url.URL{}
	for _, item := range splitList(v) {
		host, target, ok := strings.Cut(item, "=")
		host = strings.ToLower(strings.TrimSpace(host))
		if !ok || host == "" {
			return nil, fmt.Errorf("%q is not host=url", item)
		}
		u, err := parseBaseURL(strings.TrimSpace(target))
		if err != nil {
			return nil, fmt.Errorf("upstream for %s %w", host, err)
		}
		if _, dup := out[host]; dup {
			return nil, fmt.Errorf("%s is listed twice", host)
		}
		out[host] = u
	}
	return out, nil
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func isLocalhost(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

var providerKey = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (l *loader) number(name string, fallback int64) int64 {
	n, err := strconv.ParseInt(optional(name, strconv.FormatInt(fallback, 10)), 10, 32)
	if err != nil || n < 1 {
		l.fail(name, errors.New("must be a positive number"))
	}
	return n
}

func (l *loader) github() *GitHub {
	if optional("HARBOUR_GITHUB_APP_ID", "") == "" {
		return nil
	}
	g := &GitHub{
		AppID:         l.require("HARBOUR_GITHUB_APP_ID"),
		Slug:          l.require("HARBOUR_GITHUB_APP_SLUG"),
		ClientID:      l.require("HARBOUR_GITHUB_CLIENT_ID"),
		ClientSecret:  l.require("HARBOUR_GITHUB_CLIENT_SECRET"),
		WebhookSecret: l.require("HARBOUR_GITHUB_WEBHOOK_SECRET"),
	}
	const name = "HARBOUR_GITHUB_PRIVATE_KEY_BASE64"
	if v := l.require(name); v != "" {
		raw, err := base64.StdEncoding.DecodeString(v)
		block, _ := pem.Decode(raw)
		if err != nil || block == nil {
			l.fail(name, errors.New("must be the .pem file, base64 encoded (base64 -w0 key.pem)"))
			return g
		}
		if g.PrivateKey, err = x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
			l.fail(name, errors.New("is not an RSA private key"))
		}
	}
	return g
}

// providers allows http endpoints only while testing on localhost.
func (l *loader) providers(local bool) []Provider {
	var out []Provider
	for _, key := range splitList(optional("HARBOUR_AUTH_PROVIDERS", "")) {
		if !providerKey.MatchString(key) || slices.ContainsFunc(out, func(p Provider) bool { return p.Key == key }) {
			l.fail("HARBOUR_AUTH_PROVIDERS", fmt.Errorf("%q must be unique and use only a-z, 0-9 and hyphens", key))
			continue
		}
		prefix := "HARBOUR_AUTH_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_")) + "_"
		endpoint := func(name string) string {
			v := l.require(prefix + name)
			if u, err := url.Parse(v); v != "" && (err != nil || u.Host == "" ||
				(u.Scheme != "https" && !(u.Scheme == "http" && local))) {
				l.fail(prefix+name, errors.New("must be an https URL"))
			}
			return v
		}
		p := Provider{
			Key:          key,
			Name:         optional(prefix+"NAME", key),
			ClientID:     l.require(prefix + "CLIENT_ID"),
			ClientSecret: l.require(prefix + "CLIENT_SECRET"),
		}
		scopes := ""
		switch kind := optional(prefix+"TYPE", "oidc"); kind {
		case "oidc":
			p.Issuer = endpoint("ISSUER")
			scopes = "openid profile email"
		case "oauth2":
			p.AuthURL, p.TokenURL, p.UserinfoURL = endpoint("AUTH_URL"), endpoint("TOKEN_URL"), endpoint("USERINFO_URL")
			p.SubjectField = l.require(prefix + "SUBJECT_FIELD")
			p.NameField = optional(prefix+"NAME_FIELD", "name")
			p.EmailField = optional(prefix+"EMAIL_FIELD", "email")
		default:
			l.fail(prefix+"TYPE", errors.New("must be oidc or oauth2"))
		}
		p.Scopes = strings.Fields(optional(prefix+"SCOPES", scopes))
		out = append(out, p)
	}
	return out
}
