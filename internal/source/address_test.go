package source

import (
	"os/exec"
	"strings"
	"testing"
)

func TestPlaceholders(t *testing.T) {
	uses := func(dep string) string { return `{"dependencies":{"` + dep + `":"1"}}` }
	env := map[string]string{"HARBOUR_URL": "https://blog.apps.test", "SITE_URL": "https://mine.test"}
	for name, c := range map[string]struct {
		files tree
		want  []string // parts of each warning; none if there must be no warning
	}{
		"docusaurus": {files("package.json", uses("@docusaurus/core"), "docusaurus.config.ts", "// url: 'https://example.com'\nexport default {\n  title: 'x',\n  url: 'https://your-docusaurus-site.example.com',\n  links: [{href: 'https://example.com/x'}],\n}"),
			[]string{"docusaurus.config.ts line 4 ", "Change to: url: process.env.HARBOUR_URL || 'https://your-docusaurus-site.example.com',"}},
		"value on the next line": {files("package.json", uses("@docusaurus/core"), "docusaurus.config.js", "module.exports = {\n  url:\n    'http://localhost:3000' }"),
			[]string{"line 3 ", "Change to: process.env.HARBOUR_URL || 'http://localhost:3000' }"}},
		"gatsby":           {files("package.json", uses("gatsby"), "gatsby-config.js", "module.exports = { siteMetadata: {\n siteUrl: `https://www.yourdomain.tld`,\n}}"), []string{"line 2 ", "siteUrl: process.env.HARBOUR_URL || `https://www.yourdomain.tld`,"}},
		"vitepress":        {files("package.json", uses("vitepress"), "docs/.vitepress/config.mts", `export default { sitemap: { hostname: "https://example.com/docs/" } }`), []string{"docs/.vitepress/config.mts line 1 ", "hostname: `${process.env.HARBOUR_URL || 'https://example.com'}/docs/` }"}},
		"eleventy data":    {files("package.json", uses("@11ty/eleventy"), "_data/metadata.json", `{"url": "https://example.com/"}`), []string{`{"url": "https://blog.apps.test/"}`}},
		"next layout":      {files("package.json", uses("next"), "src/app/layout.tsx", "export const metadata = { metadataBase: new URL('https://acme.com') }"), []string{"new URL(process.env.HARBOUR_URL || 'https://acme.com')"}},
		"next constant":    {files("package.json", uses("next"), "app/sitemap.ts", "const SITE_URL = process.env.NEXT_PUBLIC_SITE_URL ?? \"http://localhost:3000\""), []string{"process.env.NEXT_PUBLIC_SITE_URL ?? process.env.HARBOUR_URL ?? \"http://localhost:3000\""}},
		"next-sitemap":     {files("package.json", uses("next"), "next-sitemap.config.js", "module.exports = { siteUrl: process.env.OTHER || 'https://example.com' }"), []string{"process.env.OTHER || process.env.HARBOUR_URL || 'https://example.com'"}},
		"tanstack":         {files("package.json", uses("@tanstack/react-start"), "vite.config.ts", "sitemap: { enabled: true, host: 'https://myapp.com' }"), []string{"host: process.env.HARBOUR_URL || 'https://myapp.com' }"}},
		"sveltekit":        {files("package.json", uses("@sveltejs/kit"), "svelte.config.js", "prerender: { origin: 'https://example.com' }"), []string{"origin: process.env.HARBOUR_URL || "}},
		"page":             {files("package.json", uses("vite"), "index.html", "<!-- <link rel=canonical href=https://example.com> -->\n<link rel=\"canonical\" href=\"https://example.com/a\">"), []string{"index.html line 2 ", `href="https://blog.apps.test/a">`}},
		"nuxt by hand":     {files("package.json", uses("nuxt"), "nuxt.config.ts", "site: { url: 'https://example.com' }"), []string{"process.env.HARBOUR_URL"}},
		"nuxt with module": {files("package.json", `{"dependencies":{"nuxt":"4","@nuxtjs/sitemap":"7"}}`, "nuxt.config.ts", "site: { url: 'https://example.com' }"), nil},

		"real address":     {files("package.json", uses("@docusaurus/core"), "docusaurus.config.ts", "url: 'https://docs.mine.dev'"), nil},
		"uses the address": {files("package.json", uses("gatsby"), "gatsby-config.js", "siteUrl: process.env.HARBOUR_URL || 'https://example.com'"), nil},
		"own variable":     {files("package.json", uses("next"), "next-sitemap.config.js", "siteUrl: process.env.SITE_URL || 'https://example.com'"), nil},
		"other addresses":  {files("package.json", uses("vite"), "vite.config.ts", "server: { proxy: { '/api': 'http://localhost:4000' } }"), nil},
		"images":           {files("package.json", uses("next"), "next.config.js", "images: { remotePatterns: [{ hostname: 'example.com' }] }"), nil},
		"own Dockerfile":   {files("Dockerfile", "", "package.json", uses("gatsby"), "gatsby-config.js", "siteUrl: 'https://example.com'"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, info, err := detect(c.files, Options{Env: env})
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(info.Warnings, "\n")
			if (len(c.want) == 0) != (got == "") || len(info.Warnings) > 1 {
				t.Fatalf("got %q", got)
			}
			for _, part := range c.want {
				if !strings.Contains(got, part) {
					t.Errorf("%q not in:\n%s", part, got)
				}
			}
		})
	}
}

