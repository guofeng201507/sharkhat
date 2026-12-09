# HANDOFF — SharkHat (ARTEX fork) on node-01

Read this first when taking over. It records what this fork added on top of upstream
ARTEX, where it runs, how it is configured, and how to verify changes end to end.
Code-level architecture: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md). Recording
topology: [docs/traffic-recorder-sidecar.md](docs/traffic-recorder-sidecar.md).

## What this is

SharkHat is the rebranded continuation of [BaaRai/ARTEX](https://github.com/BaaRai/ARTEX)
(AGPL-3.0): an LLM-driven autonomous penetration-testing console. Repo:
`guofeng201507/sharkhat` (renamed from `guofeng201507/ARTEX`). Two checkouts exist:

| Where | Purpose |
| --- | --- |
| `~/my-projects/sharkhat` (Mac) | development clone |
| `~/artex` (node-01) | **deployment checkout** (directory name intentionally kept; `.env`, `data/`, keys live here) |

Rebrand rule: display brand is "SharkHat"; **functional identifiers stay ARTEX** — Go module
path `github.com/Autumn-27/artex`, `ARTEX_*` env vars, image/binary names (`artex`,
`artex-runner`, `artex-worker`, `artex-egress-proxy`, `artex-recorder`), the
`X-ARTEX-Replay-Nonce` header. Do not mass-rename these.

## Current state (2026-12-09)

- Console: `http://100.81.152.127:8787` (node-01 Tailscale IP; see firewall below),
  Tailscale-only. Setup completed; admin username **SharkHat** (DB migrated from `ARTEX`).
- `.env` (node-01 `~/artex/.env`) effective switches:
  - `ARTEX_SANDBOX=required`
  - `ARTEX_SANDBOX_RECORDER_ENABLED=1` (panel ingest + runner sidecar)
  - `ARTEX_TASK_DNS=223.5.5.5,119.29.29.29`
  - `ARTEX_BIND_ADDR=100.81.152.127`
  - `COMPOSE_FILE=docker-compose.yml:docker-compose.node01.yml`
- Traffic capture: **ON** (System → Settings, `traffic_capture=true`).
- Traffic retention: **OFF** (`traffic_retention_days=0`, keep forever). Set a day
  window in System → Settings to enable the hourly sweep; "Prune now" runs it on
  demand. Bound finding evidence is never deleted by retention.
- LLM profile 1 `deepseek` (OpenAI-compatible, `https://api.deepseek.com/v1`,
  model `deepseek-flash`), active.
- Tasks 1–14 are smoke tests (all paused/done). Task artifacts to know about:
  - Custom tool `fetch_example` (http kind, worker-bound) — smoke helper.
  - Finding #1: "Content-Security-Policy response header absent on sharkv2.com"; its
    two traffic bindings (proof/verification) come from task 11's worker-recorded
    exchanges — this is the end-to-end #946 evidence demo.
- node-01 machine-local override `~/artex/docker-compose.node01.yml` (untracked, also in
  `.git/info/exclude`) pins `runtime: runc` for `artex` + `artex-runner` — see gVisor
  gotcha below. Do not put it in git.

## What this fork added (all pushed; deploy = node-01 checkout)

| Commit | Change |
| --- | --- |
| `4c97e26` | Rebrand to SharkHat (web UI, docs, prompts, login username); functional ids unchanged |
| `70806b3c` | Sandbox dialer exempts the built-in recording proxy's exact `host:port` (loopback + CA) so **WebFetch works and is recorded** under `SANDBOX=required` (`agent/sandbox.go`, `agent/webfetch.go`) |
| `1420f715` | Same exemption for **http custom tools** (`server/customtool.go`) |
| `c9701055` | **#946 recorder sidecar v1**: `cmd/artex-recorder`, runner lifecycle, panel JSONL ingest, compose build-only service |
| `b567f248` | Recorder hops addressed by **container IP** (gVisor DNS is dead, see below) |
| `a2b7a632` | CA trust env vars reserved in sandbox exec requests (`sandbox/validate.go`) |
| `5a1e74bd` | With `ARTEX_TASK_DNS`, bind a real `resolv.conf` into the egress proxy |
| `26237165` | `exchanges.task_id` (in-place migration) + ingest attribution + `GET /api/traffic?task_id=` + Traffic page **Task** filter + HAR export filter |
| `a6623cf3` | **record-or-deny**: egress HTTP+SOCKS5 serve only the recorder (allowlist file); recorder relays SOCKS5 with `socks.jsonl` audit |
| `665e83c5` | SOCKS relay half-close fix (audit row must land) |
| `1b79dd48` | Removed accidentally committed binary; `/artex-recorder` gitignored |
| `46f205ba` | Traffic retention (`traffic_retention_days`, hourly sweep, Prune now) + Task filter in the Findings "Link traffic" picker |

## Architecture in one screen

Two egress chains per task (both forced through the recorder; egress is last-hop policy):

```
worker ─ HTTP(S)_PROXY ─▶ artex-rec-<id>:3128 (MITM, per-task CA, recorder.jsonl)
        ─▶ artex-egress-<id>:3128 (scope + DNS pin + egress.jsonl) ─▶ target

worker ─ ALL_PROXY(socks5h) ─▶ artex-rec-<id>:1080 (relay + socks.jsonl, no bodies)
        ─▶ artex-egress-<id>:1080 (scope + DNS pin + egress.jsonl) ─▶ target
```

- Panel ingests `data/egress-audit/<id>/rec/recorder.jsonl` every 5 s (offset persisted in
  `.ingest-offset` beside the file) into the traffic store with `task_id`.
- Record-or-deny: egress reads `data/egress-audit/<id>/allow-clients` (runner writes the
  recorder IP before the worker starts); missing/empty file denies everyone. Direct
  dials from the worker get HTTP 403 / SOCKS reset.
- CA: recorder keeps key+cert in `data/egress-audit/<id>/rec-ca/` (never mounted into the
  worker); only `mitmproxy-ca-cert.pem` is copied to `data/tasks/<id>/.artex/rec-ca.pem`
  (worker env `SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `REQUESTS_CA_BUNDLE`, `GIT_SSL_CAINFO`,
  `NODE_EXTRA_CA_CERTS`).
- Content limits: bodies capped at 256 KiB per side; SOCKS5/UDP/raw-TCP bodies are **not**
  recorded (v1 boundary of #946). Findings can only bind HTTP evidence.

## node-01 host gotchas (bite every session)

1. **Docker default runtime is gVisor (`runsc`)**. Anything that mounts `docker.sock`
   (panel, runner) must run under `runc` — hence `docker-compose.node01.yml`. Worker,
   egress, recorder containers stay on the default (gVisor) runtime and work; the
   recorder binary is pure Go userspace, verified.
2. **Docker embedded DNS (127.0.0.11) never answers under gVisor.** Hops that need a name
   are addressed by container IP (runner reads them from the Docker API). Target name
   resolution happens only in the egress proxy, via the bind-mounted `resolv.conf`
   written from `ARTEX_TASK_DNS`.
3. **Tailnet firewall**: node-01 enforces "only the admin Mac reaches :8787" with
   `iptables -t raw` (tailscale0, non-Mac source DROP) installed by
   `artex-tailnet-guard.service` (`/etc/systemd/system/`). Mac Tailscale IP is
   `100.70.233.75`; update the unit if the device changes. SSH stays open to the tailnet.
4. sudo on node-01 needs an interactive password; automation used a privileged throwaway
   container (docker group) for host changes. Do not expect passwordless sudo.
5. No GitHub Actions anywhere by owner preference; verify by building/running locally.

## Deploy & operate

```bash
# on node-01 (~/artex)
git pull --ff-only
docker compose build artex artex-runner            # panel + runner
docker compose --profile build-only build artex-worker artex-egress-proxy artex-recorder
docker compose up -d
docker compose logs artex | grep -E "recorder|listening"
docker compose logs artex-runner | grep backend       # recorder=true expected
```

Panel build includes the Next.js web. The node-01 override is auto-loaded through
`COMPOSE_FILE` in `.env` (no `-f` flags needed).

Verification recipe (repeatable, ~2 min + LLM time):

1. Create a task via UI/API with goal forcing `curl -sS https://example.com` (Bash tool),
   scope `root_domain example.com`, `seed_first_intent: true`.
2. Expect in the task: Bash result contains `Example Domain`.
3. Host checks: `data/egress-audit/<id>/rec/recorder.jsonl` has a line with `"task_id":"<id>"`;
   `egress.jsonl` shows `decision:"allow"` with `resolved_ip`; Traffic page Task filter
   (`GET /api/traffic?task_id=<id>`) lists it.
4. Bypass check (worker cannot skip the recorder):
   ```bash
   EGIP=$(docker inspect artex-egress-<id> --format '{{(index .NetworkSettings.Networks "artex-task-<id>").IPAddress}}')
   docker exec artex-worker-<id> curl -sS -x http://$EGIP:3128 -m 5 http://example.com   # 403
   docker exec artex-worker-<id> curl -sS -x socks5h://$EGIP:1080 -m 5 http://example.com # reset
   ```
5. Finding binding: `POST /api/exploration/findings/<finding_id>/traffic`
   `{"traffic_refs":[{"traffic_id":"<id>","role":"proof","note":"..."}]}` → version bumps;
   UI finding detail shows "Linked traffic". Note: `report_finding.traffic_refs` is
   ignored while System → Settings → `agent_traffic_binding` is OFF (default);
   manual/API binding is unaffected.

## Tests

- Go: `go build ./...`; focused: `go test ./traffic -run 'RecordExternal|Page'`,
  `go test ./server -run 'RecorderIngest'`, `go test ./sandbox -run 'ClientAllowList|ValidateEnv'`,
  `go test ./agent -run 'RecordingProxyExempt'`.
  macOS-only failures: tests binding `127.0.0.2` and the docker unix-socket path test.
- Web: `cd web && npm ci && npx tsc --noEmit && node scripts/check-i18n.mjs &&
  node --import ./scripts/register-alias.mjs --test "src/app/(main)/function/traffic/_state/traffic-page.reducer.test.mjs"`.

## Open items / next steps

- SOCKS5/UDP/raw-TCP content recording is out of scope by design (#946 v1). A future
  option: peek the first bytes, MITM only TLS-over-SOCKS whose client trusts the CA.
- No upstream sync process (fork is ahead of BaaRai/ARTEX by the commits above — sync
  deliberately, expect conflicts in `sandbox/docker.go`, `server/customtool.go`,
  `agent/sandbox.go`, `traffic/`).
- Disk growth is now bounded for raw traffic by `traffic_retention_days` (default off /
  keep forever). `data/evidence` still grows with bound finding evidence by design;
  unreferenced snapshots are reaped by the existing evidence GC after 24 h.
- The old scratch clone `/Users/fengguo/Downloads/tmp/ARTEX` was deleted; do not recreate it.

## Conventions

- New design notes go under `docs/` (topic docs like `traffic-recorder-sidecar.md`) and are
  linked from `docs/ARCHITECTURE.md`; do not create parallel design trees.
- Machine-specific changes never go into tracked files (use `.env`,
  `docker-compose.node01.yml` + `.git/info/exclude`, host units).
- Secrets stay on the host: `~/artex/.env`, `keys/secret.key`, `data/evidence/blobs`;
  never paste them into chat/logs. Back up `data/` + `keys/` + PostgreSQL together.
- Verify with raw tool output (commands + JSON), not prose restatements.
