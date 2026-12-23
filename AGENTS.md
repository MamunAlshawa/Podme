# PodmeCli — agent notes

## Mission

PodmeCli is a single-user, single-Linux-host self-hosting manager built on
rootless podman, user systemd/Quadlet units and Caddy. The goal is zero-config,
single-click app installs through a self-contained CLI and bundled web UI, with
apps coming only from the official generated store.

- Keep setup and installs zero-config: create needed host folders, generate
  secrets, provision per-app database access and finish first-run wizards
  automatically.
- Keep the architecture small and maintainable: behavior-preserving cleanup,
  clear file ownership, and no unnecessary abstractions or bloat.
- Use one shared service per supported engine (`mariadb`, `postgres`, `mongo`,
  `redis`, `valkey`, `meilisearch`); never a service container per app and never
  a separate MySQL service. Do not wire apps whose external database is optional
  and defaults to SQLite, or embedded-SQLite-only apps.
- Follow the official upstream compose file by default: include every service it
  runs by default, and use a shared service when the dependency is reusable.
  Internal helper containers (for example `immich-machine-learning`) stay hidden
  under the main app and never become separate store apps or duplicate entries.
- Stay rootless podman + user systemd/Quadlet + Caddy: never require root, and
  users never run `podman`, `systemctl` or `podlet` by hand.
- The store is generated from `upstreams/catalog.yaml`; never hand-edit
  generated store files.
- Releases are immutable: bump `VERSION` in the justfile instead of moving a
  tag. Do not push or merge work without an explicit request.
- Do new or experimental work on an experimental branch and review it before
  merging to `main`.

## Working agreement

- Write repository docs and replies in English; keep replies concise.
- Do not add test files (`*_test.go`) or test runners. Verify with builds,
  `go vet`, linters, store drift checks and manual/VM runs.
- Never commit secrets; keep exposed credentials out of the repo and rotate
  them if leaked.
- The website has no screenshots, supports English, Turkish and Arabic, and
  preserves existing GitHub links and wording.
- Update the Starlight docs in the separate `MamunAlshawa/podme-website`
  repository (`src/content/docs/docs`) when user-facing behavior or a command
  flow changes; keep `README.md` as the short GitHub entry point.

## Verify changes

- `just build` (dev binary, stamps `VERSION` from the justfile) and `just vet`.
  `just` with no target runs `fmt vet tidy build`. `just check` additionally
  fails on unformatted Go and on store drift; it expects the store clone at
  `../PodmeStore` and takes `STORE=<path>` otherwise.
- Do not add test files (`*_test.go`) or test runners to this project. Keep
  verification to builds, linters, store drift checks and manual/host runs.
- `just build` is Go-only and has no UI until `just ui` runs. `just ui` rebuilds
  the Nuxt SPA into `internal/web/dist`; `just build-ui` does both. `build-prod`
  depends on `ui`, so releases need Bun. Only `internal/web/dist/.gitkeep` is
  committed, which keeps `go build` working without Bun; without a UI build,
  every page returns 404 "ui is not built". The embed reads `internal/web/dist`
  only. `just ui` runs
  `bun install --frozen-lockfile`, so after changing `web/package.json` run
  `bun install` in `web/` and commit `bun.lock`.
- Dependencies: the YAML import is `go.yaml.in/yaml/v4` (`gopkg.in/yaml.v3` is
  frozen and deprecated). Check Go dependencies with
  `go list -m -u all` and `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`,
  and the JS ones with `bun outdated`, `bun update` and `bun audit` in `web/`
  and the separate `MamunAlshawa/podme-website` repository; the remaining audit
  findings are build-only (`tar` under nitropack, `css-what`/`domutils` under
  svgo) and need a major bump upstream.
  `caddyImage` is pinned to one release like the store apps; bump it with a
  release after checking the tag on Docker Hub.
- `just lint` needs a `golangci-lint` built with this repo's Go version
  (Go 1.27.0+); a binary built for an older Go fails with
  `export data version ... greater than maximum supported` errors.
- UI bugs that depend on layout cannot be judged from the bundle. Playwright's
  headless Chromium is cached in `~/.cache/ms-playwright`; in a scratch dir run
  `bun add playwright` and screenshot/measure the served page. This caught a
  percentage-padding bug that no amount of grepping would have shown.
