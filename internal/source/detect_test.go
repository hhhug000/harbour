package source

import (
	"bytes"
	"strings"
	"testing"
)

func files(pairs ...string) tree {
	content := map[string]string{}
	t := tree{names: map[string]bool{}, load: func(name string) []byte { return []byte(content[name]) }}
	for i := 0; i < len(pairs); i += 2 {
		content[pairs[i]], t.names[pairs[i]] = pairs[i+1], true
	}
	return t
}

func TestDetect(t *testing.T) {
	const express = `{"scripts":{"start":"node server.js"},"dependencies":{"express":"5"}}`
	for name, c := range map[string]struct {
		files   tree
		options Options
		want    string   // framework
		has     []string // parts of the Dockerfile; "!" for parts that must be missing
		folder  string
	}{
		"own Dockerfile wins":    {files: files("Dockerfile", "", "package.json", express), want: "Dockerfile"},
		"own Dockerfile by name": {files: files("deploy/prod.Dockerfile", "", "package.json", express), options: Options{Dockerfile: "deploy/prod.Dockerfile"}, want: "Dockerfile"},
		"express": {files: files("package.json", express, "server.js", "app.listen(process.env.PORT || 4000)"),
			want: "Express", has: []string{"node:24-slim", "npm install", `"npm run start"`, "EXPOSE 3000", "!npm run build", "!NUXT", "!ORIGIN"}},
		"fixed port":         {files: files("package.json", express, "server.js", "connect({port: 5432}); app.listen(4000)"), want: "Express", has: []string{"EXPOSE 4000"}},
		"port in a constant": {files: files("package.json", express, "server.js", "const PORT = 4100;\napp.listen(PORT)"), want: "Express", has: []string{"EXPOSE 4100"}},
		"no start script": {files: files("package.json", `{"main":"api.js"}`, "api.js", "require('http').createServer().listen(8081)"),
			want: "Node.js", has: []string{`"node api.js"`, "EXPOSE 8081"}},
		"only a dev script": {files: files("package.json", `{"scripts":{"start":"vite"},"devDependencies":{"vite":"7"}}`, "index.html", ""),
			want: "Vite", has: []string{". /build-env; vite build", "for d in dist;", "try_files $uri $uri.html $uri/ /index.html", "!npm run start"}},
		"vite with a server": {files: files("package.json", `{"scripts":{"build":"vite build","start":"node server.js"},"dependencies":{"vite":"7","express":"5"}}`),
			want: "Vite", has: []string{"npm run build", `"npm run start"`}},
		"next": {files: files("package.json", `{"scripts":{"build":"next build","start":"next start -p 3005"},"dependencies":{"next":"16"}}`, "pnpm-lock.yaml", "lockfileVersion: '9.0'"),
			want: "Next.js", has: []string{"pnpm@10\n", "pnpm run build", `"pnpm run start"`, "EXPOSE 3005"}},
		"next export": {files: files("package.json", `{"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`, "next.config.mjs", `export default { output: "export" }`),
			want: "Next.js", has: []string{"for d in out;", "nginx"}},
		"astro": {files: files("package.json", `{"scripts":{"build":"astro build && pagefind"},"dependencies":{"astro":"7"}}`),
			want: "Astro", has: []string{"s/astro build/astro build --site $HARBOUR_URL/' package.json && npm run build"}},
		"astro with its own address": {files: files("package.json", `{"scripts":{"build":"astro build --site https://a.b"},"dependencies":{"astro":"7"}}`),
			want: "Astro", has: []string{"!HARBOUR_URL"}},
		"vitepress in a folder": {files: files("package.json", `{"scripts":{"docs:build":"vitepress build docs"},"devDependencies":{"vitepress":"1"}}`, "docs/index.md", ""),
			want: "VitePress", has: []string{"npm run docs:build", "docs/.vitepress/dist"}},
		"old pnpm lockfile": {files: files("package.json", express, "pnpm-lock.yaml", "lockfileVersion: '6.0'"), want: "Express", has: []string{"pnpm@8\n"}},
		"named package manager": {files: files("package.json", `{"packageManager":"yarn@4.6.0+sha512.ab","engines":{"node":"^22"},"scripts":{"start":"node a.js"}}`),
			want: "Node.js", has: []string{"@yarnpkg/cli-dist@4.6.0\n", "node:22-slim"}},
		"hostile package manager": {files: files("package.json", `{"packageManager":"pnpm@9 && evil","scripts":{"start":"node a.js"}}`), want: "Node.js", has: []string{"!evil"}},
		"node range":              {files: files("package.json", `{"engines":{"node":">=18"},"scripts":{"start":"node a.js"}}`), want: "Node.js", has: []string{"node:24-slim"}},
		"sveltekit":               {files: files("package.json", `{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"2","vite":"7"}}`), want: "SvelteKit", has: []string{"GCP_BUILDPACKS", `export ORIGIN=\"${ORIGIN-$(`, `; node build"`}},
		"sveltekit as files":      {files: files("package.json", `{"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-static":"3"}}`), want: "SvelteKit", has: []string{"!ORIGIN"}},
		"nuxt": {files: files("package.json", `{"scripts":{"build":"nuxt build"},"dependencies":{"nuxt":"4"}}`, ".env", "# NUXT_SITE_URL=x\n"),
			want: "Nuxt", has: []string{`export NUXT_SITE_URL="${NUXT_SITE_URL-$HARBOUR_URL}"; npm run build`, `export NUXT_SITE_URL=\"${NUXT_SITE_URL-$HARBOUR_URL}\"; node .output`}},
		"nuxt with its own address":     {files: files("package.json", `{"dependencies":{"nuxt":"4"}}`, ".env", "NUXT_SITE_URL=https://a.b\n"), want: "Nuxt", has: []string{"!HARBOUR_URL"}},
		"nuxt with its own script":      {files: files("package.json", `{"scripts":{"build":"NUXT_PUBLIC_SITE_URL=https://a.b nuxt build"},"dependencies":{"nuxt":"4"}}`), want: "Nuxt", has: []string{"!HARBOUR_URL"}},
		"nuxt with its own environment": {files: files("package.json", `{"scripts":{"build":"nuxt build --dotenv .env.live"},"dependencies":{"nuxt":"4"}}`, ".env.live", "NUXT_SITE_URL=https://a.b"), want: "Nuxt", has: []string{"!HARBOUR_URL"}},
		"page with scripts":             {files: files("package.json", `{"main":"index.js"}`, "index.html", "", "index.js", "alert(1)"), want: "Static site"},
		"page":                          {files: files("public/index.html", ""), want: "Static site", has: []string{"COPY public /site", "=404"}},

		"fastapi": {files: files("requirements.txt", "fastapi==0.1\n", "app/main.py", "from fastapi import FastAPI\napi: FastAPI = FastAPI(title='x')", "app/__init__.py", ""),
			want: "FastAPI", has: []string{"python:3.13-slim", "pip install -r requirements.txt", "pip install uvicorn", "uvicorn app.main:api --host 0.0.0.0"}},
		"flask": {files: files("requirements.txt", "Flask>=3\ngunicorn\n", "app.py", "app = Flask(__name__)\napp.run(port=5000)"),
			want: "Flask", has: []string{"gunicorn 'app:app'", "!pip install gunicorn", "EXPOSE 8000", "!FORWARDED"}},
		"flask factory": {files: files("requirements.txt", "flask", "shop/__init__.py", "def create_app(config=None):\n    app = Flask(__name__)"), want: "Flask", has: []string{"gunicorn 'shop:create_app()'"}},
		"django with assets": {files: files("requirements.txt", "Django\nwhitenoise\npsycopg2\n# gunicorn\n", "manage.py", "", "shop/wsgi.py", "", "package.json", `{"scripts":{"build":"tailwind"}}`),
			want: "Django", has: []string{"gunicorn shop.wsgi:application", "collectstatic", "pip install gunicorn", "libpq-dev", "libpq5", "ENV FORWARDED_ALLOW_IPS=*\n"}},
		"streamlit":    {files: files("requirements.txt", "streamlit", "dashboard.py", "import streamlit as st"), want: "Streamlit", has: []string{"streamlit run dashboard.py"}},
		"plain script": {files: files("main.py", "HTTPServer(('', 8090), H)\nport = 8090"), want: "Python", has: []string{`"python main.py"`, "EXPOSE 8090", "!requirements"}},
		"uv":           {files: files("uv.lock", "", "pyproject.toml", "[project]\nrequires-python = \">=3.9,<3.12\"\n", "main.py", ""), want: "Python", has: []string{"uv sync", "python:3.11-slim"}},
		"poetry":       {files: files("pyproject.toml", "[tool.poetry.dependencies]\n[tool.poetry]\npython = \"^3.10\"\n", "main.py", ""), want: "Python", has: []string{"poetry install", "python:3.13-slim"}},
		"Procfile":     {files: files("requirements.txt", "flask", "Procfile", "worker: x\nweb: gunicorn shop:app -b 0.0.0.0:$PORT\n", "shop.py", ""), want: "Python", has: []string{"gunicorn shop:app -b"}},
		"start command": {files: files("package.json", express), options: Options{Start: `node "a b.js" && echo 'x'`}, want: "Express",
			has: []string{`CMD ["/bin/sh","-c","node \"a b.js\" && echo 'x'"]`}},
		"go":            {files: files("go.mod", "module x", "cmd/web/main.go", "package main\nhttp.ListenAndServe(\":9000\", nil)"), want: "Go", has: []string{"go build -o /out/app ./cmd/web", "EXPOSE 9000"}},
		"folder":        {files: files("README.md", "", "api/package.json", express, "docs/index.html", ""), want: "Express", folder: "api"},
		"chosen folder": {files: files("a/package.json", express, "b/index.html", ""), options: Options{Folder: "b"}, want: "Static site", folder: "b"},
	} {
		t.Run(name, func(t *testing.T) {
			p, info, err := detect(c.files, c.options)
			if err != nil || info.Framework != c.want || info.Folder != c.folder {
				t.Fatalf("got %+v, %v", info, err)
			}
			for _, part := range c.has {
				absent := strings.HasPrefix(part, "!")
				if strings.Contains(p.dockerfile, strings.TrimPrefix(part, "!")) == absent {
					t.Errorf("%q in:\n%s", part, p.dockerfile)
				}
			}
		})
	}

	for name, c := range map[string]struct {
		files   tree
		options Options
		want    string
	}{
		"nothing":            {files("README.md", ""), Options{}, "needs a Dockerfile"},
		"several":            {files("api/package.json", express, "web/index.html", ""), Options{}, "several projects: api, web"},
		"missing folder":     {files("index.html", ""), Options{Folder: "web"}, "nothing in the folder"},
		"missing Dockerfile": {files("index.html", ""), Options{Dockerfile: "x.Dockerfile"}, "no x.Dockerfile"},
		"bad package.json":   {files("package.json", "{"), Options{}, "cannot be read"},
	} {
		if _, _, err := detect(c.files, c.options); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExposed(t *testing.T) {
	for dockerfile, want := range map[string]int{
		"FROM a AS b\nEXPOSE 1000\nFROM c\nexpose 9229 8080/tcp\nEXPOSE 53/udp": 8080, "FROM a\nEXPOSE $PORT": 0, "": 0,
	} {
		if got := exposed(dockerfile); got != want {
			t.Errorf("%q: got %d", dockerfile, got)
		}
	}
}

// Only the project's folder is packed, and its own .dockerignore still counts.
func TestPackFolder(t *testing.T) {
	z := makeZip(t, entry{name: "README.md"}, entry{name: "web/index.html", body: "hi"}, entry{name: "web/.dockerignore", body: "secret.txt"})
	var out bytes.Buffer
	if _, err := PackZip(&out, z, z.Size(), Options{}, DefaultLimits); err != nil {
		t.Fatal(err)
	}
	got := untar(t, &out)
	if got["index.html"] != "hi" || got["README.md"] != "" || len(got) != 4 || !strings.HasPrefix(got["Dockerfile.dockerignore"], "secret.txt\n") {
		t.Fatal(got)
	}
}
