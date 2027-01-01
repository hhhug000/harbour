package source

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type packageJSON struct {
	Main            string                     `json:"main"`
	PackageManager  string                     `json:"packageManager"`
	Scripts         map[string]string          `json:"scripts"`
	Dependencies    map[string]json.RawMessage `json:"dependencies"`
	DevDependencies map[string]json.RawMessage `json:"devDependencies"`
	Engines         json.RawMessage            `json:"engines"`
}

func (p *packageJSON) has(dep string) bool {
	return p.Dependencies[dep] != nil || p.DevDependencies[dep] != nil
}

// framework is a JavaScript framework that Harbour knows how to run.
type framework struct {
	dep, name string
	build     string // used if there is no build script
	start     string // of the server; empty if the build produces files
	out       string // folders the files may be in
	spa       bool   // every address is answered by index.html
}

// More specific ones first: most of these also depend on Vite.
var frameworks = []framework{
	{dep: "next", name: "Next.js", build: "next build", start: "next start"},
	{dep: "nuxt", name: "Nuxt", build: "nuxt build", start: "node .output/server/index.mjs"},
	{dep: "@react-router/dev", name: "React Router", build: "react-router build", start: "react-router-serve ./build/server/index.js"},
	{dep: "@remix-run/dev", name: "Remix", build: "remix vite:build", start: "remix-serve ./build/server/index.js"},
	{dep: "@sveltejs/kit", name: "SvelteKit", build: "vite build", start: "node build"},
	{dep: "@solidjs/start", name: "SolidStart", build: "vinxi build", start: "node .output/server/index.mjs"},
	{dep: "@tanstack/react-start", name: "TanStack Start", build: "vite build", start: "node .output/server/index.mjs"},
	{dep: "@nestjs/core", name: "NestJS", build: "nest build", start: "node dist/main"},
	{dep: "astro", name: "Astro", build: "astro build", out: "dist"},
	{dep: "gatsby", name: "Gatsby", build: "gatsby build", out: "public"},
	{dep: "@docusaurus/core", name: "Docusaurus", build: "docusaurus build", out: "build"},
	{dep: "vitepress", name: "VitePress", build: "vitepress build", out: ".vitepress/dist docs/.vitepress/dist"},
	{dep: "@11ty/eleventy", name: "Eleventy", build: "eleventy", out: "_site"},
	{dep: "@angular/core", name: "Angular", build: "ng build", out: "dist/*/browser dist/*", spa: true},
	{dep: "react-scripts", name: "Create React App", build: "react-scripts build", out: "build", spa: true},
	{dep: "@vue/cli-service", name: "Vue CLI", build: "vue-cli-service build", out: "dist", spa: true},
	{dep: "vite", name: "Vite", build: "vite build", out: "dist", spa: true},
	{dep: "parcel", name: "Parcel", build: "parcel build", out: "dist", spa: true},
}

// Libraries that only give a plain server a better name than "Node.js".
var servers = [][2]string{{"express", "Express"}, {"fastify", "Fastify"}, {"hono", "Hono"}, {"koa", "Koa"}}

// Scripts that run a development server, or serve what the build made.
var devServer = regexp.MustCompile(`\b(vite|react-scripts|react-app-rewired|craco|ng serve|webpack serve|webpack-dev-server|vue-cli-service|parcel|astro|gatsby|docusaurus|vitepress|eleventy|live-server|http-server|serve|nuxt (dev|start|preview)|vinxi (dev|start))\b(\s|$)`)

var (
	exported    = regexp.MustCompile(`\boutput\s*:\s*["']export["']`)
	noServer    = regexp.MustCompile(`\bssr\s*:\s*false\b`)
	serverCode  = regexp.MustCompile(`(?i)\blisten\(|\bserve\(|createServer|express|fastify`)
	exactPM     = regexp.MustCompile(`^(npm|pnpm|yarn|bun)@(\d+)(\.\d+\.\d+[\w.-]*)?(\+\w+[\w.]*)?$`)
	lockVersion = regexp.MustCompile(`(?m)^lockfileVersion:\s*['"]?(\d+)`)
	number      = regexp.MustCompile(`\d+`)
)

const defaultNode = 24

