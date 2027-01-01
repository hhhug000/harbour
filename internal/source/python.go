package source

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const defaultPython = 13 // of Python 3

var (
	pythonVersion  = regexp.MustCompile(`3\.(\d+)`)
	requiresPython = regexp.MustCompile(`(?m)^\s*(?:requires-python|python|python_version)\s*=\s*["']([^"']+)["']`)
	versionClause  = regexp.MustCompile(`(>=|<=|==|~=|!=|\^|~|>|<)?\s*3(?:\.(\d+))?(\.\d+)?`)
	pythonApp      = regexp.MustCompile(`(?m)^(\w+)(?:\s*:\s*[\w.]+)?\s*=\s*(?:\w+\.)*(FastAPI|Starlette|Litestar|Quart|Flask)\(`)
	appFactory     = regexp.MustCompile(`(?m)^def (create_app|make_app)\(`)
	comments       = regexp.MustCompile(`(?m)#.*$`)
	poetryProject  = regexp.MustCompile(`(?m)^\[tool\.poetry\]`)
	projectTable   = regexp.MustCompile(`(?m)^\[project\]`)
)

// System packages that Python packages need, to build and to run.
var pythonLibraries = []struct{ dep, build, run string }{
	{"psycopg2", "libpq-dev", "libpq5"},
	{"psycopg", "libpq-dev", "libpq5"},
	{"mysqlclient", "default-libmysqlclient-dev pkg-config", "libmariadb3"},
	{"opencv-python", "", "libgl1 libglib2.0-0"},
}

