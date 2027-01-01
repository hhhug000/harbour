package source

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Options say what to build. Empty fields are detected.
type Options struct {
	Folder     string            // the project's folder in the source
	Dockerfile string            // relative to Folder
	Start      string            // the command that runs the app, without a Dockerfile
	Env        map[string]string // the variables it is built and run with
}

// Info describes a finished context.
type Info struct {
	Framework string // what was detected, such as "Next.js" or "Dockerfile"
	Folder    string
	Detail    string // how it is built and run, for the log
	Port      int    // that a Dockerfile exposes itself, not through its base image
	Warnings  []string
}

// tree is a source that has not been packed yet.
type tree struct {
	names map[string]bool // slash-separated paths of regular files
	load  func(name string) []byte
	dir   string
}

func (t tree) in(dir string) tree {
	if dir == "" {
		return t
	}
	sub := tree{names: map[string]bool{}, load: t.load, dir: path.Join(t.dir, dir)}
	for name := range t.names {
		if rest, ok := strings.CutPrefix(name, dir+"/"); ok {
			sub.names[rest] = true
		}
	}
	return sub
}

func (t tree) has(name string) bool { return t.names[name] }

func (t tree) read(name string) string {
	if !t.names[name] {
		return ""
	}
	return string(bytes.TrimPrefix(t.load(path.Join(t.dir, name)), []byte("\ufeff")))
}

// first returns the first of these files that exists.
func (t tree) first(names ...string) string {
	for _, n := range names {
		if t.names[n] {
			return n
		}
	}
	return ""
}

// plan is a generated build.
type plan struct {
	name, detail string
	dockerfile   string
	ignore       string
	placeholders func(env map[string]string) []string // warnings; may be nil
}

// Dockerfiles that Harbour writes use only values checked here or fixed ones.
var safeName = regexp.MustCompile(`^[\w][\w./-]*$`)

// detect decides what to build. The plan is nil if the source has a Dockerfile.
func detect(t tree, o Options) (*plan, Info, error) {
	info := Info{Folder: o.Folder}
	if t = t.in(o.Folder); len(t.names) == 0 {
		return nil, info, fmt.Errorf("there is nothing in the folder %s of the source", path.Join("/", o.Folder))
	}
	name := cmp.Or(o.Dockerfile, "Dockerfile")
	own := func(t tree) bool {
		if !t.has(name) {
			return false
		}
		info.Framework, info.Port = "Dockerfile", exposed(t.read(name))
		return true
	}
	if own(t) {
		return nil, info, nil
	}
	if name != "Dockerfile" {
		return nil, info, fmt.Errorf("there is no %s in the source", path.Join(o.Folder, name))
	}
	p, err := t.plan(o.Start)
	if err != nil {
		return nil, info, err
	}
	if p == nil && o.Folder == "" { // perhaps the project is in a folder of its own
		folder, err := t.onlyProject(o.Start)
		if err != nil {
			return nil, info, err
		}
		if folder != "" {
			info.Folder = folder
			if t = t.in(folder); own(t) {
				return nil, info, nil
			}
			if p, err = t.plan(o.Start); err != nil {
				return nil, info, err
			}
		}
	}
	if p == nil {
		return nil, info, errors.New("could not tell how to run this. Harbour recognises JavaScript, Python and Go projects and folders with an index.html; anything else needs a Dockerfile")
	}
	info.Framework, info.Detail = p.name, p.detail
	if p.placeholders != nil {
		info.Warnings = p.placeholders(o.Env)
	}
	return p, info, nil
}

var (
	stage  = regexp.MustCompile(`(?im)^\s*FROM\s`)
	expose = regexp.MustCompile(`(?im)^\s*EXPOSE\s+(.+)$`)
)

