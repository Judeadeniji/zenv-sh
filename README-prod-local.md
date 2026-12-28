# Local Production-like Stack for zEnv

Run the full production stack locally with Docker Compose and Caddy HTTPS
on `*.zenv.localhost` domains. This is the same single compose file and
deployment path used in production; only the domains and secrets differ.

## Prerequisites

- Docker Engine with Compose v2

No host Go or pnpm needed: everything builds inside Docker.

## Setup

```sh
cp .env.prod.example .env
# Fill in POSTGRES_PASSWORD, REDIS_PASSWORD, BETTER_AUTH_SECRET
# (openssl rand -hex 32). Empty secrets fail closed on purpose.
make prod-up
```

`make prod-up` builds the images and starts Postgres, Redis, the
one-shot migration job, API, auth server, dashboard, and Caddy.
Migrations run automatically in the `migrate` service before the API
and auth server start; there is no manual migration step.

Trust the Caddy local CA once, so browsers accept the local HTTPS.
`caddy trust` inside the container cannot update your host or browser
trust store, so export the CA certificate and import it on the host:

```sh
docker compose -p zenv-prod --profile app cp \
  caddy:/data/caddy/pki/authorities/local/root.crt ./zenv-local-ca.crt
```

Then import `zenv-local-ca.crt` into your operating system trust store
and, for browsers with their own store (such as Firefox), into the
browser's certificate authorities as well. Delete the exported file
afterwards if you do not want it lying around; it is a public CA
certificate, not a private key.

## Check status

```sh
make prod-ps
make prod-logs
curl -k https://api.zenv.localhost/health
curl -k https://auth.zenv.localhost/api/health
```

## Accessing services

- Web: https://app.zenv.localhost
- Auth: https://auth.zenv.localhost
- API: https://api.zenv.localhost/v1

## Stopping

```sh
make prod-down    # stops the stack, keeps all volumes
make prod-reset   # destroys the stack AND its volumes (asks first)
```

## Real production

Copy `.env.example` instead, set real domains, a real `ACME_EMAIL`,
and strong secrets. For managed Postgres/Redis, set `DATABASE_URL` and
`REDIS_URL` in `.env` and run `make prod-up-external` so the bundled
datastores are not started.

Production uses the `zenv-prod` Compose project, isolated from the dev
stack (`zenv-dev`), so `make dev-down` cannot delete production volumes.
Pass `-p zenv-prod` for any direct `docker compose` command.