- `.github/workflows/release.yml` runs only on pushed `v*` tags. It validates
  the tag matches `VERSION`, runs `just package` with pinned Go/Bun/just, checks
  the checksum and binary version, then creates/publishes a normal GitHub
  release with `podme-linux-amd64.zip` and `.sha256`. Do not upload local
  `dist/` assets or overwrite existing release assets; bump `VERSION` and tag a
  new commit instead. The workflow builds in a read-only job and publishes in
  a separate `contents: write` job.
- `just package` builds the release asset `dist/podme-linux-amd64.zip` with
  `CGO_ENABLED=0`; keeps the binary static because the build host's glibc is
  newer than AlmaLinux 10's. `install.sh` and `podmecli upgrade` read
  `/releases/latest`, so install.sh must stay at the repo root and every
  release must be tagged `v<VERSION>` and published as a normal (not
  prerelease) release; GitHub's latest endpoint ignores prereleases.
- `podmecli upgrade` replaces the running executable, so the installer puts it
  in `~/.local/bin` (user-writable). Do not move it to `/usr/local/bin` without
  changing the update path; updating there needs root. It restarts an active
  `podmecli-serve.service` and waits for `/api/health` to report the new
  version; the web upgrade flushes its response, restarts the active service,
  and the UI polls health until the new version then reloads. A missing or
  inactive serve unit is skipped without a restart instruction.
- There is no CI test suite or `LICENSE` file yet; the only workflow builds
  releases from tags.

## Architecture

- Apps can set `NoRoute` in `podme-app.json` for services without a web UI
  (databases): no host port is published and no Caddy site is written. A shared
  service is its own store app whose pod joins the dedicated `podme` Podman
  network (`podme.network`, `NetworkName=podme`) with its app name as a DNS
  alias. Store apps with `Requires` join the same network, so they reach a
  service at `<service>:<container port>`; host-network apps cannot join it and
  cannot require shared services.
- The store catalogue is generated: `upstreams/catalog.yaml` plus
  `podmecli store gen` (`internal/storegen`) produce each app's compose,
  `podme-app.json` (with its `Env` and optional `EnvFields`), and icon. Most
  images are pinned linuxserver.io tags on `lscr.io`; apps may instead set an
  explicit registry-qualified `image:` and `upstream:` with an exact pinned tag
  (never `latest`). `--check` is the CI form; `--image` appends one LinuxServer
  entry on the next free port from 9300. Refuse targets without `.git`: the
  cache clone is wiped by `update`.
- `internal/logging` writes human-readable text to stderr and rotated JSON Lines
  to `~/.cache/podme/logs/podme.log` (mode 0600, 5 MiB, `.1`–`.3` backups;
  `PODME_LOG_FILE` override). Console level follows `cmd.logLevelName` and `-v`;
  the file always records debug with command, version, pid and source location.
  Every command logs start, completion and failure; `podmecli report` bundles
  version, config summary, installed app names and recent redacted log lines
  for GitHub issues. Logs never include request bodies, cookies, headers or
  app secrets; report output redacts saved secret-like env values and the auth
  secret before printing.
- `cmd/` is all cobra wiring, split by command group (apps, config, backup,
  setup, system, store); `commands.go` only registers flags and subcommands.
  It prints user-facing output; `internal/store/` holds all logic and does all
  logging.
- The module path stays `github.com/MamunAlshawa/PodmeCli` even though the GitHub
  repo is `Podme`; the justfile ldflags and every import depend on it.
- `internal/web/` is the HTTP layer: `serve` starts Echo v5, `api.go` maps
  `/api/*` to `store` calls, `ui.go` serves the embedded Nuxt SPA with an SPA
  fallback. Handlers are `func(c *echo.Context) error` (Echo v5, not v4).
  `/api/apps/:app/icon` streams the store's `icon.png`; only PNG is served
  (validated by signature, `X-Content-Type-Options: nosniff`), so store content
  cannot run script on the UI origin. A store app without one returns 404 and
  the UI falls back to a generic icon.
  Web sources are in `web/` (Nuxt 4, `ssr: false`, `app/` directory layout).
- The UI uses Nuxt UI and must work offline. Icons come from the bundled
  `@iconify-json/lucide` collection via `icon.clientBundle.scan`; keep
  `fallbackToApi: false` and use static icon names (`i-lucide-*`) so the scanner
  finds them. A dynamic icon name renders nothing instead of hitting the network.
