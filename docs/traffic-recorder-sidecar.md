# Sandboxed traffic recording: the recorder sidecar (#946, v1)

Status: implemented in this fork (SharkHat). Upstream context: design proposal
[BaaRai/ARTEX#946](https://github.com/BaaRai/ARTEX/issues/946); the gap it closes is
[BaaRai/ARTEX#919](https://github.com/BaaRai/ARTEX/issues/919).

## Problem

With `ARTEX_SANDBOX=required`, worker HTTP(S) went straight from the disposable worker
container to the per-task egress proxy and out to the target. The egress proxy enforces
the scope allowlist and writes `egress.jsonl` audit rows (host/port, allow/deny) but
never bodies — and the panel's recording MITM listens on the panel loopback, which
workers cannot reach. Result: traffic from shell commands (`curl`, `wget`,
`python-requests`) never appeared on the Traffic page, so findings could not bind
worker-captured HTTP evidence.

Two fixes in this fork close the gap:

1. **Panel-side tools already reachable.** WebFetch and http custom tools run in the
   panel process; their sandbox dialer now exempts exactly the built-in recording
   proxy's `host:port` (loopback + CA), so sandboxed calls can be recorded
   (`agent/sandbox.go` `SandboxScopeDialContextExempt`, `agent/webfetch.go`
   `RecordingProxyExemptAddr`, `server/customtool.go`). Target URL and every redirect
   hop stay scope-checked.
2. **Worker traffic recorded by a sidecar** — this document.

## Topology

```
worker ──HTTP(S)_PROXY──▶ artex-rec-<id> ──CONNECT/URI──▶ artex-egress-<id> ──▶ target
        (recorder IP)      MITM, JSONL       (proxy IP)     scope allow + DNS
worker ──ALL_PROXY(SOCKS5)──▶ artex-rec-<id>:1080 ──chained SOCKS──▶ egress:1080 ──▶ target
                               (relay + audit, bodies not recorded in v1)
```

Hard rules (from #946):

- **Record, never route.** The recorder's only upstream is the task's egress proxy; it
  never receives a global/upstream proxy setting.
- **Policy decides last.** The egress proxy remains the enforcement point. The recorded
  view is pre-policy reality; `egress.jsonl` stays the post-policy audit.
- **Fail closed.** If the recorder dies, the worker's proxy dial dies with it.
- **Record or deny.** The egress proxy serves only addresses listed in its
  allowlist file (`ARTEX_ALLOW_CLIENTS_FILE`, both HTTP and SOCKS5 listeners);
  the runner writes the recorder's address before the worker starts. A client
  inside the task that dials egress directly is refused, not silently unrecorded.

## Components

| Component | Code | Responsibility |
| --- | --- | --- |
| Recorder binary | `cmd/artex-recorder` | MITM proxy (`go-mitmproxy`), one JSON line per exchange, fixed upstream from `ARTEX_RECORDER_UPSTREAM` |
| Runner lifecycle | `sandbox/docker.go` `ensureRecorder` / `copyRecorderCA` | Per task: create/start `artex-rec-<id>`, address the hops by container IP, distribute the CA certificate into the workspace, recreate recorder+worker when the proxy or address changes |
| Panel ingest | `server/recorder_ingest.go` | Tail `<data>/egress-audit/<id>/rec/recorder.jsonl` every 5s, persist a byte offset beside the file, call `traffic.RecordExternal` (now carrying `task_id`) |
| Store + API + UI | `traffic/traffic.go`, `server/dto.go`, `web/.../traffic/` | `exchanges.task_id` column (migrated in place), `GET /api/traffic?task_id=`, Traffic page "Task" filter, HAR export honors `task_id` |

Container details: recorder runs as `10001:10001`, read-only rootfs, `CapDrop ALL`,
`no-new-privileges`, pids/mem/cpu caps, attached only to the task network
(`artex-task-<id>`), mounts `rec-ca` (rw) and `rec` (rw) from the audit dir.

## Configuration

| Setting | Where | Meaning |
| --- | --- | --- |
| `ARTEX_SANDBOX_RECORDER_ENABLED=1` | panel + runner (both read `.env`) | Master switch. Empty/0 = pre-#946 topology exactly |
| `ARTEX_RECORDER_IMAGE` | runner | Image name, default `artex-recorder:local` (compose build-only service) |
| `ARTEX_TASK_DNS` | runner | Target resolvers for the **egress proxy**; required on gVisor hosts (see below) |
| `ARTEX_ALLOW_CLIENTS_FILE` | runner → egress proxy | Record-or-deny allowlist (the runner writes the recorder's address to this file) |
| `ARTEX_RECORDER_SOCKS_LISTEN` / `ARTEX_RECORDER_SOCKS_UPSTREAM` | runner → recorder | SOCKS5 relay listener and its egress SOCKS5 upstream |

Build: `docker compose --profile build-only build artex-recorder` (in addition to
`artex-worker` and `artex-egress-proxy`).

## Files on disk (host, under `./data`)

```
egress-audit/<task>/egress.jsonl          # egress policy audit (unchanged)
egress-audit/<task>/rec/recorder.jsonl    # recorder output: one JSON object per line
egress-audit/<task>/rec/socks.jsonl       # SOCKS5 relay audit (connect target, allow/deny; no bodies)
egress-audit/<task>/rec/.ingest-offset    # panel ingest checkpoint (bytes)
egress-audit/<task>/allow-clients         # record-or-deny allowlist read by the egress proxy
egress-audit/<task>/rec-ca/               # recorder MITM CA (key + cert); NEVER worker-mounted
tasks/<task>/.artex/rec-ca.pem            # certificate only, copied into /workspace; worker CA env points here
```

Recorder JSON line schema (consumed by `traffic.ExternalExchange`):

```json
{"ts":"…","task_id":"9","method":"GET","url":"https://example.com/","status":200,
 "content_type":"text/html; charset=utf-8","resp_len":577,
 "requestHeaders":{…},"requestBody":"","responseHeaders":{…},"responseBody":"…"}
```

`requestBody`/`responseBody` are capped at 256 KiB per side. Extra fields
(`ts`, `task_id`, `content_type`, `resp_len`) are ignored by the ingest decoder except
`task_id`, which lands in `exchanges.task_id`.

## Failure semantics

- Recorder down → worker's HTTP(S) proxy dials a dead listener → requests fail; no
  silent unrecorded egress for HTTP(S). (The SOCKS5 leg was never recorded in v1.)
- CA not ready within 5s of recorder start → the task's first command fails instead of
  running with untrusted TLS.
- Ingest skips malformed lines with a warning; offsets are per file and survive panel
  restarts, so records written while the panel was down are still ingested once it
  returns.

## v1 limits

- SOCKS5 / UDP / raw-TCP legs are not recorded (`ALL_PROXY` keeps pointing at egress).
- Bodies over 256 KiB are truncated.
- HTTP(S) is record-or-deny: with the sidecar on, the egress proxy serves only the
  recorder's address, so a client that dials egress directly is refused. The SOCKS5
  leg is relayed through the recorder and audited in `socks.jsonl`, but its bodies
  are not recorded (as in the #946 proposal). UDP/raw-TCP remains out of scope.
- The recorder's MITM CA key lives in the audit dir; containers are disjoint, but the
  key is not hardware-isolated. A misconfigured client can still speak SOCKS5 through
  the recorder (audited, unrecorded) — the audit row names the target, not the intent.

## Host gotchas discovered on node-01 (gVisor)

- Docker's embedded DNS (`127.0.0.11`) never answers under `runsc`. Hops that need a
  name are therefore addressed by **container IP** (`containerIPOn`), resolved from the
  Docker API at task bring-up.
- `HostConfig.Dns` only feeds the embedded resolver's upstream. When `ARTEX_TASK_DNS`
  is set the runner also writes a `resolv.conf` and bind-mounts it into the **egress
  proxy** (the only name-resolving container), so target lookups work under gVisor.
- The panel forwards its own shell env into sandbox exec requests. Proxy **and** CA
  trust variables (`SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `REQUESTS_CA_BUNDLE`,
  `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`) are reserved (`sandbox/validate.go`
  `isReservedEnvName`): the worker container's environment owns routing and trust.

## Verification recipe

1. Create a task whose goal forces one shell request, e.g.
   "Use the Bash tool to run exactly one command: curl -sS https://example.com …",
   scope `root_domain example.com`, seed intent on.
2. In the task, the Bash result must contain the page (`Example Domain`).
3. On the host: `data/egress-audit/<id>/rec/recorder.jsonl` has one line with
   `"task_id":"<id>"` and `status:200`; `egress.jsonl` shows `decision:"allow"` with a
   `resolved_ip`.
4. `GET /api/traffic?task_id=<id>` returns the exchange with `task_id` set; the Traffic
   page **Task** filter lists `#<id> <name>` and narrows the list; HAR export honors
   the same filter.
5. Panel log line at boot: `[traffic] recorder sidecar ingest enabled`; runner log:
   `backend=docker … recorder=true`.

## Where to change what

| Change | Touch |
| --- | --- |
| Add fields to the recorder output | `cmd/artex-recorder/main.go` (`exchange` struct) + `traffic.ExternalExchange` |
| Change ingest cadence / checkpointing | `server/recorder_ingest.go` |
| More recorded protocols (SOCKS5/UDP) | `cmd/artex-recorder` (new listener) + runner env wiring |
| Recorder container hardening | `sandbox/docker.go` `ensureRecorder` spec |
| Record-or-deny allowlist | `sandbox/clientallow.go` + `sandbox/proxy.go`; runner writes it in `writeAllowClients` |
| SOCKS5 relay | `cmd/artex-recorder/socks.go` |
| Task filter UI | `web/src/app/(main)/function/traffic/` (reducer `taskFilterChanged`) |
| Tests | `traffic/external_test.go` (attribution), `server/recorder_ingest_test.go` (tail + filter) |
