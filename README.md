# Harbour

Self-hosted Docker deployments across several servers, behind one wildcard
Proxy Host in Nginx Proxy Manager (NPM).

- Deploy from a linked GitHub account, any git URL, or a ZIP file. A source
  without a Dockerfile but with an `index.html` is served as a static site.
- Roll out server by server, or to a canary first. A new version gets traffic
  only once it is healthy; on failure Harbour stops or rolls every server back.
- Follow each project's output live, from every server it runs on.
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
Pages are `general`, `login`, `rollout`, `builds`, `limits` and `github`:

```sh
docker exec <harbour-control container> harbour reset-settings login
```

A project's owner chooses only whether it may run on multiple servers.
Administrators decide which servers run projects, and can pin a project to
certain servers or give it its own limits under **Admin, Project overrides**.

Project logs are read from the running containers and are not stored by
Harbour, so they go when a version is replaced.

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
```

Dashboard: `cd web && npm ci && npm run dev`, with the control plane on port 8080.