- Color mode follows the OS on the first visit (`preference: 'system'`); the
  header theme toggle sets an explicit light/dark preference that
  `@nuxtjs/color-mode` stores in localStorage. Style new UI with Nuxt UI
  semantic classes, or with `dark:` variants when a raw color is needed
  (`AppIcon.vue` is the example).
- `AppNotes` is kept in `podme-app.json` metadata and rendered with `marked` +
  `DOMPurify` in the app install detail and credentials modal. The install
  detail always opens so the host-folder slots for declared mounts can be
  filled. Icons render through `AppIcon.vue`, which falls back to
  `i-lucide-package` when an app has no `icon.png`.
- Public `store` functions wrap errors with `appErr`, so messages are lowercase
  fragments, e.g. `ghost: is not installed (run 'podmecli install ghost')`.
  New errors follow that style: no capital, no trailing punctuation, wrapped
  with `fmt.Errorf("context: %w", err)`. A missing app returns
  `notInstalled(app)`; the web API maps it to 404, a `CmdError` to 502 with
  only `CmdError.Brief()` in the body, and any other `AppError` to 400.
- Unit names cannot be derived from the app name: `podlet` falls back to a
  service's `container_name`. The generated quadlet names are recorded in
  `~/.cache/podme/<app>/quadlets`, and `status`/`start`/`stop`/`uninstall` act
  on that record. Keep it in sync when changing install. Reinstall deletes units
  that were in the old record but are not regenerated, so a store update that
  renames or drops a service cannot leave a live stale unit.
- `store.InstallApp(ctx, app, InstallOptions{Domain, Mounts, Env})` is the one
  install entry point for the CLI and the API. It prepares the saved config
  under the lock, ensures any required stack service, renders the compose and
  pulls every image outside the lock, then registers (cache compose, route,
  units, record) under the lock again and starts the app. `start` only runs
  systemctl, so start works offline and never waits on the registry. A failed
  start leaves the app installed and reports the failure.
- Host folders are declared per app in the store manifest (`mounts:`) and its
  generated `podme-app.json` (`Mounts`), saved in `config/apps/<app>.json`, and
  injected into the cache compose on every install with `:z` (SELinux). Required
  slots without a path are auto-created under `~/Podme/<app>/<slug>`; uninstall
  never removes the host path.
- Env tokens in `podme-app.json` (`Env`) are resolved at install:
  `@generate:*` secrets, `@domain`/`@url` (and `@url/<path>` for a path suffix),
  and `@stack:<service>.*` values. The latter makes install ensure the shared
  service app is running and provision the app's own database/user/password (or
  Redis/Valkey ACL user) through the matching provisioner. Resolved values and
  `--env` overrides live in `config/apps/<app>.json`; the UI credentials dialog
  reads them through `/api/apps/:app/env`. `@domain` and `@url` are derived from
  the configuration at every install and never saved.
- Optional user-editable env variables are declared in the manifest as
  `envFields:` and rendered into `podme-app.json` (`EnvFields`). Only plain
  defaults may be exposed there; generated, derived, stack, required and
  internal values are never editable. Apps with `customEnv: true` also accept
  plain custom keys that are not in the manifest `Env` map; managed keys
  (manifest `Env` values, including stack/generated/derived values, `PUID`,
  `PGID`, `TZ`) and `__`-prefixed keys are rejected, and values must be
  single-line. Custom values are saved in `config/apps/<app>.json` and
  `injectEnv` merges them into every service in the rendered compose. The web
  install and Options modals let users add, change and remove custom rows;
  declared fields can be edited/reset. The CLI uses `install --env KEY=value`,
  `config set-env <app> --env KEY=value` to add/change, and
  `config remove-env <app> KEY...` to remove custom keys or reset declared
  fields. Updating editable env re-renders and restarts an installed app
  without pulling images.
- Sub-services of an app (such as `immich-machine-learning` or
  `karakeep-chrome`) are internal compose services declared in the manifest's
  `helpers:` list (pinned image/tag, optional `command`, `init`, and
  `volumePaths`) and rendered under the main app entry; they are never separate
  store apps in the CLI or UI, have no route or published port, and the store
  must not carry duplicate app entries.
- Installing `mariadb`, or provisioning any app in it, drops the image's
  remote `root@%` account. Its port is reachable from every container on the
  host, and Podme only uses the socket-authenticated root inside the container
  (`podman exec mariadb mariadb -uroot`). The image creates the account once,
  when it first initialises its volume, so dropping it sticks.
