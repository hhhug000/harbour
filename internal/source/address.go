package source

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Sitemaps, feeds, canonical links and social previews need a site's public
// address. HARBOUR_URL has it, and some frameworks take it from a variable or a
// flag. In the others it is part of the project's own code, which Harbour never
// changes: it only points out addresses that were left at a placeholder.

var (
	nuxtVariable = regexp.MustCompile(`\bNUXT_(PUBLIC_)?SITE_URL\b`)
	dotenvFlag   = regexp.MustCompile(`--dotenv[ =]([\w./-]+)`)
	nuxtSite     = regexp.MustCompile(`\bsite\s*:\s*\{[^{}]*\}`)
)

// Modules for Nuxt that read NUXT_SITE_URL.
var nuxtSiteModules = []string{"nuxt-site-config", "@nuxtjs/seo", "@nuxtjs/sitemap", "@nuxtjs/robots", "nuxt-og-image", "nuxt-schema-org", "nuxt-seo-utils", "nuxt-link-checker", "nuxt-simple-sitemap", "nuxt-simple-robots"}

// addressVariables returns shell commands that give a framework the address,
// for its build and its server. What the project sets itself comes first.
func (t tree) addressVariables(fw framework, p *packageJSON) (build, run string) {
	switch fw.dep {
	case "nuxt":
		// A server would prefer its environment to what these set for the build.
		own := t.read(".env")
		for _, script := range p.Scripts {
			own += "\n" + script
			if m := dotenvFlag.FindStringSubmatch(script); m != nil {
				own += "\n" + t.read(path.Clean(m[1]))
			}
		}
		if nuxtVariable.MatchString(comments.ReplaceAllString(own, "")) {
			return "", ""
		}
		set := `[ -z "$HARBOUR_URL" ] || [ -n "${NUXT_PUBLIC_SITE_URL+x}" ] || export NUXT_SITE_URL="${NUXT_SITE_URL-$HARBOUR_URL}"; `
		return set, set
	case "@sveltejs/kit":
		if fw.start == "" {
			return "", ""
		}
		// It must be an origin: without a path or a slash at the end.
		return "", `[ -z "$HARBOUR_URL" ] || export ORIGIN="${ORIGIN-$(echo "$HARBOUR_URL" | sed -E 's#^([^/]+//[^/]+).*#\1#')}"; `
	}
	return "", ""
}

const (
	pageFiles = `^(src/|public/)?index\.html$`
	codeFile  = `\.[cm]?[jt]sx?$`
)

// Where projects keep their address, by the package of the framework.
var addressFiles = map[string]*regexp.Regexp{
	"next":                  regexp.MustCompile(`^(next-sitemap\.config` + codeFile + `|(src/)?app/(.*/)?(layout|page|sitemap|robots|(sitemap|rss|feed|atom)[^/]*/route)` + codeFile + `)`),
	"nuxt":                  regexp.MustCompile(`^nuxt\.config` + codeFile),
	"@react-router/dev":     regexp.MustCompile(`^app/(root|routes/.*(sitemap|rss|feed|robots).*)` + codeFile),
	"@remix-run/dev":        regexp.MustCompile(`^app/(root|routes/.*(sitemap|rss|feed|robots).*)` + codeFile),
	"@sveltejs/kit":         regexp.MustCompile(`^((svelte|vite)\.config` + codeFile + `|src/routes/(.*/)?(sitemap|rss|feed|atom|robots)[^/]*/\+server` + codeFile + `)`),
	"@solidjs/start":        regexp.MustCompile(`^((app|vite)\.config` + codeFile + `|src/routes/(.*/)?(sitemap|rss|feed|robots)[^/]*` + codeFile + `)`),
	"@tanstack/react-start": regexp.MustCompile(`^(vite\.config` + codeFile + `|src/routes/(.*/)?(__root|(sitemap|rss|feed|robots)[^/]*)` + codeFile + `)`),
	"gatsby":                regexp.MustCompile(`^gatsby-config` + codeFile),
	"@docusaurus/core":      regexp.MustCompile(`^docusaurus\.config` + codeFile),
	"vitepress":             regexp.MustCompile(`^(docs/)?\.vitepress/config(/[^/]*)?` + codeFile),
	"@11ty/eleventy": regexp.MustCompile(`^((\.eleventy|eleventy\.config)\.[cm]?js|(src/|content/)?_data/(metadata|meta|site|config)\.([cm]?js|json)|` +
		`((src|content)/)?(feed/)?(sitemap|rss|feed|atom)[^/]*\.(njk|liquid|11ty\.[cm]?js))$`),
	"@angular/core":    regexp.MustCompile(pageFiles),
	"react-scripts":    regexp.MustCompile(pageFiles),
	"@vue/cli-service": regexp.MustCompile(pageFiles),
	"vite":             regexp.MustCompile(pageFiles),
	"parcel":           regexp.MustCompile(pageFiles),
}

