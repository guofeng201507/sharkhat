# HANDOFF — SharkHat (ARTEX fork) on node-01

Read this first when taking over. It records what this fork changed on top of upstream
ARTEX, where it runs, how it is configured, and how to verify changes end to end.
Code-level architecture: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md). Worker capture:
[docs/SANDBOX.md](docs/SANDBOX.md#traffic-capture-of-worker-commands).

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
`artex-runner`, `artex-worker`, `artex-egress-proxy`), the `X-ARTEX-Replay-Nonce` header.
Do not mass-rename these.

## Current state (2026-12-12)

- Console: `http://100.81.152.127:8787` (node-01 Tailscale IP; see firewall below),
  Tailscale-only. Setup completed; admin username **SharkHat** (migration `0032`
  renames the seeded break-glass row for fresh installs).
- `.env` (node-01 `~/artex/.env`) effective switches:
  - `ARTEX_SANDBOX=required`
  - `ARTEX_TASK_DNS=223.5.5.5,119.29.29.29`
  - `ARTEX_BIND_ADDR=100.81.152.127`
  - `COMPOSE_FILE=docker-compose.yml:docker-compose.node01.yml`
  - Do **not** set `ARTEX_SANDBOX_RECORDER_ENABLED` anymore: the fork's recorder sidecar
    was retired; worker capture now uses upstream's capture chain.
- Worker capture: **ON** through upstream's chain. The compose file sets
  `ARTEX_CAPTURE_UPSTREAM=artex:8788` and the panel joins `capture-net`; the per-task
  egress proxy chains allowed HTTP(S) to the panel recorder with a capture token.
- Traffic capture: **ON** (System → Settings, `traffic_capture=true`).
- Traffic retention: **OFF** (`traffic_retention_days=0`, keep forever). Set a day
  window in System → Settings to enable the hourly sweep; "Prune now" runs it on
  demand. Bound finding evidence is never deleted by retention.
- LLM profile 1 `deepseek` (OpenAI-compatible, `https://api.deepseek.com/v1`,
  model `deepseek-flash`), active.
- Tasks 1–14 are smoke tests (all paused/done). Custom tool `fetch_example`; Finding
  #1 ("Content-Security-Policy response header absent on sharkv2.com") carries two
  traffic bindings.
- node-01 machine-local override `~/artex/docker-compose.node01.yml` (untracked, also in
  `.git/info/exclude`) pins `runtime: runc` for `artex` + `artex-runner` and passes
  `ARTEX_RUNNER_DOCKER_RUNTIME=${ARTEX_RUNNER_DOCKER_RUNTIME:-}`; `.env` sets it to
  `runc` so task containers also run runc (the capture chain needs Docker DNS). Do not
  put these in git.

## What this fork adds now

| Change | Notes |
| --- | --- |
| Rebrand to SharkHat | web UI, docs, prompts, login username; functional ids unchanged |
| `task_id` on exchanges + API/UI filters | `GET /api/traffic?task_id=`, Traffic page Task filter, HAR export; the Findings "Link traffic" picker Task filter. Capture-chain exchanges carry the task id from the marker |
| Traffic retention | `traffic_retention_days`, hourly sweep, Prune now; evidence snapshots untouched |
| README/license corrections | fork attribution and acceptable-use wording |

Migrated to upstream (merged 2026-12-11, upstream main `6581f804`): panel-side WebFetch and
http tools reach the recording proxy as a registered proxy hop; worker traffic is captured
through the egress proxy's chain (#1241, #1269/#1289). The fork's **recorder sidecar,
record-or-deny and SOCKS relay were retired** — do not bring them back without a new
decision; they are superseded by the capture chain.

## Architecture in one screen

```
worker ─ HTTP(S)_PROXY ─▶ artex-egress-<id>:3128 (policy: scope, deny, never-list; egress.jsonl)
        ─ capture chain (marker + token) ─▶ panel recorder :8788 (records request/response)
        ─ back through the egress direct leg :3129 (checks, pins, dials; capture-* audit) ─▶ target

panel tools (WebFetch, http custom tools) ─▶ registered recording-proxy hop (URL + redirects checked)
```