- `internal/envtoken` defines the tokens; `storegen` rejects an unknown one at
  generation time. `internal/dbservice` is the one spec for shared service
  names, allowed service images and the rejected shared service images/data
  paths, used by both `internal/storegen/validate.go` and `internal/store`.
  `internal/store/stack.go` holds the `stackServices` registry
  (`port`, `dsn`, `creds`, `ready`, `provision`, `harden`); provisioners live in
  `stack_mariadb.go`, `stack_postgres.go`, `stack_mongo.go`, `stack_redis.go`
  (Redis and Valkey) and `stack_meilisearch.go`. A new shared service is a
  `dbservice` entry, a registry entry plus a `NoRoute` store app.
- Shared service apps are exactly one each of `mariadb`, `postgres`, `mongo`,
  `redis`, `valkey` and `meilisearch`, never a service container per app. MySQL
  is not a shared service: everything needing MySQL/MySQL protocol uses MariaDB.
  `storegen` requires exactly one `noRoute: true` app for each shared service,
  checks its image matches the service, rejects `@stack:` tokens for other
  services, and rejects any non-shared app using a shared service image
  (`mariadb`, `mysql`, `postgres`, `mongo`, `redis`, `valkey`, `meilisearch`) or
  a shared data volume (`/var/lib/mysql`, `/var/lib/mariadb`,
  `/var/lib/postgresql`, `/var/lib/redis`, `/var/lib/valkey`, `/data/db`,
  `/meili_data`). The shared apps use pinned official images where LinuxServer
  has none; `App.Command` renders compose `command:` (Redis/Valkey seed the
  default user password hash in an ACL file on `/data`, write a 0600 config
  pointing at it and exec the server so secrets are not in argv), and
  `imageRef` accepts registry-qualified names such as
  `docker.io/library/postgres`. `provisionRedis` creates each app's ACL user and
  runs `ACL SAVE`, so Redis/Valkey users survive restarts. Database apps get
  their own `podme_<app>` database/user/password (or per-app Redis ACL user)
  inside the one service. Meilisearch keeps one generated master key on its service config
  and shares it with authorized apps through `@stack:meilisearch.password`;
  there are no per-app Meilisearch accounts. `uninstall --all` matches only
  `podme-<app>` volumes, never a shared service volume.
- `lockStackService` uses a separate `~/.config/podme/.stack-<name>.lock`
  around the first install of each shared service, so concurrent app installs
  still create one instance per engine. `ensureService` calls the unexported
  `installApp` while holding that lock; direct `InstallApp` of a service takes
  it first.
- Shared service pods register their app name as a DNS alias on the `podme`
  network; app pods with `Requires` join it without publishing host ports. The
  stack provisioners run against the containers directly (`podman exec`), and
  Meilisearch's readiness probe runs inside its container so no shared service
  needs a host port. Firewalld still drops the legacy shared ports as defense
  in depth for older installs.
- The stack provisioners are split by engine: `stack_mariadb.go` (root via
  local socket; remote `root@%` dropped), `stack_postgres.go` (`psql` over
  container TCP with the saved `POSTGRES_PASSWORD`; role/database per app, plus
  `postgresExtensions` installed/upgraded as the postgres superuser in the app
  database before start, so extensions needing superuser (`vector`,
  `earthdistance`, ...) work while the app keeps its restricted role),
  `stack_mongo.go` (`mongosh` as `root` in `admin`; per-app user with dbOwner
  roles on the app db plus `_stat`/`_audit`/`_restore`, `authSource=admin`),
  `stack_redis.go` (`redis-cli`/`valkey-cli` with `REDISCLI_AUTH`; per-app ACL
  user with `~* &* +@all` because Redis 8 needs script/channel access), and
  `stack_meilisearch.go` (in-container health check plus the shared master key).
  Valkey's in-network port is 6379 (its store metadata port remains 6380 as an
  app port identifier). Official images are
  `docker.io/pgvector/pgvector:0.8.7-pg18`,
  `docker.io/library/mongo:8.0.40-noble`,
  `docker.io/library/redis:8.8.6-alpine`, `docker.io/valkey/valkey:9.2.2-alpine`,
  `docker.io/getmeili/meilisearch:v1.55.0`; MariaDB keeps the pinned
  LinuxServer image. Linkwarden is pinned `ghcr.io/linkwarden/linkwarden:v2.18.0`
  with official `AUTH_URL`/`AUTH_SECRET`, shared Postgres and shared Meilisearch.
  Immich uses `ghcr.io/immich-app/immich-server:v4.0.1` with the hidden
  `immich-machine-learning` helper, shared Postgres (pgvector extensions
  provisioned as superuser) and shared Valkey, talking to the ML helper over
  `127.0.0.1:3003`; Karakeep uses `ghcr.io/karakeep-app/karakeep:0.36.0` with
  the hidden `karakeep-chrome` helper and shared Meilisearch, talking to Chrome
  over `127.0.0.1:9222` and keeping its SQLite data in a Podme volume.
