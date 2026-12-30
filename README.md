<p align="center">
  <img src="docs/images/claude2kiro-hero.png" alt="Claude2Kiro" width="640" />
</p>

<h1 align="center">Claude2Kiro</h1>

<p align="center">
  Use Claude Code with your Kiro subscription.
</p>

<p align="center">
  <img alt="GitHub Release" src="https://img.shields.io/github/v/release/sgeraldes/claude2kiro?color=success" />
  <img alt="Downloads" src="https://img.shields.io/github/downloads/sgeraldes/claude2kiro/total?color=blue" />
  <img alt="License" src="https://img.shields.io/badge/license-MIT-blue.svg" />
  <img alt="Platform" src="https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-8A2BE2" />
  <img alt="Built with Go" src="https://img.shields.io/badge/built%20with-Go-00ADD8?logo=go&logoColor=white" />
</p>

<p align="center">
  <a href="https://github.com/sgeraldes/claude2kiro/stargazers"><img alt="GitHub Stars" src="https://img.shields.io/github/stars/sgeraldes/claude2kiro?style=social" /></a>
</p>

<p align="center">
  <a href="#features">Features</a> •
  <a href="#install">Install</a> •
  <a href="#usage">Usage</a> •
  <a href="#docs">Docs</a> •
  <a href="#license">License</a>
</p>

Claude2Kiro is a local proxy and launcher that lets Claude Code use Kiro authentication through an Anthropic-compatible interface.