// The commands in the generated Dockerfile keep what the project sets itself.
func TestAddressVariables(t *testing.T) {
	_, kit := tree{}.addressVariables(framework{dep: "@sveltejs/kit", start: "node build"}, &packageJSON{})
	_, nuxt := tree{}.addressVariables(framework{dep: "nuxt"}, &packageJSON{})
	for _, c := range []struct{ set, print, env, want string }{
		{kit, "$ORIGIN", "HARBOUR_URL=https://a.test", "https://a.test"},
		{kit, "$ORIGIN", "HARBOUR_URL=http://a.test:8088/shop/", "http://a.test:8088"},
		{kit, "$ORIGIN", "HARBOUR_URL=https://a.test ORIGIN=https://b.test", "https://b.test"},
		{kit, "${ORIGIN-unset}", "HARBOUR_URL=", "unset"},
		{nuxt, "$NUXT_SITE_URL", "HARBOUR_URL=https://a.test", "https://a.test"},
		{nuxt, "$NUXT_SITE_URL", "HARBOUR_URL=https://a.test NUXT_SITE_URL=https://b.test", "https://b.test"},
		{nuxt, "${NUXT_SITE_URL-unset}", "HARBOUR_URL=https://a.test NUXT_PUBLIC_SITE_URL=https://b.test", "unset"},
		{nuxt, "${NUXT_SITE_URL-unset}", "HARBOUR_URL=", "unset"},
	} {
		cmd := exec.Command("/bin/sh", "-c", c.set+`echo "`+c.print+`"`)
		cmd.Env = append(strings.Fields(c.env), "PATH=/usr/bin:/bin")
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.env, got, err, c.want)
		}
	}
}

func TestDjangoWarnings(t *testing.T) {
	project := func(settings string, more ...string) tree {
		return files(append([]string{"requirements.txt", "django", "shop/wsgi.py", "",
			"manage.py", "os.environ.setdefault('DJANGO_SETTINGS_MODULE', 'shop.settings')", "shop/settings.py", settings}, more...)...)
	}
	const sites = "INSTALLED_APPS = [\n  'django.contrib.sites',\n]"
	for name, c := range map[string]struct {
		files tree
		want  string // part of the only warning; empty if there must be none
	}{
		"empty":                    {project("DEBUG = False\nALLOWED_HOSTS = []\n"), "shop/settings.py line 2 does not allow this project's address, so Django answers every page with error 400.\n  Now:       ALLOWED_HOSTS = []\n  Change to: ALLOWED_HOSTS = [\"blog.apps.test\", \"localhost\", \"127.0.0.1\"]"},
		"other hosts":              {project("ALLOWED_HOSTS = [\n  'a.test',  # old\n]"), `Change to: ALLOWED_HOSTS = ["blog.apps.test", "a.test"]`},
		"imported":                 {files("requirements.txt", "django", "shop/wsgi.py", "", "manage.py", `"DJANGO_SETTINGS_MODULE", "shop.settings.live"`, "shop/settings/live.py", "from .base import *", "shop/settings/base.py", "ALLOWED_HOSTS = []"), "shop/settings/base.py line 1 "},
		"sites":                    {project(sites), "change the domain to blog.apps.test under Sites"},
		"exact":                    {project("ALLOWED_HOSTS = ['blog.apps.test']"), ""},
		"subdomains":               {project("ALLOWED_HOSTS = ['.apps.test']"), ""},
		"everything":               {project("ALLOWED_HOSTS = ['*']"), ""},
		"from a variable":          {project("ALLOWED_HOSTS = [os.environ['HOST']]"), ""},
		"from a function":          {project("ALLOWED_HOSTS = env.list('HOSTS')"), ""},
		"added to later":           {project("ALLOWED_HOSTS = []\nALLOWED_HOSTS += hosts"), ""},
		"sites not in use":         {project("INSTALLED_APPS = [\n  # 'django.contrib.sites',\n]"), ""},
		"sites set by a migration": {project(sites, "shop/migrations/0002_site.py", "apps.get_model('sites', 'Site')"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, info, err := detect(c.files, Options{Env: map[string]string{"HARBOUR_URL": "https://blog.apps.test"}})
			if err != nil || info.Framework != "Django" {
				t.Fatal(info, err)
			}
			got := strings.Join(info.Warnings, "\n")
			if (c.want == "") != (got == "") || len(info.Warnings) > 1 || !strings.Contains(got, c.want) {
				t.Errorf("got %q", got)
			}
		})
	}
}
