# Harbour

Self-hosted Docker deployments across several servers, behind one wildcard
Proxy Host in Nginx Proxy Manager (NPM).

- Deploy from a linked GitHub account, any git URL, or a ZIP file. No Dockerfile
  needed: Harbour recognises JavaScript, Python, Go and static projects.
- Each project starts as one copy. Harbour adds copies and raises limits while
  it is busy, undoes that when it is quiet, and moves copies off a dead server.
- Or go to a folder and run `harbour deploy`, with [the harbour command](docs/cli.md).
- Roll out copy by copy, or to a canary first. A new version gets traffic only
  once it is healthy; on failure Harbour stops or rolls every copy back.
- Follow each project's output live, from every server it runs on.
- See a picture of each project's front page, taken after every deployment.
- Sign in with any OpenID Connect or OAuth 2.0 provider.
- Change settings in the admin panel. They apply at once.

## Try it on your machine

```sh
scripts/local.sh up      # asks for your login provider the first time
scripts/local.sh down    # stop, keep the data
scripts/local.sh reset   # stop, delete the local data
```

This runs everything: control plane, router, registry and three agents acting
as three servers. Open http://harbour.localhost:8088. The first person to sign
in becomes administrator. A project with address `hello` appears at
http://hello.localhost:8088.

In your provider, register a confidential (web) client with the redirect URL
`http://harbour.localhost:8088/auth/callback/oidc`. A provider that runs on the
same machine works too, as long as it does not listen on 127.0.0.1 only.

## Install with Portainer

1. In NPM, create one Proxy Host for `*.apps.example.com` with your wildcard
   certificate and **Websockets Support** on. Forward it over `http` to
   `ROUTER_BIND_ADDR`, port `ROUTER_PORT`.
2. Create the stacks from [`stacks/`](stacks) with the values described in
   [`.env.example`](.env.example): `control-plane`, `router`, then `registry`
   (optional). These three share a host, because `control-plane` creates their
   network.
3. Open `https://harbour.apps.example.com` and sign in as the administrator.
4. Under **Admin, Servers**, add each server and start the `agent` stack on it
   with the token you are shown. Turn on **Builds images** for at least one.

Images are published to GHCR when a `v*.*.*` tag is pushed. New GHCR packages
are private: make them public or add GHCR as a registry in Portainer.

### GitHub

Create a GitHub App with:

- Callback URL `https://<dashboard>/auth/github/callback`
- Webhook URL `https://<dashboard>/webhooks/github`, with a secret
- Repository permission **Contents: read-only**, and the **Push** event

Then enter its details under **Admin, GitHub**. Each user links their own account under
**Account**. GitHub cannot reach a laptop, so pushes do not deploy by themselves
in a local test.

## Settings

The stack's environment variables are the starting values. Saving a page in the
admin panel replaces them for that page, and **Use the stack's values** goes
back. A few values have to stay in the stack, such as the master key, the
database password and the tokens; **Admin, Set in the stack** lists them.

If a saved setting locks you out, delete it and restart the control plane.
Pages are `general`, `login`, `rollout`, `builds`, `limits`, `scaling` and
`github`:

```sh
docker exec <harbour-control container> harbour reset-settings login
```

A project's owner chooses only whether it may run on multiple servers.
Administrators decide which servers run projects, and can pin a project to
certain servers or give it its own limits under **Admin, Project overrides**.

## How projects are built

Harbour uses the project's Dockerfile if it has one. Otherwise it looks at the
source and writes one for that build:

- **JavaScript**: Next.js, Nuxt, React Router, SvelteKit, Astro, Angular, Vite
  and others by their packages, else the `start` script or the main file. npm,
  pnpm, Yarn and Bun are chosen by lockfile. Sites that build to plain files are
  served by nginx.
- **Python**: Django, FastAPI, Flask, Starlette, Streamlit and Gradio, else
  `main.py` or similar. Installs from uv, Poetry, Pipenv, `requirements.txt` or
  `pyproject.toml`. Django migrations run each time a copy starts.
- **Go**: the main package at the top or the only one in `cmd`.
- **Static**: an `index.html` at the top or in `public`, `dist`, `build` or `_site`.

[Supported frameworks](docs/frameworks.md) has the full list.

A `web:` line in a `Procfile` replaces the start command. If the top folder holds
no project, Harbour looks in the folders below it. Apps should listen on `$PORT`
and on all addresses. Owners can enter the folder, start command, port, health
check path or Dockerfile themselves under **Advanced** or the project's settings.

The project's variables are available while it is built, along with `HARBOUR_URL`,
the project's own address. Astro, Nuxt and SvelteKit get it automatically for
sitemaps, feeds and links. For frameworks that only read it from a config file,
the deployment log points out lines that still have a placeholder address. See
[the site's own address](docs/frameworks.md#the-sites-own-address). Set
`HARBOUR_URL` yourself to use another address. Variables such as
`VITE_*` and `NEXT_PUBLIC_*` end up in the pages, so do not put secrets in them. A
Dockerfile of your own can read them with
`RUN --mount=type=secret,id=env . /run/secrets/env; ...`.

## Scaling

Agents report what every copy uses. When a project has been busy for a minute
(**Admin, Scaling** has all the numbers), Harbour makes one change at a time:

- Short of CPU: another copy, on a server without one if any has room, or else
  on the same server. At the most copies, a higher CPU limit. By default that is
  one copy per server, so it grows as you add servers.
- Short of memory: a higher memory limit, then another copy.
- Its owner allows only one server: always one copy, with higher limits.

With a single copy, a project is down from the moment its server fails until
the copy has started elsewhere, about two minutes by default. Set **Fewest
copies** to 2, for everything or for one project, to avoid that.

Control plane and agents must run the same version of Harbour.

## Old versions

Harbour deletes images nobody needs from the registry: it keeps the last five
successful versions of each project, and whatever is running. **Admin, Builds and
registry** sets how many, and says so if deleting does not work. A version whose
image is gone stays in the list, but cannot be run again. Deleting a project
deletes all its images.

The registry stack frees the disk space by itself, at most once a day and only
after ten minutes without a push. It restarts the registry for a few seconds to
do so. With a registry of your own, turn on deleting
(`REGISTRY_STORAGE_DELETE_ENABLED=true`) and run its garbage collection yourself.
Hosted registries such as GHCR do not allow this; use their own clean-up rules.

## Project logs

Project logs are read from the running containers and are not stored by
Harbour, so they go when a version is replaced.

## Project pictures

After each deployment, and once a day, a server that runs the project opens its
front page in a throwaway browser container and sends the picture to the control
plane. Only people who can see the project can see it. A project whose `/` is
not a web page gets a drawing instead.

The browser has no access to the server and is removed afterwards. Each server
downloads it once, about 240 MB. Turn pictures off under **Admin, General**.

## Security notes

- The agent mounts the Docker socket, which is equivalent to root on its server.
- Builds run in a privileged BuildKit container with CPU, memory, process and
  time limits. Build steps are sandboxed inside it, but only let people you
  trust deploy. They can also reach your network; block that with a firewall
  rule on the build server if it matters.
- Router-to-app traffic is plain HTTP, so servers need a private network.
- Back up `HARBOUR_MASTER_KEY` separately from the database.

## Development

```sh
scripts/test.sh          # everything, including real builds and rollouts
scripts/test.sh quick    # without the end-to-end tests
make images VERSION=dev
go run ./cmd/harbour-cli help   # the harbour command
```

Dashboard: `cd web && npm ci && npm run dev`, with the control plane on port 8080.