> **Part of [claude2all](https://github.com/sgeraldes/claude2all)** — one isolated Claude Code launcher per backend: Kimi K3, AWS Bedrock, OpenAI (ChatGPT OAuth), Kiro (this project), and multiple claude.ai accounts.

## Features

- Use **Kiro authentication** instead of an Anthropic subscription
- Launch **Claude Code** through a local proxy with one command
- Inspect requests, responses, and sessions in the built-in **TUI dashboard**
- Install with a **PowerShell** or shell script and keep it updated with the launcher
- Run as a headless proxy for other Anthropic-compatible tools

<p align="center">
  <img src="docs/images/claude2kiro-demo-hq.gif" alt="Claude2Kiro demo" width="900" />
</p>

## Install

### Windows

```powershell
irm https://raw.githubusercontent.com/sgeraldes/claude2kiro/main/install.ps1 | iex
```

Installs `claude2kiro.exe` to `%USERPROFILE%\.local\bin` and adds that directory to your user `PATH` if needed.

### Linux / macOS

```bash
curl -fsSL https://raw.githubusercontent.com/sgeraldes/claude2kiro/main/install.sh | bash
```

### Releases

Download binaries from:

- <https://github.com/sgeraldes/claude2kiro/releases>

### Fresh machine? Nothing else to install first

Claude2Kiro bootstraps a machine that has never had Claude Code or Claude Desktop on it:

- `claude2kiro run` detects a missing `claude` CLI and offers to install it (Windows: winget's native `Anthropic.ClaudeCode` build — no Node.js needed — falling back to Anthropic's install script or npm; Linux/macOS: install script, then npm). It also seeds `~/.claude.json` so Claude Code skips its first-run onboarding/login wizard entirely — **no Anthropic account is needed for the CLI**.
- `claude2kiro desktop` (Windows) detects a missing Claude Desktop, offers to install it via winget, and writes the gateway config that routes all Desktop surfaces (Chat, Cowork, Code) through the proxy, turns on the built-in browser, extensions and plugins, copies your local MCP servers to that profile, and lists every model of your Kiro account in Desktop's model picker through the proxy's `/desktop` routes (details in [docs/USAGE.md](docs/USAGE.md)). Claude Desktop itself does require a one-time claude.ai sign-in on first launch. Model traffic still bills to your Kiro subscription, but note that Desktop gates its tabs by plan **client-side**: Chat works on a free account, while the Code and Cowork tabs only unlock with a paid claude.ai seat (Pro/Team/Enterprise) — the proxy cannot bypass that entitlement check.

## Usage

### `claude2kiro`

```bash
claude2kiro
```

Starts the interactive TUI. This is the simplest way to use the app.

From there you can:
- log in to Kiro
- start the proxy
- open the dashboard
- change settings
- launch Claude Code

<p align="center">
  <img src="docs/images/proxy-session-dashboard.png" alt="Claude2Kiro interactive TUI dashboard" width="900" />
</p>

The interactive TUI is where you can monitor sessions, inspect requests and responses, and manage the proxy without memorizing commands.

### `claude2kiro login`

```bash
claude2kiro login
```

Opens the browser-based login flow and saves your Kiro credentials locally.

Supported login methods:
- GitHub
- Google
- AWS Builder ID
- Enterprise Identity Center

GitHub and Google use Kiro's device authorization: the terminal prints a short code and an
`app.kiro.dev` link, you approve the code in the browser, and the login finishes on its own
(no local callback port is involved).

Use this first if you have not authenticated yet, or if you need to switch accounts.

#### Two Kiro identities on one machine

One Kiro subscription is one Identity Center user and one monthly credit pool. To run a
second identity side by side (a second subscribed user for delegated work, for example),
set `CLAUDE2KIRO_PROFILE` and log in once under that name:

```bash
CLAUDE2KIRO_PROFILE=agentes claude2kiro login idc https://d5.awsapps.com/start us-east-1
CLAUDE2KIRO_PROFILE=agentes claude2kiro credits
CLAUDE2KIRO_PROFILE=agentes claude2kiro run -p "..."
```

Everything that identifies a session is keyed by the profile name, so the two never mix:
the token (`~/.aws/sso/cache/kiro-auth-token.<profile>.json`), the saved login choice, the
live-proxy port marker (`~/.claude2kiro/proxy.<profile>.port`, so `run` attaches to the
proxy of the same identity) and the credit history. `~/.claude2kiro/config.<profile>.yaml`
is used when it exists (give the second identity its own `server.port` there), otherwise
the shared `config.yaml`. With the variable unset nothing changes: the historical file
names stay in place.

The default browser is usually already signed in as the first identity, and Identity
Center would then bind the new token to that user. Sign the second one in from a private
window: `--no-browser` prints the URL instead of opening anything.

```bash
CLAUDE2KIRO_PROFILE=agentes claude2kiro login --no-browser idc https://d5.awsapps.com/start us-east-1
```

#### Failover when a pool runs out

Once both identities are logged in, list the spare ones in the config file the proxy
reads (`~/.claude2kiro/config.yaml`, or `config.<profile>.yaml` when the proxy was started
under a named profile and that file exists) and the proxy switches on its own when the
active pool answers `402 MONTHLY_REQUEST_COUNT`. `""` names the unnamed profile, so a
proxy started as `agentes` can fall back to it with `fallback_profiles: [""]`:

```yaml
auth:
  fallback_profiles: [agentes]
```

The request that hit the 402 is resent with the fallback identity's token and
`profileArn` (refreshed first if it went stale); the client never sees the error. The
switch is sticky for the life of the proxy: an empty pool stays empty until its monthly
reset, so restart the proxy (or the run) to go back to the primary. Only the token, login
config and credit history move: the port marker and the config stay with the profile the
proxy was started as, so `run` keeps attaching to the right proxy. `/health` reports the
identity in use in `X-Claude2Kiro-Identity`, and what the running build can do in
`X-Claude2Kiro-Capabilities` (see [Request headers in the log](docs/USAGE.md#request-headers-in-the-log)). A reserve whose stale token cannot be
refreshed is skipped for the next one: for good when the identity provider rejected it
(revoked login, `invalid_grant`), only for this failover when the refresh failed for a
passing reason (network, 5xx, a file another process is replacing, a refresh that answered
without a token). A token file with no access token is skipped the same way. A bearer the
backend rejects on a request is refreshed on the spot; if the provider rejects that refresh
too, or the refreshed bearer is still rejected, that identity is retired and the next
reserve serves the same request. A login started from the TUI after a failover logs in the
identity the TUI is on, not the one it was launched with. Token files are written under an
operating-system lock shared across processes (`kiro-auth-token*.json.lock`, an empty file
that only ever carries the lock; it stays behind and is safe to leave there). A refresh
holds it through its call to the provider, so two processes renewing the same file do it
in turn and the second starts from what the first wrote; a login or a logout that arrives
meanwhile, from the proxy, the TUI or a `claude2kiro login`/`logout`/`refresh` in another
terminal, waits for that write and then wins: the refresh publishes only what the file
still holds. A writer that cannot get the lock in 45 s writes nothing and says so. A bearer
the backend rejects while another process has already replaced it on disk is not refreshed
again and the identity is not retired: the file's credentials are adopted, and they keep
their own refresh (the refresh budget of a request follows the credentials it refreshed,
not the identity). A login writes a `loginId` into its token file and a refresh keeps it,
so an identity that is out of credits or retired is tried again on the next failover only
when another login (another account) took its slot; a rotation of the same login changes
nothing. The proxy checks a cached token against the file's content on every request, so a
token file written by another process is noticed on the next request, not at the cache's
one-minute expiry; while the file cannot be read at all the cached token is not served. On
Windows the proxy reads the file with delete sharing and replaces it with `ReplaceFile`, so
its own readers do not block a login or a refresh in another process; a program that holds
the file without delete sharing (an editor) makes a writer wait up to a second. A refresh
whose write still fails then keeps the token the provider issued in
`kiro-auth-token*.json.renewed`, with the credentials it replaces (the refresh token among
them is spent and is never sent again): the next request, refresh or recovery of that
identity applies it, once, only over those credentials, and adopts it without spending its
own refresh; a file that moved on (a login, a later rotation) makes the record stale, and a
login or a logout discards it. While such a record exists but cannot be read or removed
(a program holds it), that identity's requests and refreshes fail instead of spending the
file's refresh token, until it can. An identity's `loginId` is written by this proxy's login; a
file Kiro itself writes has none and is told apart by its access token, so a rotation of
such a file counts as a new login once. A 402 marks the login that made the request, so a
login that took the slot meanwhile is not the one marked out of credits. When
every listed identity is exhausted or unusable the client gets a non-retryable error
naming each one with its reason (`out of credits`, `refresh failed: …`, `no access token`),
so you know which login to redo with `CLAUDE2KIRO_PROFILE=<name> claude2kiro login`.
`network.http_timeout` must be positive; a zero value falls back to the default, since the
failover holds the identity lock while a reserve is refreshed. Failover is deliberately not load
balancing: spreading requests over two monthly pools empties both on the same day, while
a spare pool that only starts when the first one is gone is a real reserve.

```bash
claude2kiro credits --all   # every identity, in failover order, with its remaining pool
```

### `claude2kiro run`

```bash
claude2kiro run
```

The quickest way to start a session. It starts an embedded proxy, launches Claude Code pointing at it, and tears the proxy down when Claude Code exits.

**If a proxy is already running** (a TUI dashboard or `claude2kiro server`), `run` detects it and **attaches to that proxy instead of starting a second one** — so you can keep a TUI open and just `claude2kiro run` from any other terminal without spawning extra proxies. When no proxy is running, it falls back to starting its own self-contained one on a random port, and multiple such instances run independently.

Pass `--no-attach` to force a dedicated proxy for the session even when one is already running:

```bash
claude2kiro run --no-attach
```

<p align="center">
  <img src="docs/images/claude-code-using-proxy-light.png" alt="Claude Code running through Claude2Kiro" width="900" />
</p>

When Claude Code is launched this way, you will see that the session is being powered by **Kiro via claude2kiro proxy** instead of direct Anthropic billing.

It also installs the local **kiro-proxy** plugin, which gives you slash commands inside Claude Code:
- `/kiro-proxy:status`
- `/kiro-proxy:credits`
- `/kiro-proxy:logs`
- `/kiro-proxy:models`
- `/kiro-proxy:config`
- `/kiro-proxy:doctor`

> [!TIP]
> Claude Code's `/model` dialog only lists the models built into your Claude Code
> version — it does not know about Kiro. Any Kiro model works anyway: type
> `/model <id>` (e.g. `/model claude-opus-4-8`), or launch with
> `claude2kiro run --model <id>`. See `/kiro-proxy:models` for the live list,
> or [Choosing a model](docs/USAGE.md#choosing-a-model).
> Until you pin a model, sessions launch with `ANTHROPIC_MODEL=auto` and Kiro
> picks the best available model per request.

**Isolated profile (optional).** Set `advanced.profile` in `~/.claude2kiro/config.yaml`
to keep Kiro sessions out of your main Claude profile:

```yaml
advanced:
    profile: kiro     # uses ~/.claude-profiles/kiro (or pass an absolute path)
```

Every `run`/`remote` session then gets its own settings, history, and trust state —
nothing touches `~/.claude`. Plugin installs and config seeding follow the profile
too (setting `CLAUDE_CONFIG_DIR` yourself takes precedence over the option).

### `claude2kiro remote`

```bash
claude2kiro remote
```

Launches Claude Code connected to an already-running proxy (started by the TUI or `claude2kiro server`).

Use this when you want multiple Claude Code sessions sharing the same proxy. The TUI dashboard will show all requests from every connected session in one place.

```
# Terminal 1 — start the TUI and its proxy
claude2kiro

# Terminal 2 — connect a Claude Code session to it
claude2kiro remote

# Terminal 3 — connect another one
claude2kiro remote --resume
```

### `claude2kiro desktop` (Windows)

```powershell
claude2kiro desktop
```

Ensures Claude Desktop is installed (offers a winget install when missing), makes sure the proxy is running, points Desktop's gateway config at it, and launches the app. All Desktop surfaces — Chat, Cowork, and the Code tab — then route through your Kiro subscription.

Desktop reads the gateway config only at launch, so if it is already running you'll be asked whether to restart it.

> [!NOTE]
> On first launch Claude Desktop asks for a claude.ai sign-in, and no Anthropic usage is billed — model traffic goes through the local proxy to Kiro. However, Desktop's plan gating is client-side: a free account only unlocks the Chat tab; the Code and Cowork tabs require a paid claude.ai seat (Pro/Team/Enterprise) regardless of where traffic routes.

### `claude2kiro update`

```bash
claude2kiro update
```

Downloads the latest release and switches the launcher to the new version.

Use this when you want to upgrade without reinstalling manually.

## Common commands

| Command | Purpose |
|---|---|
| `claude2kiro` | Open the interactive TUI for login, dashboard, settings, and launch actions |
| `claude2kiro login` | Authenticate with Kiro and save credentials locally |
| `claude2kiro run` | Launch Claude Code — attaches to a running proxy if one exists, else starts its own (`--no-attach` forces its own) |
| `claude2kiro remote` | Launch Claude Code connected to an already-running proxy (TUI or server) |
| `claude2kiro desktop` | Install/configure/launch Claude Desktop routed through the proxy (Windows) |
| `claude2kiro models [--json]` | List your account's live Kiro models with credit multipliers and limits (`--json` for scripts) |
| `claude2kiro update` | Download and switch to the latest released version |
| `claude2kiro doctor [--json] [--offline]` | Read-only health report: token (including whether an Enterprise login has a Kiro profile), live model catalogue, proxy, Claude Code and Desktop routing, request settings |
| `claude2kiro agents [session]` | Per-subagent stats (turns, ingested tokens, throughput) from local Claude Code transcripts |
| `claude2kiro export [--show-token]` | Print env vars that point a shell at the proxy (proxy key by default; `--show-token` prints the Kiro token) |
| `claude2kiro logout` | Remove saved credentials |
| `claude2kiro server [port]` | Run only the headless proxy for advanced/manual setups |

## Docs

- [Installation](docs/INSTALLATION.md)
- [Usage](docs/USAGE.md)
- [Winget](docs/WINGET.md)
- [Protocol translation](docs/PROTOCOL_TRANSLATION.md)
- [Anthropic SSE format](docs/ANTHROPIC_SSE_FORMAT.md)
- [CodeWhisperer binary format](docs/CODEWHISPERER_BINARY_FORMAT.md)
- [Task time and model choice (2026-11-19)](docs/benchmarks/2026-11-19-task-time-and-model-choice.md)

## Adoption

Claude2Kiro is useful if you:

- already pay for **Kiro** and want to use **Claude Code** with it
- want a local **Anthropic-compatible endpoint** for tools that speak the Messages API
- want a simpler install and update path than building from source

### Proxy modes

| Mode | Command | Proxy lifecycle | Multi-session |
|---|---|---|---|
| **Run** | `claude2kiro run` | Attaches to a running proxy if one exists; otherwise its own proxy, stopped with Claude Code | Auto-shares a running proxy |
| **Dashboard** | `claude2kiro` | Persistent — managed from the TUI | Shared via `claude2kiro run` / `remote` |
| **Server** | `claude2kiro server [port]` | Persistent — runs until stopped (Ctrl+C) | Shared via `claude2kiro run` / `remote` |

**Run** is the simplest option. If a proxy is already running (TUI or server), `run` attaches to it — the same as `claude2kiro remote`, so a TUI you keep open is reused by every `run` from any terminal. When no proxy is running, `run` starts a self-contained one on a random port, launches Claude Code, and tears that proxy down on exit. Use `claude2kiro run --no-attach` to always start a dedicated proxy regardless.

**Dashboard and server** both start a persistent proxy on a fixed port (default 8080). Additional Claude Code sessions attach automatically via `claude2kiro run`, or explicitly with `claude2kiro remote`. All requests are logged to the same files on disk.

The proxy keeps no session data: it reads the auth token from disk on every request (a short-lived cache is checked against the file each time) and holds only the identity failover state in memory. This means you can freely switch between dashboard and server mode on the same port without affecting connected clients. Only a request that is actively streaming at the exact moment of the switch would need to retry.

### Streaming

Kiro ends a response it has sent nothing on for about 240 seconds, and it sends a tool call's input only when the call is complete, so a large file written in one `Write` call can be cut; a tool call can also hit the model's output limit. The proxy never passes an incomplete tool call to Claude Code. It recovers the response the way Kiro's own client does: it answers the cut call with a failed tool result that tells the model to write the file in smaller pieces, asks Kiro again in the same conversation, and streams the new answer as the rest of the same message (at most 3 times per response; `advanced.interrupted_tool_recovery`, on by default). Details in [docs/USAGE.md](docs/USAGE.md).

Streaming responses are forwarded as Kiro produces them. While Kiro is silent (it can take minutes before the first byte on a long step) the proxy sends a `ping` every `network.stream_keepalive_interval` (default 15s, `0` turns the pings off; editable in the settings screen), so the client does not give up and resend the request. If the client disconnects, the proxy cancels the request to Kiro and frees its concurrency slot. Details in [docs/PROTOCOL_TRANSLATION.md](docs/PROTOCOL_TRANSLATION.md).

### Endpoints and tool search

The proxy serves `POST /v1/messages`, `POST /v1/messages/count_tokens` (a local estimate that costs no credits), `GET /v1/models` and `GET /health`.

Tools that Claude Code defers are sent to Kiro only once the model loads them with `ToolSearch` (`advanced.tool_search`, on by default). Details in [docs/USAGE.md](docs/USAGE.md).

## License

MIT