// exposed returns the lowest port of a Dockerfile's last stage, or 0.
func exposed(dockerfile string) int {
	if all := stage.FindAllStringIndex(dockerfile, -1); all != nil {
		dockerfile = dockerfile[all[len(all)-1][0]:]
	}
	lowest := 0
	for _, m := range expose.FindAllStringSubmatch(dockerfile, -1) {
		for _, word := range strings.Fields(m[1]) {
			n, err := strconv.Atoi(strings.TrimSuffix(word, "/tcp"))
			if err == nil && n > 0 && n < 65536 && (lowest == 0 || n < lowest) {
				lowest = n
			}
		}
	}
	return lowest
}

// onlyProject looks one folder down, then two.
func (t tree) onlyProject(start string) (string, error) {
	for depth := 1; depth <= 2; depth++ {
		folders := map[string]bool{}
		for name := range t.names {
			if parts := strings.Split(name, "/"); len(parts) == depth+1 {
				folders[strings.Join(parts[:depth], "/")] = true
			}
		}
		var found []string
		for folder := range folders {
			if slices.ContainsFunc(strings.Split(folder, "/"), func(s string) bool {
				return strings.HasPrefix(s, ".") || slices.Contains([]string{"node_modules", "vendor", "test", "tests", "docs", "examples"}, s)
			}) {
				continue
			}
			if p, err := t.in(folder).plan(start); p != nil || err != nil {
				found = append(found, folder)
			}
		}
		slices.Sort(found)
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			return "", fmt.Errorf("found several projects: %s. Enter the one to run as the folder in the project's settings", strings.Join(found, ", "))
		}
	}
	return "", nil
}

// plan returns nil if nothing is recognised.
func (t tree) plan(start string) (*plan, error) {
	if start == "" {
		start = t.procfile()
	}
	builders := []func(string) (*plan, error){t.node, t.python, t.golang, t.static}
	if t.has("manage.py") || t.has("go.mod") { // a package.json beside these only builds assets
		builders = []func(string) (*plan, error){t.python, t.golang, t.node, t.static}
	}
	for _, build := range builders {
		if p, err := build(start); p != nil || err != nil {
			return p, err
		}
	}
	return nil, nil
}

func (t tree) procfile() string {
	for line := range strings.Lines(t.read("Procfile")) {
		if command, ok := strings.CutPrefix(line, "web:"); ok {
			return strings.TrimSpace(command)
		}
	}
	return ""
}

// command renders a CMD that runs a shell command.
func command(shell string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode([]string{"/bin/sh", "-c", shell})
	return "CMD " + b.String()
}

// buildEnv is read by every build step that needs the project's variables.
const buildEnv = "RUN echo 'set -a; [ ! -f /run/secrets/env ] || . /run/secrets/env; set +a; unset NODE_ENV' > /build-env\n"

// withEnv runs a build step with the project's variables, which are mounted
// for that step only.
func withEnv(command string) string {
	return "RUN --mount=type=secret,id=env . /build-env; " + command + "\n"
}

const apt = "apt-get update -qq && apt-get install -y -qq --no-install-recommends "

// installPackages gets compilers only if installing fails without them: they
// take longer to install than most projects take to build.
func installPackages(command, tools string) string {
	return withEnv("{ " + command + "; } || { echo 'Trying again with build tools'; " + apt + tools + " >/dev/null && " + command + "; }")
}

// systemPackages adds what an app needs to run.
func systemPackages(names string) string {
	if names == "" {
		return ""
	}
	return "RUN " + apt + names + " && rm -rf /var/lib/apt/lists/*\n"
}

var (
	readsPort = regexp.MustCompile(`(?i)(env\b.{0,20}|env\(["'])\bPORT\b`)
	listens   = regexp.MustCompile(`(?i)\b(?:listen\w*|run|start)\(\s*(?:["'` + "`" + `][\w.]*:)?(\d{2,5})\b`)
	portValue = regexp.MustCompile(`(?i)\bport\b["']?\s*(?::=|=|:)\s*(\d{2,5})\b`)
	portFlag  = regexp.MustCompile(`(?:(?:^|\s)(?:-p|--port)[ =]|\bPORT=|--(?:bind|host|listen)[ =]\S*?:)(\d{2,5})\b`)
	// Ports in a source file that belong to something the app talks to.
	otherPorts = []string{"25", "465", "587", "1433", "3306", "5432", "5672", "6379", "9200", "27017"}
)