func (t tree) nodeVersion(p *packageJSON) int {
	var engines struct{ Node string }
	json.Unmarshal(p.Engines, &engines) // may have any shape
	for _, want := range []string{t.read(".nvmrc"), t.read(".node-version"), engines.Node} {
		n, err := strconv.Atoi(number.FindString(want))
		if err != nil || n < 16 || n > 40 {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(want), ">") {
			return max(n, defaultNode)
		}
		return n
	}
	return defaultNode
}

// packageManager returns its name, the npm package that installs it, and the
// install command. Installing tolerates a lockfile that is slightly behind.
func (t tree) packageManager(p *packageJSON) (name, tool, install string) {
	var version string
	major := 0
	if m := exactPM.FindStringSubmatch(p.PackageManager); m != nil {
		name, version = m[1], m[2]+m[3]
		major, _ = strconv.Atoi(m[2])
	} else {
		switch {
		case t.has("pnpm-lock.yaml"):
			name = "pnpm"
		case t.has("yarn.lock"):
			name = "yarn"
		case t.has("bun.lock"), t.has("bun.lockb"):
			name = "bun"
		default:
			name = "npm"
		}
	}
	switch name {
	case "pnpm":
		if version == "" {
			version = "10"
			if m := lockVersion.FindStringSubmatch(t.read("pnpm-lock.yaml")); m != nil && m[1] < "9" && len(m[1]) == 1 {
				version = map[string]string{"6": "8", "5": "7"}[m[1]]
				if version == "" {
					version = "7"
				}
			}
		}
		return name, "pnpm@" + version, "pnpm install --no-frozen-lockfile --config.dangerouslyAllowAllBuilds=true"
	case "yarn":
		if major > 1 || (major == 0 && strings.Contains(t.read("yarn.lock"), "__metadata:")) {
			if version == "" {
				version = "4"
			}
			return name, "@yarnpkg/cli-dist@" + version, "yarn install"
		}
		return name, "yarn@1", "yarn install"
	case "bun":
		if version == "" {
			version = "1"
		}
		return name, "bun@" + version, "bun install"
	}
	return "npm", "", "npm install --no-audit --no-fund"
}