// Examples from the frameworks' documentation and starter projects.
const placeholder = `https?://(?:` +
	`(?:[\w-]+\.)*example\.(?:com|org|net)|localhost|127\.0\.0\.1|0\.0\.0\.0|(?:www\.)?acme\.com|my\.site|` +
	`(?:www\.)?your-?(?:domain|site|website|app|docusaurus-test-site)\.\w+|(?:www\.)?my-?(?:domain|site|website|app)\.\w+|` +
	`gatsbystarterblogsource\.gatsbyjs\.io)(?::\d+)?(?:/[^\s"'` + "`" + `<>]*)?`

var (
	// A name that means the site's address, what comes before the address, and
	// the address. The value may be on the next line.
	codeAddress = regexp.MustCompile(`(?i)\b(?:(?:site|base)[_-]?(?:url|uri|address|origin)|[A-Z]+(?:_[A-Z]+)*_(?:SITE|BASE)_URL|metadataBase|hostname|canonical(?:url)?|origin|domain|url|base|host|site|loc|sitemap)["']?` +
		`\s*(?::\s*string\s*)?[:=]\s*([^,;{}\n]*?)["'` + "`" + `]?(` + placeholder + `)`)
	pageAddress = regexp.MustCompile(`(?i)<(?:link|meta)\b[^>]*(?:canonical|og:url|og:image|twitter:image|twitter:url)[^>]*?(` + placeholder + `)`)
	variableUse = regexp.MustCompile(`\b(?:process\.env|import\.meta\.env)\.(\w+)|\benv\.(\w+)`)
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	codeComment = regexp.MustCompile(`(?s)/\*.*?\*/|(?m:(?:^|[\s,;{}()])//[^\n]*)`)
)

const maxWarnings = 5

