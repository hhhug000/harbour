# Supported frameworks

Harbour detects these from the source and runs them without a Dockerfile. A
project with its own Dockerfile always uses that instead, so anything that runs
in a container can be deployed.

**Tested** means a real project was built, started and answered a request. The
others have detection rules but have not been tried with a real project yet.

## JavaScript and TypeScript

Detected by the packages in `package.json`. If several match, the first in these
tables wins.

### Servers

| Framework | Package | Default start command | Tested |
| --- | --- | --- | --- |
| Next.js | `next` | `next start` | Yes |
| Nuxt | `nuxt` | `node .output/server/index.mjs` | Yes |
| React Router | `@react-router/dev` | `react-router-serve ./build/server/index.js` | Yes |
| Remix | `@remix-run/dev` | `remix-serve ./build/server/index.js` | No |
| SvelteKit | `@sveltejs/kit` | `node build` | Yes |
| SolidStart | `@solidjs/start` | `node .output/server/index.mjs` | No |
| TanStack Start | `@tanstack/react-start` | with `nitro`: `node .output/server/index.mjs`; without: `srvx` | Without `nitro` |
| NestJS | `@nestjs/core` | `node dist/main` | Yes |
| Express | `express` | main file | Yes |
| Fastify | `fastify` | main file | Yes |
| Hono | `hono` | main file | Yes |
| Koa | `koa` | main file | No |
| Other Node.js or Bun apps | none | main file | Yes |

A `start:prod`, `start:production` or `start` script replaces the default, unless
it only starts a development server. The main file is `main` in `package.json`,
or else `server`, `index`, `app` or `main` at the top or in `src`.

Some of these are served as plain files instead: Next.js with
`output: "export"`, React Router with `ssr: false`, and SvelteKit with
`@sveltejs/adapter-static`.

### Sites built to plain files

These are built and then served by nginx. With "Yes" under single page, every
unknown address answers with `index.html`, so routing in the browser works.

| Framework | Package | Output folder | Single page | Tested |
| --- | --- | --- | --- | --- |
| Astro | `astro` | `dist` | No | Yes |
| Gatsby | `gatsby` | `public` | No | Yes |
| Docusaurus | `@docusaurus/core` | `build` | No | Yes |
| VitePress | `vitepress` | `.vitepress/dist` or `docs/.vitepress/dist` | No | Yes |
| Eleventy | `@11ty/eleventy` | `_site` | No | Yes |
| Angular | `@angular/core` | `dist/*/browser` or `dist/*` | Yes | Yes |
| Create React App | `react-scripts` | `build` | Yes | No |
| Vue CLI | `@vue/cli-service` | `dist` | Yes | No |
| Vite (React, Vue, Svelte and others) | `vite` | `dist` | Yes | Yes |
| Parcel | `parcel` | `dist` | Yes | No |
| Other sites with a `build` script | none | `dist`, `build`, `out`, `public`, `_site` or the top folder | No | No |

Astro with `@astrojs/node` runs as a server. So does any project here with a
start script that runs a server of its own.

### The site's own address

Sitemaps, RSS feeds, canonical links and social previews need the site's public
address. Every project gets it in `HARBOUR_URL`, while it is built and while it
runs.

- **Automatic**: Harbour passes the address on. Nothing to do.
- **Config change**: the framework only reads the address from the project's own
  files, which Harbour never changes. Use `process.env.HARBOUR_URL` there. If a
  file still has a placeholder, such as `example.com` or `localhost`, the
  deployment log shows the line and what to write instead.
- **No setting**: the framework has no place for the address. Code can read
  `HARBOUR_URL`.

**Address tested** means a project with a sitemap or feed (for Vite, a canonical
link) was built, and its output had the live address and no placeholder.