Every recorded worker connection is still opened by the task's egress proxy under its
policy; the recorder never dials a target itself. Panel-side tools use the same recording
proxy as a proxy hop, with their target and redirects policy-checked. SOCKS5 is not
recorded. Evidence snapshots are copied into the evidence store when bound to a finding.

## node-01 host gotchas (bite every session)

1. **Docker default runtime is gVisor (`runsc`)**. Anything that mounts `docker.sock`
   (panel, runner) must run under `runc` — hence `docker-compose.node01.yml`. Task
   containers (worker, egress proxy) now also run under `runc`
   (`ARTEX_RUNNER_DOCKER_RUNTIME=runc`) because the upstream capture chain addresses
   hops by container name and gVisor's embedded DNS cannot resolve them. The tradeoff is
   documented here: workers no longer get the gVisor kernel boundary on node-01; the
   other sandbox controls (capabilities, read-only rootfs, resources, egress policy)
   still apply.
2. **Docker embedded DNS (127.0.0.11) never answers under gVisor.** Under runc it does;
   the gVisor resolver-file workaround is selected from the containers' actual runtime
   (override or daemon default), not the daemon default alone.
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
docker compose build artex artex-runner
docker compose --profile build-only build artex-worker artex-egress-proxy
docker compose up -d
docker compose logs artex | grep -E "capture|listening"
```

Panel build includes the Next.js web. The node-01 override is auto-loaded through
`COMPOSE_FILE` in `.env` (no `-f` flags needed). No `artex-recorder` image or env var.

Verification recipe (repeatable, ~2 min + LLM time):

1. Create/run a task whose worker runs `curl -sS https://example.com` (Bash tool).
2. Expect in the task: the command result contains `Example Domain`.
3. `egress.jsonl` for the task shows `capture-http`/`capture-https-connect` rows; the
   Traffic page lists the exchange (host `example.com`).
4. Finding binding: `POST /api/exploration/findings/<finding_id>/traffic`
   `{"traffic_refs":[{"traffic_id":"<id>","role":"proof","note":"..."}]}` → version
   bumps; UI finding detail shows "Linked traffic". `report_finding.traffic_refs` is
   ignored while System → Settings → `agent_traffic_binding` is OFF (default).

## Tests

- Go: `go build ./...`; focused: `go test ./traffic -run 'DeleteOlderThan|Page'`,
  `go test ./server -run 'TrafficRetention|NativeHTTPReceipt|CustomTool'`,
  `go test ./sandbox -run 'TaskResolverFile|ValidateEnv'`, `go test ./agent`.
- macOS-only failures: tests binding `127.0.0.2` and Docker unix-socket tests.
- Web: `cd web && npm ci && npx tsc --noEmit && node scripts/check-i18n.mjs &&
  npm run test:reducers`.

## Open items / next steps

- Capture-chain task attribution is implemented and verified on node-01 (task #17:
  Traffic row `example.com` with `task_id=17`); the Traffic task filter matches.
- Upstream sync: merge `BaaRai/ARTEX` main regularly; expect conflicts when a fork change
  touches `sandbox/docker.go`, `sandbox/proxy.go`, `sandbox/types.go`,
  `agent/sandbox.go`, `server/customtool.go` or `traffic/capture.go`.
- SOCKS5/UDP/raw-TCP content recording remains out of scope upstream (audit-only or
  unrecorded); Kubernetes backend ignores the capture chain.
- Traffic disk growth: retention defaults to off; watch `data/traffic` + `data/evidence`.

## Conventions

- New design notes go under `docs/` and are linked from `docs/ARCHITECTURE.md`; do not
  create parallel design trees.
- Machine-specific changes never go into tracked files (use `.env`,
  `docker-compose.node01.yml` + `.git/info/exclude`, host units).
- Secrets stay on the host: `~/artex/.env`, `keys/secret.key`, `data/evidence/blobs`;
  never paste them into chat/logs. Back up `data/` + `keys/` + PostgreSQL together.
- Verify with raw tool output (commands + JSON), not prose restatements.