- First-run setup that a web wizard would otherwise ask for lives in
  `internal/store/bootstrap.go` (`appBootstraps`), with per-app hooks in
  `bootstrap_nextcloud.go`, `bootstrap_projectsend.go` and
  `bootstrap_mastodon.go`. A hook runs after `startApp`,
  must be idempotent, and reads the app's saved env. `nextcloud` runs a PHP
  stdin wrapper that invokes `occ maintenance:install` with env-backed args
  and sets `trusted_domains`, `overwriteprotocol`, `overwrite.cli.url`;
  `projectsend` pipes the installer PHP script on stdin, writes
  `sys.config.php` and runs its installer queries with generated admin/MariaDB
  credentials; `mastodon` patches the bundled nginx `X-Forwarded-Proto` header
  to `$http_x_forwarded_proto` and reloads nginx
  (`s6-svc -h /run/service/svc-nginx`) so Rails `force_ssl` sees HTTPS behind
  Caddy. Planka, NetBox, your_spotify,
  Manyfold and Unifi finish their DB setup from env/migrations on start.
- Do not wire apps whose external DB is optional (SQLite default) or
  embedded-only to a shared database; a mandatory shared search/cache service
  still follows the official compose. The required-service wiring follows it:
  projectsend→mariadb, planka→postgres, mastodon→postgres+redis,
  netbox→postgres+redis, unifi-network-application→mongo, your-spotify→mongo,
  manyfold→valkey (its mandatory Redis/Valkey; DB remains SQLite),
  linkwarden→postgres+meilisearch (its official compose includes Meilisearch),
  immich→postgres+valkey (with the ML helper and `postgresExtensions`),
  karakeep→meilisearch (its official compose includes Meilisearch; DB remains
  SQLite, with the Chrome helper), plus existing
  bookstack/hedgedoc/kimai/lychee/nextcloud→mariadb. `phpmyadmin`
  is the web admin client wired to shared `mariadb`
  (`PMA_HOST`/`PMA_PORT` from the stack, login with its
  `DB_USERNAME`/`DB_PASSWORD` or another app's from the credentials dialog);
  MariaDB root stays socket-only.
- `podme-app.json` carries the app's `Env` map, generated from manifest defaults
  (`PUID`, `PGID`, `TZ`) plus `env:` entries. `install` resolves only `${VAR}`
  placeholders present in the compose file besides `${DOMAIN}`; missing keys or
  unresolved placeholders abort. The configured `Timezone` overrides the `TZ`
  value at install time without changing the generated metadata, so
  `store gen --check` stays clean. Generated apps have no `.env` files.
- A compose file with `network_mode: host` is installed as plain containers
  (one unit per service, no pod). Everything else becomes one `<app>.pod`.
  `jellyfin` and `rustdesk` are the host-network apps. Host-network apps cannot
  join the shared Podman network and are rejected if they require a shared
  service.
- Store apps are pods: every service shares one network namespace, so compose
  service names do not resolve. A service talking to a sibling must use
  `127.0.0.1` — ghost shipped `database__connection__host: db` and died with
  `ENOTFOUND db` behind a 503.
- Every store `podme-app.json` needs a `Port`, the host port Caddy proxies to.
  Two apps publishing the same host port cannot run together (ghost 8080,
  nextcloud 8081). `install` does not check collisions, so the clash only shows
  when the second app starts.
- Images in store composes must be registry-qualified (`docker.io/library/...`).
  podman enforces short-name resolution and cannot prompt without a TTY, so a
  bare `mysql:8.0` aborts `podmecli start`.
- The reverse proxy is the `podme-caddy` quadlet container with host
  networking, on ports 1212/1213, bound to `"Bind"` in `config.json`
  (`127.0.0.1` default, `0.0.0.0` for direct network access via
  `podmecli config set-bind`). Per-app routes in
  `~/.config/podme/caddy/conf.d/<app>.caddy` are generated; never edit by hand.
- `"TLS"` (`config set-tls`) is `internal` (default) or `acme`; unset or a stale
  `off` value reads as `internal`. Sites are always addressed by the bare host,
  so Caddy adds the https redirect; `internal` adds `tls internal`. `setup`
  (`InstallCaddy`) rewrites the Caddyfile, restarts the proxy (the compose file
  may have new mounts) and calls `regenerateRoutes`, so a mode or bind change
  reaches installed apps too. The UI site also carries `uiHeaders` (CSP,
  `X-Frame-Options`); app sites deliberately do not. `acme` needs public DNS
  plus 80/443 at the proxy; `internal` needs each client to trust
  `podmecli tls ca`, which copies Caddy's root CA out of
  `/data/caddy/pki/authorities/local/root.crt`.
- `"Scheme"` (`config set-scheme`) overrides the advertised scheme for a
  deployment that re-terminates TLS in front; empty means https.
- Generated sites preserve `Host` and `X-Forwarded-Host`, replace
  `X-Forwarded-For`/`X-Real-IP` with `127.0.0.1`, drop `Forwarded`, and strip
  `Server`/`X-Powered-By`/`Alt-Svc` from responses. Keep that policy when
  touching the site template.
- Caddy's admin API is a unix socket at `run/caddy/admin.sock` inside the
  `~/.config/podme/caddy/run` mount, not loopback TCP: Caddy shares the host
  netns, so `:2019` would let any local user reconfigure the proxy. `reloadCaddy`
  passes `--address unix//run/caddy/admin.sock`; keep the two in sync.
- Quadlet units cannot be `systemctl enable`d. Every `podlet compose` call
  passes `--install`, so the generated units carry `[Install]
  WantedBy=default.target` and the Quadlet generator wires them into boot
  itself; do not add manual wants symlinks. User units still need
  `loginctl enable-linger` when nobody logs in.

## Paths

- config: `~/.config/podme` (`config.json` with `Domain`, `Bind`, `Scheme`,
  `TLS`, `Email`, `ACMEStaging`, `Timezone`; `auth.json`; `apps/<app>.json` host
  folders; `caddy/`, `.lock`)
- cache/store: `os.UserCacheDir()/podme` (Linux `~/.cache/podme`); the clone is
  `PodmeOfficialRepository`; logs are under `logs/podme.log` (+ `.1`–`.3`).
- systemd user units: `~/.config/containers/systemd`, derived from the config
  root — not a separate setting
- podman volumes: prefix `podme-`

## Commands and tools

- First run order matters: `setup` (proxy, domain, timezone) → `update` (fetch
  store) → `install <app>`. `update` and `install` refuse to run until a
  timezone is stored, and the web UI forces `/welcome` on the next visit when
  one is missing. `podmecli config set-password` chooses the UI password before
  serving (the installer and `serve` prompt for it when unset); passwords are
  entered without echo on `/dev/tty`, never in flags or env vars.
- Shell out through `store.run` / `runOut` / `runTo` / `runStream` (timeout +
  combined output). Raw `exec.CommandContext` is only for the zstd pipes in
  `backup.go`.
- External binaries: `podman`, `systemctl --user`, `podlet`, `zstd`, `git`.
- `podmecli report [--lines N] [--out FILE]` writes a shareable diagnostic
  report; `--lines` caps at 2000 and `--out` uses mode 0600.
- Version lives in `justfile` (`VERSION`) and the git tag; a release tag must
  match it. `build-prod` also lowers the log level to `warn` via
  `-X .../cmd.logLevelName=warn`. `just release-check` refuses a VERSION that is
  already tagged; run it, push `main`, then push the annotated `v<VERSION>` tag.
  The tag-push workflow builds and publishes the release; bump for every
  release and never move a tag.

## Scope

- All repositories are public: store clones, release checks and downloads use
  anonymous HTTPS. Do not add GitHub token authentication or write
  `~/.git-credentials`.
- One user, one Linux host. Rootless podman + `systemctl --user` only.
- Apps come only from `PodmeOfficialRepository`.
- `update` reports versions; it never upgrades apps. `upgrade` replaces the
  podmecli binary from the latest GitHub release and restarts an active
  `podmecli-serve.service`; neither touches installed apps.
- Privileged ports are never bound: Caddy listens on `<Bind>:1212`/`:1213`
  (`127.0.0.1` by default) and firewalld forwards 80/443 to it. TLS is always
  on and always Caddy's job (`acme` or `internal`).
- Generated composes publish routed app ports on `127.0.0.1` only
  (`storegen` `publishSpec`); the proxy shares the host network and is the
  only caller. `NoRoute` shared service apps publish no host ports at all;
  they are reachable only from the dedicated `podme` Podman network by DNS
  alias (`mariadb`, `postgres`, `mongo`, `redis`, `valkey`, `meilisearch`).
  `registerApp` writes `podme.network` and patches generated `.pod` units with
  `Network=podme.network`/`NetworkAlias=<service>` because Podlet's `--pod`
  network directives on containers do not attach the pod network namespace.
- `install.sh` targets AlmaLinux 10 and Debian 13+ x86_64: dnf runtime
  packages on AlmaLinux, or apt packages (`podman`, `uidmap`, `slirp4netns`,
  `passt`, `dbus-user-session`, `git`, `zstd`, `unzip`, `curl`,
  `ca-certificates`, `firewalld`, `tar`, `xz-utils`) on Debian; the latest
  podlet release, the latest tagged `podmecli` release in `~/.local/bin`, the
  initial web UI password prompt (`config set-password`) before starting the
  `podmecli-serve` web UI service, linger, the Caddy proxy,
  and firewalld forwards 80→1212 and 443→1213. It adds permanent firewalld
  direct rules accepting `lo` and dropping incoming TCP to the legacy shared
  service ports `3306,5432,27017,6379,6380,7700` as defense in depth for older
  installs. Shared services now publish no host ports and live only on the
  dedicated `podme` Podman network. It re-executes the `install.sh`
  from the tag it installs (`PODME_INSTALLER_TAG`), so the script and the binary
  cannot come from different releases. It sets the proxy bind to
  `0.0.0.0` because DNAT arrives on the host IP, and defaults `--tls internal`
  (`--tls acme --email` for public servers, `--acme-staging` for testing only).
  The release lookup uses the unauthenticated GitHub API, so a rate-limited run
  falls back to the `/releases/latest/download` URL; podlet has no fallback.
- App links follow the request: a loopback `Host` (localhost, 127.0.0.1) gets
  `http://127.0.0.1:<Port>` because app subdomains do not resolve there; any
  other host gets the `https://<app>.<domain>` URL. Keep that in
  `withStatus`/`localRequest` when adding views.
- Web UI is in scope: `podmecli serve` on `store.WebUIAddr`
  (`127.0.0.1:8090`), published by Caddy at the bare domain while apps stay on
  `<app>.<domain>`. It requires a password session; the JSON API stays internal
  to the UI and is not a public integration surface. `--addr` can bind
  elsewhere, but that only warns because the password then crosses the network
  in clear HTTP.
- Alpha: no on-disk compatibility guarantee (config, quadlet record, volume
  names may change between releases).
- Never require root. The user must never run `podman`, `systemctl`, or
  `podlet` by hand; the CLI does it.

## Safety

- Validate app and domain names before they reach a filesystem path or a
  Caddyfile. `GetCacheDir` and `caddySitePath` call `validateAppName`;
  `install` calls `validateSiteHost`.
- Irreversible: `purge`, `backup import`, and `remove --all`. Backup export
  stops every app for a consistent snapshot and leaves them stopped.
- A backup archive leads with a `config.tar` entry holding `config.json`,
  `apps/*.json` and the installed-app list, so it contains secrets. The output
  temp file is created mode 0600 via `os.CreateTemp`, fsynced, and atomically
  renamed to the final path; `auth.json` and the Caddy files are left out: the
  password stays with the host and `setup` regenerates the proxy. Its name
  fails the volume pattern on purpose, so an older binary refuses the archive
  before importing anything.
- Request logging is one line per request in `requestLogger` (`server.go`):
  4xx warn, 5xx error, else info, so a production `warn` build shows failures
  on stderr while the persistent log keeps all requests and debug detail. Never
  log bodies, cookies, or headers; the error body repeats the `request_id`.
  `journalctl --user-unit podmecli-serve` and `podmecli report` collect the
  same trails; the report redacts saved secrets and warns users to review it.
  GitHub issue reports use `.github/ISSUE_TEMPLATE/bug_report.yml` and the
  "Report a problem" section in `usage.mdx`.
- Mutating API calls must send `X-Podme-Request` (plus JSON for a body); this
  blocks cross-site posts to the loopback API. Keep that guard when adding
  routes. `purge` additionally requires `{"confirm":"purge"}`.
- The UI route is generated into the main Caddyfile (`caddyUISite`), so
  `setup`/bind changes keep it. `install.sh` prompts for the initial web UI
  password with `podmecli config set-password` before starting the
  `podmecli-serve` user service, which is only reachable through the proxy that
  always terminates TLS. `podmecli serve` also prompts on `/dev/tty` when no
  password is set and refuses to start without one in a non-interactive
  service; there is no public HTTP setup/set-first-password endpoint.
- API auth is a bcrypt hash plus a random secret in `~/.config/podme/auth.json`
  (mode 0600). Sessions are stateless HMAC cookies (`podme_session`), so a
  server restart keeps browsers signed in and a password change rotates the
  secret to sign everyone out. Only `/api/health` and `/api/auth/*` are public;
  add new routes to the `g.Group("", requireAuth)` group. The cookie is `Secure`
  whenever the advertised scheme is https. Sign-in is throttled globally and
  serialized by one non-blocking slot: concurrent attempts answer 429, and 5
  failures per minute lock the account because Caddy makes every request look
  local; JSON bodies are capped at 64 KiB. Forgotten password is fixed by
  deleting `auth.json` and running `podmecli config set-password` from a
  terminal; there is no HTTP setup mode.
- Server resources live in `internal/web/resources.go`. `resourceSampler`
  samples gopsutil v4 (`cpu.Percent`, `mem.VirtualMemory`, `disk.Usage("/")`,
  `net.IOCounters(true)` skipping loopback) every 2 seconds in a goroutine
  started by `Serve`; `GET /api/resources` is behind `requireAuth` and returns
  the latest snapshot (CPU %, memory, disk `/`, network rx/tx bytes/sec and
  totals). The UI is a single page (`web/app/pages/index.vue`): installed apps
  and `ResourcesWidget.vue` (polling every 2 seconds) live directly on the home
  page, while `AppsModal.vue` handles the store/install flow and
  `SettingsModal.vue` handles proxy, timezone, updates, backup and purge. There
  are no separate `/store`, `/resources` or `/settings` pages; the middleware
  redirects those legacy paths to `/`. `gopsutil/v4` is a direct dependency.
- Install, uninstall, setup, purge, update, and both backup commands take an
  exclusive `flock` on `~/.config/podme/.lock`. Take it in the exported `store`
  function only; nested calls must use the unexported variant, because `flock`
  is not recursive and a second lock in the same process deadlocks. The lock
  has no timeout, so never hold it across a download: `update` clones and
  `install` pulls before taking it, and only the swap or the registration runs
  under it.
- Never commit secrets. `oldpodmeapi/`, `podmecli`, and `PodmeCli` are
  gitignored.

## Known gaps

- Releases must publish `podme-linux-amd64.zip.sha256` beside the zip and
  `install.sh`/`upgrade` fail closed on missing, malformed, unreadable or
  mismatched checksums; there is no unverified install path. `upgrade` keeps
  the previous binary as `podmecli.old` next to the executable. Release
  signing is still a future hardening step (the checksum is fetched from the
  same GitHub release).

## Docs

- Public documentation lives in the separate `MamunAlshawa/podme-website`
  repository under `src/content/docs/docs/*.mdx` and renders through Starlight
  (`bun run build`) at https://mamunalshawa.github.io/podme-website/docs/.
  `README.md` is the short GitHub entry point.
- Write docs in English and use `.mdx`. `flows.mdx` diagrams each command's
  steps, external commands, paths, and failure points; update it when a command
  flow changes. `adding-apps.mdx` is the store author's guide; keep it in sync
  with `podme-app.json` fields, the compose rules, and the pod/host-network
  behaviour.
- `AGENTS.md` is listed in `.gitignore` but is tracked. Keep it tracked; if it
  ever becomes untracked, adding it needs `git add -f`.