| Framework | Site address | How | Address tested |
| --- | --- | --- | --- |
| Astro | Automatic | `--site`, which replaces `site` in the config | Yes |
| Nuxt | Automatic | `NUXT_SITE_URL`, which the Nuxt SEO and sitemap modules read and which replaces `site.url` | Yes |
| SvelteKit as a server | Automatic | `ORIGIN` | Yes, versions 2 and 3 |
| SvelteKit, prerendered pages | Config change | `paths.origin`, or `prerender.origin` in version 2 | Yes, version 3 |
| Next.js | Config change | `metadataBase` in the layout, `app/sitemap`, `app/robots` or `next-sitemap.config.js` | Yes |
| TanStack Start | Config change | `sitemap.host` in `vite.config` | Yes |
| Docusaurus | Config change | `url` in `docusaurus.config.js` | Yes |
| Gatsby | Config change | `siteMetadata.siteUrl` in `gatsby-config.js` | Yes, with an RSS feed |
| VitePress | Config change | `sitemap.hostname` in `.vitepress/config` | Yes |
| Eleventy | Config change | the feed plugin's `metadata.base`, or `_data/metadata.js` | Yes |
| Vite | Config change | tags in `index.html` | Yes |
| Angular, Create React App, Vue CLI, Parcel | Config change | tags in `index.html` | No |
| React Router, Remix, SolidStart | No setting | code in the sitemap or feed route | No |
| NestJS, Express, Fastify, Hono, Koa, other Node.js apps | No setting | the app's own code | No |
| Django | Automatic, if `ALLOWED_HOSTS` allows it | the address of each request; see below | Yes |
| Other Python apps, Go | No setting | the app's own code | No |

Django takes the address from each request:

- Harbour sets `FORWARDED_ALLOW_IPS=*`, so gunicorn believes the router when it
  says a visit uses HTTPS. Without that, Django refuses forms with error 403 and
  sitemaps link to `http`. `CSRF_TRUSTED_ORIGINS` is then only needed for forms on
  other sites. Keep the app's port reachable by Harbour's servers only, or set
  the variable yourself to the addresses to trust.
- `ALLOWED_HOSTS` must have the project's address, or every page answers with
  error 400. The deployment log shows the line to change if it is a plain list
  without the address.
- The sites framework keeps its address in the database and starts with
  `example.com`. The deployment log says so; change it under Sites in Django's
  admin. Harbour never changes the database.

What the project sets itself always wins: `HARBOUR_URL`, `NUXT_SITE_URL`,
`NUXT_PUBLIC_SITE_URL` or `ORIGIN` as a variable, `NUXT_SITE_URL` in `.env`, and
`--site` in an Astro build script. Projects with their own Dockerfile are built
as they are, and get `HARBOUR_URL` only.

### Package managers and versions

| Package manager | Chosen by |
| --- | --- |
| pnpm | `pnpm-lock.yaml` |
| Yarn 1 and later | `yarn.lock` |
| Bun | `bun.lock` or `bun.lockb` |
| npm | anything else |

`packageManager` in `package.json` comes before the lockfile. The Node.js version
is read from `.nvmrc`, `.node-version` or `engines.node`, and is 24 otherwise.

## Python

| Framework | Detected by | Runs with | Tested |
| --- | --- | --- | --- |
| Django | `manage.py` and a `wsgi.py` | gunicorn, after `migrate` | Yes |
| Streamlit | the `streamlit` package | `streamlit run` | Yes |
| FastAPI | `app = FastAPI(...)` | uvicorn | Yes |
| Starlette | `app = Starlette(...)` | uvicorn | Yes |
| Litestar | `app = Litestar(...)` | uvicorn | No |
| Quart | `app = Quart(...)` | uvicorn | No |
| Flask | `app = Flask(...)`, or `create_app()` or `make_app()` | gunicorn | Yes |
| Gradio | the `gradio` package | `python` | No |
| Other Python apps | `main.py`, `app.py`, `server.py` or similar | `python` | Yes |

The variable can have any name. gunicorn and uvicorn are installed if the project
does not list them. Django's `collectstatic` runs during the build if the project
uses `whitenoise`.

Packages are installed from the first of these that exists: `uv.lock`,
`poetry.lock`, `Pipfile`, `requirements.txt`, `pyproject.toml`, `setup.py`.

The Python version is read from `.python-version`, `runtime.txt`,
`pyproject.toml` or `Pipfile`, and is 3.13 otherwise.

## Go

Any project with a `go.mod`, whichever web framework it uses. The main package
must be in the top folder or be the only one in `cmd`. Tested.

## Plain HTML

A folder with an `index.html` at the top or in `public`, `dist`, `build` or
`_site` is served by nginx. Tested.

## Anything else

PHP, Ruby, Java, Rust, .NET, Deno and other languages need a Dockerfile.

If Harbour picks the wrong thing, set the folder, start command, port or
Dockerfile under **Advanced** or in the project's settings. A `web:` line in a
`Procfile` also sets the start command. Apps should listen on `$PORT` and on all
addresses, not only on `127.0.0.1`.