// port finds the port an app insists on. Apps that follow $PORT get the default.
func port(start, code, fallback string) string {
	if m := portFlag.FindStringSubmatch(start); m != nil {
		return m[1]
	}
	if readsPort.MatchString(code) {
		return fallback
	}
	for _, re := range []*regexp.Regexp{listens, portValue} {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			if n, _ := strconv.Atoi(m[1]); n > 0 && n < 65536 && !slices.Contains(otherPorts, m[1]) {
				return m[1]
			}
		}
	}
	return fallback
}

const commonIgnore = "\n**/.git\n**/node_modules\n**/.venv\n**/venv\n**/__pycache__\nDockerfile.dockerignore\n"

// nginx serves /site. The image fills in PORT when it starts.
func nginx(copy string, singlePage bool) string {
	fallback := "=404"
	if singlePage {
		fallback = "/index.html"
	}
	return `FROM nginx:alpine
ENV PORT=80 NGINX_ENVSUBST_FILTER='^PORT$' NGINX_ENTRYPOINT_QUIET_LOGS=1
RUN sed -i 's/ notice;/ warn;/' /etc/nginx/nginx.conf
COPY <<'EOF' /etc/nginx/templates/default.conf.template
server {
  listen ${PORT};
  root /site;
  absolute_redirect off;
  gzip on;
  gzip_types text/css application/javascript application/json image/svg+xml;
  error_page 404 /404.html;
  location ~ /\.(?!well-known/) { return 404; }
  location / { try_files $uri $uri.html $uri/ ` + fallback + `; }
}
EOF
` + copy + "\nEXPOSE 80\n"
}

func (t tree) static(string) (*plan, error) {
	for _, dir := range []string{".", "public", "dist", "build", "_site"} {
		if t.has(path.Join(dir, "index.html")) {
			return &plan{
				name: "Static site", detail: "Serving the folder " + dir + " with nginx",
				dockerfile: nginx("COPY "+dir+" /site", false), ignore: "**/.*\n!**/.well-known\nDockerfile\n",
			}, nil
		}
	}
	return nil, nil
}

func (t tree) golang(start string) (*plan, error) {
	if !t.has("go.mod") {
		return nil, nil
	}
	// The main package is in the top folder or the only one below cmd.
	mains := map[string]string{}
	for name := range t.names {
		dir := path.Dir(name)
		if path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") || (dir != "." && path.Dir(dir) != "cmd") || !safeName.MatchString(name) {
			continue
		}
		if code := t.read(name); regexp.MustCompile(`(?m)^package main\b`).MatchString(code) {
			mains[dir] += code
		}
	}
	var dir string
	switch {
	case mains["."] != "":
		dir = "."
	case len(mains) == 1:
		for dir = range mains {
		}
	case len(mains) == 0:
		return nil, nil
	default:
		return nil, errors.New("this Go project has several programs below cmd; add a Dockerfile that builds the right one")
	}
	if start == "" {
		start = "/usr/local/bin/app"
	}
	p := port(start, mains[dir], "8080")
	return &plan{name: "Go", detail: "Building ./" + dir, ignore: commonIgnore, dockerfile: `FROM golang:1-alpine AS build
RUN apk add --no-cache git
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto
WORKDIR /app
COPY . .
` + buildEnv + withEnv("go build -o /out/app ./"+dir) + `
FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata && adduser -D app
WORKDIR /app
COPY --from=build --chown=app /app /app
COPY --from=build /out/app /usr/local/bin/app
RUN chown app /app
USER app
ENV PORT=` + p + `
EXPOSE ` + p + "\n" + command(start)}, nil
}
