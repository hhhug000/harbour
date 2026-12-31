package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

const token = "0123456789abcdef0123456789abcdef"

func setControl(t *testing.T) {
	t.Setenv("HARBOUR_PUBLIC_URL", "https://harbour.apps.example.com")
	t.Setenv("HARBOUR_APPS_DOMAIN", "Apps.Example.com")
	t.Setenv("HARBOUR_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("HARBOUR_ROUTER_TOKEN", token)
}

func TestLoadControl(t *testing.T) {
	setControl(t)
	c, err := LoadControl()
	if err != nil {
		t.Fatal(err)
	}
	if c.AppsDomain != "apps.example.com" || len(c.MasterKey) != 32 {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestLoadControlRejects(t *testing.T) {
	for name, bad := range map[string]string{
		"HARBOUR_PUBLIC_URL":   "http://harbour.apps.example.com",
		"HARBOUR_APPS_DOMAIN":  "*.apps.example.com",
		"HARBOUR_MASTER_KEY":   "c2hvcnQ=",
		"HARBOUR_ROUTER_TOKEN": "short",
	} {
		t.Run(name, func(t *testing.T) {
			setControl(t)
			t.Setenv(name, bad)
			_, err := LoadControl()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("want an error naming %s, got %v", name, err)
			}
		})
	}
}

func TestErrorsAreCollected(t *testing.T) {
	_, err := LoadAgent()
	for _, name := range []string{"HARBOUR_CONTROL_URL", "HARBOUR_NODE_TOKEN", "HARBOUR_ADVERTISE_ADDR"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("error does not mention %s: %v", name, err)
		}
	}
}

func TestLoadRouter(t *testing.T) {
	t.Setenv("HARBOUR_CONTROL_URL", "http://harbour-control:8080")
	t.Setenv("HARBOUR_ROUTER_TOKEN", token)
	t.Setenv("HARBOUR_TRUSTED_PROXIES", "10.0.0.5, 172.16.0.0/12")
	t.Setenv("HARBOUR_STATIC_ROUTES", "Harbour.example.com=http://harbour-control:8080,r.example.com=http://reg:5000")
	c, err := LoadRouter()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies) != 2 || c.StaticRoutes["harbour.example.com"] == nil {
		t.Fatalf("unexpected config: %+v", c)
	}
	t.Setenv("HARBOUR_STATIC_ROUTES", "a=ftp://x")
	if _, err := LoadRouter(); err == nil {
		t.Fatal("accepted a non-http upstream")
	}
}

func TestProviders(t *testing.T) {
	setControl(t)
	t.Setenv("HARBOUR_AUTH_PROVIDERS", "my-idp,github")
	t.Setenv("HARBOUR_AUTH_MY_IDP_ISSUER", "https://id.example.com")
	t.Setenv("HARBOUR_AUTH_MY_IDP_CLIENT_ID", "a")
	t.Setenv("HARBOUR_AUTH_MY_IDP_CLIENT_SECRET", "b")
	t.Setenv("HARBOUR_AUTH_GITHUB_TYPE", "oauth2")
	t.Setenv("HARBOUR_AUTH_GITHUB_CLIENT_ID", "a")
	t.Setenv("HARBOUR_AUTH_GITHUB_CLIENT_SECRET", "b")
	t.Setenv("HARBOUR_AUTH_GITHUB_AUTH_URL", "https://github.com/login/oauth/authorize")
	t.Setenv("HARBOUR_AUTH_GITHUB_TOKEN_URL", "https://github.com/login/oauth/access_token")
	t.Setenv("HARBOUR_AUTH_GITHUB_USERINFO_URL", "https://api.github.com/user")
	t.Setenv("HARBOUR_AUTH_GITHUB_SUBJECT_FIELD", "id")
	t.Setenv("HARBOUR_BOOTSTRAP_ADMIN", "github:42")
	c, err := LoadControl()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Providers) != 2 || len(c.Providers[0].Scopes) != 3 || c.Providers[1].SubjectField != "id" || c.OpenSignup {
		t.Fatalf("unexpected config: %+v", c)
	}
	for name, bad := range map[string]string{
		"HARBOUR_AUTH_MY_IDP_ISSUER": "http://id.example.com",
		"HARBOUR_BOOTSTRAP_ADMIN":    "google:42",
		"HARBOUR_AUTH_GITHUB_TYPE":   "saml",
		"HARBOUR_SIGNUP":             "maybe",
		"HARBOUR_AUTH_PROVIDERS":     "github,github",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, bad)
			want := name
			for _, p := range []string{"HARBOUR_AUTH_MY_IDP_", "HARBOUR_AUTH_GITHUB_"} {
				if strings.HasPrefix(name, p) {
					want = p
				}
			}
			if _, err := LoadControl(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("want an error naming %s, got %v", name, err)
			}
		})
	}
}

func TestLocalhostMayUseHTTP(t *testing.T) {
	setControl(t)
	t.Setenv("HARBOUR_PUBLIC_URL", "http://harbour.localhost:8088")
	if _, err := LoadControl(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARBOUR_BOOTSTRAP_ADMIN", "first")
	if c, err := LoadControl(); err != nil || !c.FirstUserIsAdmin {
		t.Fatalf("first user on localhost: %v", err)
	}
	t.Setenv("HARBOUR_PUBLIC_URL", "https://harbour.example.com")
	if _, err := LoadControl(); err == nil {
		t.Fatal("a public Harbour would hand admin to the first visitor")
	}
	t.Setenv("HARBOUR_BOOTSTRAP_ADMIN", "")
	t.Setenv("HARBOUR_PUBLIC_URL", "http://harbour.localhost.example.com")
	if _, err := LoadControl(); err == nil {
		t.Fatal("accepted http on a public host")
	}
}