// placeholders finds addresses that the deployed site would get wrong.
func (t tree) placeholders(fw framework, p *packageJSON, env map[string]string) []string {
	files := addressFiles[fw.dep]
	if files == nil {
		return nil
	}
	var names []string
	for name := range t.names {
		if files.MatchString(name) && !strings.Contains(name, "node_modules/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var out []string
	for _, name := range names {
		text := t.read(name)
		page := path.Ext(name) == ".html"
		find, comment := codeAddress, codeComment
		if page {
			find, comment = pageAddress, htmlComment
		}
		code := comment.ReplaceAllStringFunc(text, blank)
		if fw.dep == "nuxt" && slices.ContainsFunc(nuxtSiteModules, p.has) {
			code = nuxtSite.ReplaceAllStringFunc(code, blank) // NUXT_SITE_URL replaces it
		}
		for _, m := range find.FindAllStringSubmatchIndex(code, -1) {
			at, end := m[len(m)-2], m[len(m)-1]
			if !page && hasOwn(code[m[2]:m[3]], env) {
				continue
			}
			if len(out) == maxWarnings {
				return append(out, "There are more placeholder addresses like these.")
			}
			out = append(out, warning(name, text, at, end, page, env["HARBOUR_URL"]))
		}
	}
	return out
}

// blank keeps the lines and the length, so that positions stay right.
func blank(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, strings.ToValidUTF8(s, " "))
}

// hasOwn reports whether an expression first reads a variable that is set.
func hasOwn(expression string, env map[string]string) bool {
	for _, m := range variableUse.FindAllStringSubmatch(expression, -1) {
		if name := m[1] + m[2]; name == "HARBOUR_URL" || env[name] != "" {
			return true
		}
	}
	return false
}

// warning names the line and, where that is possible, what to write instead.
func warning(name, text string, at, end int, page bool, address string) string {
	start := strings.LastIndexByte(text[:at], '\n') + 1
	stop := len(text)
	if i := strings.IndexByte(text[end:], '\n'); i >= 0 {
		stop = end + i
	}
	found := text[at:end]
	scheme := strings.Index(found, "://") + 3
	rest := "" // the path after the address
	if i := strings.IndexByte(found[scheme:], '/'); i >= 0 {
		rest = found[scheme+i:]
	}
	value := "${process.env.HARBOUR_URL || '" + strings.TrimSuffix(found, rest) + "'}" + rest // in a template string
	quoted := at > 0 && end < len(text) && text[at-1] == text[end] && strings.ContainsRune("\"'`", rune(text[end]))
	before, after := text[start:at], text[end:stop]
	switch {
	case page || !regexp.MustCompile(codeFile).MatchString(name):
		if address == "" {
			address = "https://your-address"
		}
		before += strings.TrimSuffix(address, "/") + rest
	case quoted && (rest == "" || rest == "/"):
		or := "||"
		if strings.Contains(before, "??") {
			or = "??"
		}
		before = before[:len(before)-1] + "process.env.HARBOUR_URL " + or + " " + text[at-1:end+1]
		after = after[1:]
	case quoted:
		before = before[:len(before)-1] + "`" + value + "`"
		after = after[1:]
	default:
		before += value
	}
	return fmt.Sprintf("Warning: %s line %d has the placeholder address %s, so links in sitemaps, feeds or previews will be wrong.\n  Now:       %s\n  Change to: %s",
		name, strings.Count(text[:at], "\n")+1, found, shorten(text[start:stop]), shorten(before+after))
}

func shorten(line string) string {
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 300 {
		return string(r[:300]) + "..."
	}
	return line
}

var (
	settingsModule = regexp.MustCompile(`DJANGO_SETTINGS_MODULE["']\s*,\s*["']([\w.]+)["']`)
	starImport     = regexp.MustCompile(`(?m)^\s*from\s+\.(\w+)\s+import\s+\*`)
	allowedHosts   = regexp.MustCompile(`(?m)^ALLOWED_HOSTS\s*(?::[^=\n]+)?=\s*[\[(]([^\])]*)[\])]`)
	pythonString   = regexp.MustCompile(`"([^"\n]*)"|'([^'\n]*)'`)
	sitesModel     = regexp.MustCompile(`get_model\(\s*["']sites["']|django\.contrib\.sites\.models`)
)

// djangoWarnings points out settings that refuse the project's address, or that
// keep another one. Only plain lists are judged: the rest is known when it runs.
func (t tree) djangoWarnings(env map[string]string) []string {
	address, err := url.Parse(env["HARBOUR_URL"])
	if err != nil || address.Hostname() == "" {
		return nil
	}
	host := strings.ToLower(address.Hostname())
	module := env["DJANGO_SETTINGS_MODULE"]
	if module == "" {
		if m := settingsModule.FindStringSubmatch(t.read("manage.py")); m != nil {
			module = m[1]
		}
	}
	base := strings.ReplaceAll(module, ".", "/")
	queue := []string{t.first(base+".py", base+"/__init__.py")}
	all := ""
	var found, text string
	var at []int
	for seen := 0; seen < len(queue) && seen < 10; seen++ {
		name := queue[seen]
		source := t.read(name)
		code := comments.ReplaceAllStringFunc(source, blank)
		all += code + "\n"
		if m := allowedHosts.FindStringSubmatchIndex(code); m != nil {
			found, text, at = name, source, m
		}
		for _, m := range starImport.FindAllStringSubmatch(code, -1) {
			if next := path.Join(path.Dir(name), m[1]+".py"); t.has(next) && !slices.Contains(queue, next) {
				queue = append(queue, next)
			}
		}
	}

	var out []string
	// Mentioned once, so nothing else adds to it.
	if at != nil && strings.Count(all, "ALLOWED_HOSTS") == 1 {
		list := comments.ReplaceAllStringFunc(text, blank)[at[2]:at[3]]
		var hosts []string
		allowed := false
		for _, m := range pythonString.FindAllStringSubmatch(list, -1) {
			h := m[1] + m[2]
			hosts = append(hosts, h)
			h = strings.ToLower(h)
			allowed = allowed || h == "*" || h == host || (strings.HasPrefix(h, ".") && strings.HasSuffix("."+host, h))
		}
		if plain := strings.Trim(pythonString.ReplaceAllString(list, ""), ", \t\r\n") == ""; plain && !allowed {
			if len(hosts) == 0 { // an empty list allows these during development
				hosts = []string{"localhost", "127.0.0.1"}
			}
			out = append(out, fmt.Sprintf("Warning: %s line %d does not allow this project's address, so Django answers every page with error 400.\n  Now:       %s\n  Change to: ALLOWED_HOSTS = [\"%s\"]",
				found, strings.Count(text[:at[0]], "\n")+1, shorten(strings.Join(strings.Fields(text[at[0]:at[1]]), " ")), strings.Join(append([]string{host}, hosts...), `", "`)))
		}
	}
	if strings.Contains(all, "django.contrib.sites\"") || strings.Contains(all, "django.contrib.sites'") {
		for name := range t.names {
			if path.Ext(name) == ".py" && strings.Contains(name, "migrations/") && sitesModel.MatchString(t.read(name)) {
				return out // the project sets it itself
			}
		}
		out = append(out, fmt.Sprintf("Note: this project uses Django's sites framework, which keeps its address in the database and starts with example.com.\n  If sitemaps, feeds or emails show example.com, change the domain to %s under Sites in Django's admin.", address.Host))
	}
	return out
}
