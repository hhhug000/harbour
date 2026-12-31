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
| TanStack Start | `@tanstack/react-start` | with `nitro`: `node .output/server/index.mjs`; without: `srvx` | No |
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
| Gatsby | `gatsby` | `public` | No | No |
| Docusaurus | `@docusaurus/core` | `build` | No | No |
| VitePress | `vitepress` | `.vitepress/dist` or `docs/.vitepress/dist` | No | No |
| Eleventy | `@11ty/eleventy` | `_site` | No | No |
| Angular | `@angular/core` | `dist/*/browser` or `dist/*` | Yes | Yes |
| Create React App | `react-scripts` | `build` | Yes | No |
| Vue CLI | `@vue/cli-service` | `dist` | Yes | No |
| Vite (React, Vue, Svelte and others) | `vite` | `dist` | Yes | Yes |
| Parcel | `parcel` | `dist` | Yes | No |
| Other sites with a `build` script | none | `dist`, `build`, `out`, `public`, `_site` or the top folder | No | No |

Astro is built with `--site` set to the project's address, which replaces `site`
in its config, unless the build script already has `--site`. Other frameworks
can read the address from the `HARBOUR_URL` variable. Set that variable in the
project to use another address.

Astro with `@astrojs/node` runs as a server. So does any project here with a
start script that runs a server of its own.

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