func (t tree) pythonMinor(manifests string) int {
	for _, pinned := range []string{t.read(".python-version"), t.read("runtime.txt")} {
		if m := pythonVersion.FindStringSubmatch(pinned); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	m := requiresPython.FindStringSubmatch(manifests)
	if m == nil {
		return defaultPython
	}
	for _, minor := range []int{defaultPython, 12, 11, 10, 9, 8, 14, 15} {
		if allows(m[1], minor) {
			return minor
		}
	}
	return defaultPython
}

// allows reports whether a version range such as ">=3.9,<3.12" includes 3.minor.
func allows(ranges string, minor int) bool {
	for _, m := range versionClause.FindAllStringSubmatch(ranges, -1) {
		if m[2] == "" { // only "3"
			continue
		}
		n, _ := strconv.Atoi(m[2])
		ok := true
		switch m[1] {
		case ">=", "^":
			ok = minor >= n
		case ">":
			ok = minor > n || (minor == n && m[3] != "")
		case "<=":
			ok = minor <= n
		case "<":
			ok = minor < n
		case "!=":
			ok = minor != n || m[3] != ""
		case "~=":
			ok = minor == n || (minor > n && m[3] == "")
		default:
			ok = minor == n
		}
		if !ok {
			return false
		}
	}
	return true
}

func (t tree) python(start string) (*plan, error) {
	manifest := t.first("uv.lock", "poetry.lock", "Pipfile", "requirements.txt", "pyproject.toml", "setup.py")
	var scripts []string // most likely ones first
	for name := range t.names {
		if path.Ext(name) == ".py" && strings.Count(name, "/") <= 2 && safeName.MatchString(name) &&
			!strings.HasPrefix(path.Base(name), "test") && !strings.HasPrefix(name, "tests/") && !strings.Contains(name, "-") &&
			!strings.Contains(name, "venv/") && !strings.Contains(name, "site-packages") {
			scripts = append(scripts, name)
		}
	}
	usual := []string{"main.py", "app.py", "server.py", "wsgi.py", "asgi.py", "api.py", "run.py", "streamlit_app.py", "__init__.py"}
	rank := func(name string) int {
		i := slices.Index(usual, path.Base(name))
		if i < 0 {
			i = len(usual)
		}
		return strings.Count(name, "/")*100 + i
	}
	slices.SortFunc(scripts, func(a, b string) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	if manifest == "" && (len(scripts) == 0 || strings.Contains(scripts[0], "/")) {
		return nil, nil
	}

	pyproject := t.read("pyproject.toml")
	wanted := strings.ToLower(comments.ReplaceAllString(t.read("requirements.txt")+"\n"+t.read("Pipfile")+"\n"+pyproject+"\n"+t.read("setup.py"), ""))
	needs := func(dep string) bool {
		return regexp.MustCompile(`(?m)(?:^|["'\s])` + dep + `(?:$|[\s\[<>=~!;"',@])`).MatchString(wanted)
	}

	name, code, extra, collect := "Python", "", "", ""
	app := func() (file, variable, kind string) {
		for _, s := range scripts {
			if m := pythonApp.FindStringSubmatch(t.read(s)); m != nil {
				return s, m[1], m[2]
			}
		}
		for _, s := range scripts {
			if m := appFactory.FindStringSubmatch(t.read(s)); m != nil && needs("flask") {
				return s, m[1] + "()", "Flask"
			}
		}
		return
	}
	file, variable, kind := app()
	add := func(dep string) {
		if !needs(dep) {
			extra += " " + dep
		}
	}
	wsgi := slices.IndexFunc(scripts, func(s string) bool { return path.Base(s) == "wsgi.py" && path.Dir(s) != "." })
	runs := start
	switch {
	case t.has("manage.py") && wsgi >= 0:
		name = "Django"
		add("gunicorn")
		runs = "python manage.py migrate --noinput && gunicorn " + module(scripts[wsgi]) + ":application --bind 0.0.0.0:$PORT --threads 8"
		if needs("whitenoise") {
			collect = withEnv("python manage.py collectstatic --noinput")
		}
	case needs("streamlit"):
		name = "Streamlit"
		for _, s := range scripts {
			if strings.Contains(t.read(s), "streamlit") {
				runs = "streamlit run " + s + " --server.address 0.0.0.0 --server.port $PORT --server.headless true"
				break
			}
		}
	case kind == "Flask":
		name = kind
		add("gunicorn")
		runs = "gunicorn '" + module(file) + ":" + variable + "' --bind 0.0.0.0:$PORT --threads 8"
	case kind != "":
		name = kind
		add("uvicorn")
		runs = "uvicorn " + module(file) + ":" + variable + " --host 0.0.0.0 --port $PORT --proxy-headers --forwarded-allow-ips '*'"
	default:
		if needs("gradio") {
			name = "Gradio"
		}
		// A script of an unusual name only counts if it is the only one.
		if i := slices.IndexFunc(scripts, func(s string) bool { return rank(s) < len(usual)-1 }); i >= 0 {
			runs, code = "python "+scripts[i], t.read(scripts[i])
		} else if n := len(scripts); n > 0 && !strings.Contains(scripts[0], "/") && (n == 1 || strings.Contains(scripts[1], "/")) {
			runs, code = "python "+scripts[0], t.read(scripts[0])
		}
	}
	if start != "" {
		runs, code = start, t.read(entryOf(start))
		if !strings.Contains(start, "gunicorn") && !strings.Contains(start, "uvicorn") {
			extra = ""
		}
	}
	if runs == "" {
		return nil, nil
	}

	install, tool := "", "pip"
	switch {
	case manifest == "uv.lock", manifest == "pyproject.toml" && projectTable.MatchString(pyproject):
		tool, install = "uv", "pip install uv && uv sync --no-dev --inexact"
	case manifest == "poetry.lock", manifest == "pyproject.toml" && poetryProject.MatchString(pyproject):
		tool, install = "Poetry", "python -m venv /opt/poetry && /opt/poetry/bin/pip install poetry && /opt/poetry/bin/poetry install --only main --no-root"
	case manifest == "Pipfile":
		tool, install = "Pipenv", "python -m venv /opt/pipenv && /opt/pipenv/bin/pip install pipenv && "
		if !t.has("Pipfile.lock") {
			install += "/opt/pipenv/bin/pipenv lock && "
		}
		install += "/opt/pipenv/bin/pipenv requirements > /tmp/requirements.txt && pip install -r /tmp/requirements.txt"
	case manifest == "requirements.txt":
		install = "pip install -r requirements.txt"
	case manifest == "setup.py":
		install = "pip install ."
	}
	const tools = "build-essential git"
	buildLibs, runLibs := "", ""
	for _, l := range pythonLibraries {
		if needs(l.dep) {
			runLibs = strings.TrimSpace(runLibs + " " + l.run)
			if l.build != "" {
				buildLibs = strings.TrimSpace(buildLibs + " " + l.build)
			}
		}
	}
	if buildLibs != "" {
		buildLibs += " " + tools
	}
	version := "3." + strconv.Itoa(t.pythonMinor(t.read("Pipfile")+"\n"+pyproject))
	p := port(start, code, "8000")

	df := "FROM python:" + version + "-slim AS base\n" + systemPackages(runLibs) +
		"ENV VIRTUAL_ENV=/opt/venv PATH=/opt/venv/bin:$PATH PYTHONUNBUFFERED=1 PYTHONPATH=/app:/app/src PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1\nWORKDIR /app\n\n" +
		"FROM base AS build\n" + systemPackages(buildLibs) +
		"ENV UV_PROJECT_ENVIRONMENT=/opt/venv UV_PYTHON=/usr/local/bin/python UV_PYTHON_DOWNLOADS=never UV_LINK_MODE=copy\n" +
		buildEnv + "RUN python -m venv /opt/venv\nCOPY . .\n"
	if install != "" {
		df += installPackages(install, tools)
	}
	if extra != "" {
		df += "RUN pip install" + extra + "\n"
	}
	df += collect + "\nFROM base\nRUN useradd --create-home app\nCOPY --from=build /opt/venv /opt/venv\nCOPY --from=build --chown=app /app /app\nRUN chown app /app\nUSER app\n" +
		"ENV HOST=0.0.0.0 GRADIO_SERVER_NAME=0.0.0.0 PORT=" + p + "\nEXPOSE " + p + "\n"
	var warnings func(map[string]string) []string
	if name == "Django" {
		// gunicorn then believes the router about HTTPS. Without it Django refuses
		// every form, and its sitemaps link to http.
		df += "ENV FORWARDED_ALLOW_IPS=*\n"
		warnings = t.djangoWarnings
	}
	if name == "Gradio" {
		runs = "GRADIO_SERVER_PORT=$PORT " + runs
	}
	return &plan{name: name, detail: "Using Python " + version + " and " + tool + "; starting with: " + runs, ignore: commonIgnore, dockerfile: df + command(runs), placeholders: warnings}, nil
}

// module turns app/main.py into app.main.
func module(file string) string {
	name := strings.TrimSuffix(strings.TrimSuffix(file, ".py"), "/__init__")
	return strings.ReplaceAll(name, "/", ".")
}