func (t tree) node(start string) (*plan, error) {
	if !t.has("package.json") {
		return nil, nil
	}
	var p packageJSON
	if err := json.Unmarshal([]byte(t.read("package.json")), &p); err != nil {
		return nil, fmt.Errorf("package.json cannot be read: %w", err)
	}
	pm, tool, install := t.packageManager(&p)

	fw := framework{name: "Node.js"}
	if i := slices.IndexFunc(frameworks, func(f framework) bool { return p.has(f.dep) }); i >= 0 {
		fw = frameworks[i]
	}
	build, adapter := fw.build, ""
	if p.Scripts["build"] != "" {
		build = pm + " run build"
	} else if fw.dep == "vitepress" && p.Scripts["docs:build"] != "" { // as its own setup names it
		build = pm + " run docs:build"
	}
	script := ""
	for _, name := range []string{"start:prod", "start:production", "start"} {
		if s := p.Scripts[name]; s != "" && !devServer.MatchString(s) {
			script = name
			break
		}
	}

	// Some frameworks produce a server or files, depending on their settings.
	config := func(name string) string {
		return t.read(t.first(name+".ts", name+".js", name+".mjs", name+".cjs", name+".mts"))
	}
	files := func(out string, spa bool) { fw.start, fw.out, fw.spa, script = "", out, spa, "" }
	switch fw.dep {
	case "next":
		if exported.MatchString(config("next.config")) {
			files("out", false)
		}
	case "@react-router/dev":
		if noServer.MatchString(config("react-router.config")) {
			files("build/client", true)
		}
	case "@sveltejs/kit":
		switch {
		case p.has("@sveltejs/adapter-static"):
			files("build", true)
		case !p.has("@sveltejs/adapter-node"):
			// The automatic adapter then picks the one for Node.
			adapter = "ENV GCP_BUILDPACKS=1\n"
		}
	case "@tanstack/react-start":
		if script == "" && !p.has("nitro") {
			fw.start = "npx --yes srvx --prod -s ../client dist/server/server.js"
		}
	case "astro":
		// Feeds and sitemaps need the address. A flag in the script itself works
		// with every package manager and with more commands after it.
		if s := p.Scripts["build"]; s == "" {
			build += ` --site "$HARBOUR_URL"`
		} else if !strings.Contains(s, "--site") {
			build = `sed -i 's/astro build/astro build --site $HARBOUR_URL/' package.json && ` + build
		}
		if p.has("@astrojs/node") {
			fw.start, fw.out = "node ./dist/server/entry.mjs", ""
		}
	}

	setBuild, setRun := t.addressVariables(fw, &p)
	placeholders := func(env map[string]string) []string { return t.placeholders(fw, &p, env) }

	code := ""
	runtime := "node "
	if pm == "bun" {
		runtime = "bun "
	}
	switch {
	case start != "":
		code = t.read(entryOf(start))
	case fw.start != "" && fw.dep != "next" && fw.dep != "@nestjs/core" && script == "":
		start = fw.start
	case script != "":
		start = pm + " run " + script
		code = t.read(entryOf(p.Scripts[script]))
	case fw.start != "":
		start = fw.start
	case fw.out == "":
		names := []string{path.Clean(p.Main)}
		for _, dir := range []string{"", "src/"} {
			for _, name := range []string{"server", "index", "app", "main"} {
				names = append(names, dir+name+".js", dir+name+".mjs", dir+name+".cjs", dir+name+".ts")
			}
		}
		for _, name := range names {
			// Without a start script, a script may just as well be for the browser.
			if t.has(name) && safeName.MatchString(name) && (serverCode.MatchString(t.read(name)) || !t.anyIndex()) {
				start, code = runtime+name, t.read(name)
				break
			}
		}
		if start == "" && build == "" {
			return nil, nil // perhaps a static site, or a Python project with some tools
		}
		if start == "" {
			fw.name, fw.out = "JavaScript site", "dist build out public _site ."
		}
	}
	if fw.dep == "" && fw.out == "" {
		for _, s := range servers {
			if p.has(s[0]) {
				fw.name = s[1]
				break
			}
		}
	}

	version := t.nodeVersion(&p)
	var b strings.Builder
	fmt.Fprintf(&b, "FROM node:%d-slim AS base\n", version)
	if p.has("prisma") || p.has("@prisma/client") {
		b.WriteString(systemPackages("ca-certificates openssl"))
	}
	if tool != "" {
		fmt.Fprintf(&b, "RUN npm install -g --force --no-audit --no-fund %s\n", tool)
	}
	// Yarn keeps packages outside the project otherwise.
	b.WriteString("ENV PATH=/app/node_modules/.bin:$PATH YARN_ENABLE_GLOBAL_CACHE=false YARN_ENABLE_IMMUTABLE_INSTALLS=false\nWORKDIR /app\n\n")
	b.WriteString("FROM base AS build\n" + adapter + buildEnv + "COPY . .\n")
	b.WriteString(installPackages(install, "ca-certificates git python3 make g++"))
	if build != "" {
		b.WriteString(withEnv(setBuild + build))
	}
	detail := fmt.Sprintf("Using Node.js %d and %s", version, pm)
	if start == "" {
		b.WriteString(`RUN for d in ` + fw.out + `; do if [ -f "$d/index.html" ]; then cp -r "$d" /site && rm -rf /site/node_modules && exit 0; fi; done; ` +
			`echo "The build made no index.html in: ` + strings.ReplaceAll(fw.out, " .", " the top folder") + `" >&2; exit 1` + "\n\n")
		b.WriteString(nginx("COPY --from=build /site /site", fw.spa))
		return &plan{name: fw.name, detail: detail + "; serving the built files with nginx", ignore: commonIgnore, dockerfile: b.String(), placeholders: placeholders}, nil
	}
	port := port(start+"\n"+p.Scripts[script], code, "3000")
	b.WriteString("\nFROM base\nCOPY --from=build --chown=node:node /app /app\nRUN chown node:node /app\nUSER node\n" +
		"ENV NODE_ENV=production HOST=0.0.0.0 HOSTNAME=0.0.0.0 PROTOCOL_HEADER=x-forwarded-proto PORT=" + port + "\nEXPOSE " + port + "\n" + command(setRun+start))
	return &plan{name: fw.name, detail: detail + "; starting with: " + start, ignore: commonIgnore, dockerfile: b.String(), placeholders: placeholders}, nil
}

func (t tree) anyIndex() bool { p, _ := t.static(""); return p != nil }

var entryFile = regexp.MustCompile(`[\w./-]+\.(?:[cm]?[jt]s|py)\b`)

// entryOf finds the source file that a command runs.
func entryOf(command string) string { return path.Clean(entryFile.FindString(command)) }
