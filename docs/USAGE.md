# Usage

## Quick start

```bash
claude2kiro
```

This opens the interactive TUI, which is the easiest way to use Claude2Kiro.

You can also use the direct command flow:

```bash
claude2kiro login
claude2kiro run
```

## Core commands

### `claude2kiro`

Launches the interactive TUI.

From there you can:
- log in to Kiro
- start the proxy
- inspect sessions and logs
- open settings
- launch Claude Code

<p align="center">
  <img src="images/proxy-session-dashboard.png" alt="Claude2Kiro interactive TUI dashboard" width="900" />
</p>

### `claude2kiro login`

Opens the browser-based login flow and stores your Kiro credentials locally.

Supported login methods:
- GitHub
- Google
- AWS Builder ID
- Enterprise Identity Center

Examples:

```bash
claude2kiro login github
claude2kiro login google
claude2kiro login builderid
claude2kiro login idc d5
claude2kiro login idc my-company
```

GitHub and Google use Kiro's device authorization: the terminal prints a short code and an
`app.kiro.dev` link, you approve the code in the browser, and the login finishes on its own
(no local callback port is involved).

Enterprise Identity Center signs in as whoever the browser is already signed in to at
the portal. When the login ends, claude2kiro asks Kiro which profile that identity has.
If it has none (no Kiro subscription assigned, or the browser held another account), the
login still succeeds and saves the token, and prints a `Warning:` that says so. If the
account was the wrong one, sign out of the portal in the browser and run
`claude2kiro logout && claude2kiro login`. If the subscription is missing, ask an admin
to assign it; once it is assigned, `claude2kiro refresh` is enough. A warning that
discovery failed (status and answer from Kiro) is not "no profile": run
`claude2kiro refresh` to try again.

`--no-browser` prints the sign-in URL instead of opening the default browser, so a second
identity can be signed in from a private window while the default browser holds the first
one's session. Set `CLAUDE2KIRO_PROFILE=<name>` to keep that identity's token, login
config and credit history under their own file names:

```bash
CLAUDE2KIRO_PROFILE=agentes claude2kiro login --no-browser idc d5
```

### `claude2kiro run`

Starts the local proxy and launches Claude Code through it.

This is the main day-to-day command.

It:
- starts the proxy
- prepares the Claude Code environment
- installs or refreshes the local plugin
- launches Claude Code using your Kiro-backed access

Arguments after `run` go to Claude Code unchanged, so `claude2kiro run --resume <session-id>`
resumes a previous Claude Code session. The resume-first spelling
`claude2kiro --resume <session-id> run [claude args...]` is accepted too and means the same.

<p align="center">
  <img src="images/claude-code-using-proxy-light.png" alt="Claude Code running through Claude2Kiro" width="900" />
</p>

When launched this way, Claude Code shows that the session is powered by **Kiro via claude2kiro proxy**.

It also installs the local **kiro-proxy** plugin so you can use these slash commands inside Claude Code:
- `/kiro-proxy:status`
- `/kiro-proxy:credits`
- `/kiro-proxy:logs`
- `/kiro-proxy:models`
- `/kiro-proxy:config`
- `/kiro-proxy:doctor`

### Choosing a model

Claude Code's `/model` dialog only lists the models built into your Claude Code
binary — it does not query the proxy. On an older Claude Code build the newest
models are simply missing from that dialog (Homebrew in particular lags behind;
prefer the native installer from <https://claude.ai/install.sh> and keep Claude
Code updated).

Every model Kiro exposes works regardless of what the dialog shows:

- **in-session**: type `/model claude-opus-4-8` (any id from `/kiro-proxy:models`,
  Anthropic-style `claude-opus-4-8` or Kiro-style `claude-opus-4.8`)
- **at launch**: `claude2kiro run --model claude-opus-4-8`
- **via env**: `ANTHROPIC_MODEL=claude-opus-4-8 claude2kiro run`
- **as default**: set `"model": "claude-opus-4-8"` in `~/.claude/settings.json`

Run `claude2kiro models` (CLI) or `/kiro-proxy:models` (inside Claude Code) to
see the live list with credit multipliers. `claude2kiro models --json` prints the
same list as JSON.

Being logged into claude.ai when you **launch** `claude2kiro run` is fine: with
the proxy environment set, requests go through the proxy and are served by
Kiro. Login state at launch only changes which entries the `/model` dialog
shows.

What you must **not** do is run `/login` (or log out and back in) *inside* a
claude2kiro session. Choosing "Claude account with subscription" there switches
the session out of API mode — from that point requests go directly to Anthropic
on your subscription, bypassing Kiro entirely. If that happens, exit Claude
Code and relaunch with `claude2kiro run` to get back on Kiro billing.

#### No Claude account needed — but Kiro model lists are per-account

claude2kiro does **not** require a Claude/Anthropic account or subscription:
Claude Code runs in API mode against the local proxy. Without a claude.ai
login the `/model` dialog just shows fewer entries — switching by id
(`/model <id>`) works the same.

Kiro, however, exposes models **per account and plan**: `claude2kiro models`
(or `/kiro-proxy:models`) shows the list for *your* account, and a model
missing from that list is rejected by Kiro even though the proxy forwards it.
When the proxy has to resolve a generic model id (like a bare `opus` alias),
it picks the highest version *your* account offers — which is why an account
without preview models lands on Opus 4.6.

The proxy keeps that list for 10 minutes. When fetching it fails
(`ListAvailableModels` unreachable), the proxy keeps using the last list it
got, or the build-time model table when it never got one, and does not try
again for 30 seconds, so requests do not each wait for a failing fetch. Moving
to another identity fetches the list again at once.

Quick checks:

- **Which model is the session on?** The statusline shows the id Claude Code
  sends; `curl -s "$ANTHROPIC_BASE_URL/resolve?model=<id>"` (inside a session)
  or `claude2kiro resolve <id>` shows the Kiro model that serves it and
  whether your account has it (`in_live_catalog`).
- **Does it actually respond?** `claude2kiro test "Reply with OK" <kiro-id>`
  sends a real request (uses a fraction of a credit).

If Claude Code's input freezes after `/model <id>` (Esc once or twice
recovers), update Claude Code — Homebrew lags several versions behind; use
the native installer from <https://claude.ai/install.sh>.

### `claude2kiro update`

Downloads the latest release and switches the launcher to the new version.

Use this when you want to upgrade without reinstalling manually.

## Full command list

| Command | Description |
|---|---|
| `claude2kiro` | Launch the interactive TUI |
| `claude2kiro login` | Open the browser-based login flow |
| `claude2kiro read` | Show saved token information |
| `claude2kiro refresh` | Refresh the current token. For an Enterprise (IdC) token with no saved Kiro profile it asks Kiro for the profile once more and prints a `Warning:` with the reason if the identity still has none |
| `claude2kiro export [--show-token]` | Print environment variables for manual proxy usage (see below) |
| `claude2kiro claude` | Configure Claude Code globally |
| `claude2kiro run [args...]` | Start proxy and launch Claude Code (installs Claude Code if missing) |
| `claude2kiro remote [args...]` | Launch Claude Code against an already-running proxy |
| `claude2kiro desktop` | Windows: install/configure/launch Claude Desktop routed through the proxy |
| `claude2kiro server [port]` | Run the proxy without launching Claude Code |
| `claude2kiro credits [--web\|--all]` | Show credit usage (`--web` opens the live dashboard, `--all` lists every identity in failover order) |
| `claude2kiro update` | Download the latest release |
| `claude2kiro doctor [--json] [--offline]` | Read-only health report (see [Troubleshooting](#claude2kiro-doctor)) |
| `claude2kiro logout` | Remove saved credentials |

### `claude2kiro export`

Prints the variables that point a shell at a running proxy. The API key it prints is the
proxy key `claude2kiro`: the proxy signs each request with your Kiro token itself and does
not read the client's key, so your access token never needs to be on screen or in shell
history. On Linux and macOS the output can go straight to `eval`:

```bash
eval "$(claude2kiro export)"
```

`claude2kiro export --show-token` prints the Kiro access token as the API key instead, for
tools that want the real token. Treat that output as a secret.

### What `claude2kiro desktop` configures

It writes the gateway entry of Claude Desktop and keeps every other key the entry
already has. It also turns on, unless the entry sets them, the built-in browser,
desktop extensions and adding plugin marketplaces and plugins
(`builtinBrowserEnabled`, `isDesktopExtensionEnabled`,
`userPluginMarketplacesEnabled`, `userPluginUploadsEnabled`). To turn one off,
set it to `false` in the entry. A configuration file that is not valid JSON is
left as it is and the command stops.

The entry points Desktop at `http://localhost:<port>/desktop` and lists every model
of your Kiro account in `inferenceModels`, labelled with its name and Kiro id, with
`modelDiscoveryEnabled` on. Under `/desktop` the proxy serves `GET /v1/models` with
those models and accepts `/v1/messages` and `/v1/messages/count_tokens`. Desktop only
accepts model ids it recognizes, so a model whose id does not start with `claude-`
gets a stable alias (`claude-kiro-<hash>`), and the proxy sends the real Kiro id
upstream. The system prompt line that names the model is rewritten to the real
model name and Kiro id, so the model answers truthfully about itself. The list is
read from the running proxy when you run `claude2kiro desktop`; run it again after
Kiro adds models. When Kiro's model list cannot be fetched, `/desktop/v1/models`
lists the curated static models, as `/v1/models` does. When the proxy already
running on the port is an older version without `/desktop`, the command says so,
points Desktop at the plain routes and still launches it; restart the proxy on the
current version and run `claude2kiro desktop` again to get the full model list.

`claude2kiro disable` removes only its own entry. If the entry holds settings you
added, it is saved as `<id>.removed.json` next to it. The copied MCP servers stay
in the gateway profile.

With Desktop closed it copies the local MCP servers of your claude.ai profile
(`mcpServers` in `%APPDATA%\Claude\claude_desktop_config.json`, or the Store
package's copy if it is newer) to the gateway profile. A server
the gateway profile already has is not replaced. Code sessions use the plugins
and skills of `~/.claude` in both modes.

## Update flow

If installed via the quick installers, Claude2Kiro uses a launcher plus a versioned binary.

- launcher: `~/.local/bin/claude2kiro` or `%USERPROFILE%\.local\bin\claude2kiro.exe`
- app: `~/.claude2kiro/bin/claude2kiro-X.Y.Z` or `%USERPROFILE%\.claude2kiro\bin\claude2kiro-X.Y.Z.exe`

`claude2kiro update` downloads a new versioned binary and switches `current.txt` to it.

## Configuration

Settings are saved in `~/.claude2kiro/config.yaml`; a process started with
`CLAUDE2KIRO_PROFILE=<name>` reads `~/.claude2kiro/config.<name>.yaml` instead when that
file exists (and always saves there). You can edit them directly, or press `p` (Settings)
in the TUI dashboard.

Failover between Kiro identities lives here too. Once a second identity is logged in,
list it in the config file the proxy actually reads and the proxy switches to it on its
own when the active pool answers `402 MONTHLY_REQUEST_COUNT` (sticky until the proxy is
restarted; `""` names the unnamed profile):

```yaml
auth:
  fallback_profiles: [agentes]
```

Some useful settings:
- **Auto-Start Server**: automatically start the proxy server when the app is launched.
- **Debug Mode**: save raw request and response data to `~/.claude2kiro/debug/` for troubleshooting.

### Experimental credit controls

These reduce the tokens Kiro ingests per request. Defaults are conservative
(full history, full tools) — change them only after reading
`docs/benchmarks/2026-06-30-credit-reduction.md`, since aggressive modes can
change model behavior:

| Setting | Values | Effect |
|---|---|---|
| `advanced.history_mode` | `full` (default), `recent`, `current_only` | How much conversation history is resent. `recent` keeps the last `history_recent_turns` turns; `current_only` relies on the stable `conversationId` session. Required tool-use/tool-result pairs are always preserved. |
| `advanced.history_recent_turns` | int (default 4) | Turns kept when `history_mode=recent`. |
| `advanced.tool_mode` | `full` (default), `compact`, `none_text` | `compact` trims long tool descriptions to `tool_compact_max_chars`; `none_text` removes tool definitions and converts past tool calls to text. |
| `advanced.tool_compact_max_chars` | int (default 1024) | Description cap for `tool_mode=compact`. |
| `advanced.aggressive_cache_points` | bool (default false) | Insert a `cachePoint` after tool definitions even when Claude Code sent no `cache_control`. |

Benchmarked locally (see the benchmark doc): `none_text` cut credits ~68% on
no-tool suites; `aggressive_cache_points` cut ~34-36% on both suites.

### Thinking

| Setting | Values | Effect |
|---|---|---|
| `advanced.thinking_mode` | `client` (default), `backend` | `client` sends the thinking the client asked for: off when it sent no `thinking` field (as Claude Code started by `claude2kiro run` does), adaptive when it asked for thinking, and only when the model's catalog schema allows that value. `backend` sends no `thinking` field, so Kiro applies its default, adaptive thinking on. Unknown values count as `client`. |
| `advanced.reasoning_history_max_bytes` | int (default 4194304) | The proxy keeps the model's signed reasoning in memory and gives it back to Kiro in the history of later turns of the same model, newest turns first, up to this many bytes per request. `0` turns it off. Lost on restart. |
| `advanced.reasoning_history_max_blocks` | int (default 0) | Caps how many earlier turns carry their reasoning, newest first, on top of the byte cap. `0` means no limit. Meant for measurements (for example `1`, newest only); the default is unchanged. |

Thinking changes speed and cost a lot. On one agent step of 91k input tokens,
Opus 5.5 with adaptive thinking took 329 s and 8.26 credits; Opus 4.8 with
thinking off took 13.2 s and 0.86 credits, Sonnet 5 with thinking off 5.2 s and
0.43 credits. Opus 5.5 and Sonnet 5.5 cannot turn thinking off, so they keep it
in both modes.

The reasoning given back changes cost too. On a second turn of that step with
`auto`, the request without the earlier reasoning took 290 s and 4.22 credits
and the model planned again; with it, 44.5 s and 1.36 credits. Details in
[PROTOCOL_TRANSLATION.md](PROTOCOL_TRANSLATION.md).

### Interrupted responses (Kiro's 240-second limit)

Kiro ends a response it has sent nothing on for about 240 seconds, and it sends
a tool call's input only once the model has finished writing it, so a large file
written in one `Write` call can take longer than that and never arrive. A tool
call can also stop at the model's output limit (`MAX_TOKENS`). The proxy handles
both the way Kiro's own client does:

- It holds every tool call until the response has ended (text streams as it
  arrives), so Claude Code never receives an incomplete tool call.
- Interrupted before any tool call started: it sends the same request again
  after about half a second (a cut request is not charged). If text already
  reached Claude Code, it asks Kiro to continue from that text instead. Logged as
  `[WRN] Interrupted response ... path 1` (same request) or `path 2`.
- Interrupted inside a tool call, or stopped at the output limit inside one: it
  answers that call with a failed tool result saying the call was not executed
  and how to split the work (`Write` for the first part, at most about 50 lines,
  then several small `Edit` calls), asks Kiro again in the same conversation and
  streams the new answer to Claude Code as the rest of the same message. Logged
  as `[WRN] Interrupted response ... path 2`.
- At most 3 recoveries per response. After that, or with the switch off, the
  response fails with an error that says what happened. Logged as
  `[ERR] Interrupted response ... path 3`.

The failed call and its tool result go to Kiro only: Claude Code never receives
them and they are not in its transcript. So that Kiro sees a consistent
conversation, the proxy keeps that exchange in memory (per conversation, at most
256 responses and 16 MiB, six hours, lost on restart) and puts it back into the history of
every later request, before the message Claude Code recorded for that response.

| Setting | Values | Effect |
|---|---|---|
| `advanced.interrupted_tool_recovery` | bool (default true) | The recovery above. `false`: an interrupted response fails as an error. An idle cut or a call cut by the output limit gets an error Claude Code does not resend, since sending it again would end the same way; another broken stream stays retryable. |
| `network.backend_idle_cut_after` | duration (default `230s`) | Backend silence after which a broken response is reported as Kiro's idle cut in the log and the error. |

### Tool search

Claude Code can defer tools, usually the ones of MCP servers: it lists them by
name and the model loads the ones it needs with the `ToolSearch` tool. The proxy
sends a deferred tool to Kiro only once a `ToolSearch` result named it or the
model called it. Requests are smaller, and the limit of
`network.max_tools_per_request` tools (default 85) counts only the tools in use.
The `Request` log line shows how many were left out as `deferredTools=N`.

| Setting | Values | Effect |
|---|---|---|
| `advanced.tool_search` | bool (default true) | The filter above. `false`: every tool goes to Kiro with its full definition, and the ones past the limit are dropped. |

### Web search and other server tools

Anthropic runs some tools on its own servers: web search, web fetch and code
execution. Kiro has its own web search, and the proxy uses it for Claude Code's
WebSearch: it needs no key or account beyond the Kiro login. Web fetch and code
execution are not available and get a `400` that names the tool. A request that
also has other tools is served without the server tool, and the log says which
one was left out (`Server tools dropped from the request: web_fetch`).
With `advanced.anthropic_direct` on, Anthropic runs them as usual.

### Token usage and counting

The `input_tokens` Claude Code receives at the end of a response are the context
percentage Kiro sends times the model's input limit in the catalog. When Kiro
sends no percentage the proxy estimates them from the size of the request.
`output_tokens` are always an estimate, and the two cache fields are always 0
because Kiro does not report cache use.

Kiro's percentage is relative to that catalog limit. Measured on 2026-12-24 with
one real request to `auto` (limit 1,000,000): a 110,944-byte request came back
with a `contextPct` of 4.314 (rounded), 43,140 tokens, where the size estimate
gave 27,736. The two are not expected to match: the estimate counts bytes / 4 and
ran about a third low. To repeat the check, compare `contextPct=` on the `Parser`
log line with `approxInputTokens=` on the `Request` line. A percentage above 100
is capped at the model's limit, and one of 0 or less falls back to the estimate.

`POST /v1/messages/count_tokens` returns an estimate from the size of the
request, without the deferred and server tools Kiro would not receive. It does
not contact Kiro and costs no credits. With `advanced.anthropic_direct` on, Anthropic
answers it instead.

A request over 256 MB is refused with a `413` (`request_too_large`). One that is
not valid, such as a body that does not parse, gets a `400`
(`invalid_request_error`). Both are JSON errors in Anthropic's format.

When a conversation exceeds Kiro's input limit the error is exactly
`prompt is too long: N tokens > M maximum`, which Claude Code recognizes and
uses to decide how much to trim. `N` is an estimate from the size of the request
and `M` the model's limit in the catalog. If the error reaches you, run
`/compact` or `/clear` and retry; removing unused MCP servers also makes every
request smaller. The proxy's log repeats this advice on the error line.

An error that a retry cannot fix (context exceeded, unknown model, invalid
request, access denied or another refusal by Kiro, rejected reasoning signature,
no credits left, an interrupted response that could not be recovered) is an HTTP `400` and shows as
`400` in the dashboard, with and without streaming. If a stream had already
started, a keepalive ping included, the error arrives inside it and the
dashboard shows `200`. The same errors apply when Kiro rejects the request that
recovers an interrupted response.

From a browser, only Claude Desktop (`app://localhost`) and pages served from
`localhost`, `127.0.0.1` or `[::1]`, on any valid port, can use the proxy. A request
from any other page gets a `403` (`permission_error`), so a site you visit cannot
spend your credits. Claude Code, curl and the SDKs send no `Origin` header and
are not affected.

Every client has to call the proxy as `localhost`, `127.0.0.1` or `[::1]`. A
request to any other host name, such as an entry in your hosts file or
`host.docker.internal`, gets a `403` that names the host.

An error message quotes up to 500 bytes of Kiro's answer, and none of it when the
answer is not a JSON object, such as the page of a corporate firewall. The proxy's
log has the whole answer. A `403` like that, or an empty one, is treated as
temporary, so the client may retry it; a `403` that Kiro explains is final. If the
token expires while an interrupted
response is being recovered, the proxy renews it and continues.

The live web dashboard (`claude2kiro credits --web`) charts credit history,
burn rate, and projected runout from samples recorded every 15 minutes while
the proxy runs.

### Auto mode

Kiro does not run the safety review that Claude Code's auto mode asks the
provider for. The proxy accepts those requests and answers without a review
result, and Claude Code checks the actions itself for the rest of the session.
According to Anthropic's documentation that local check ends on 2027-02-16; from
then on, actions that need a review wait for your approval or are refused.

### Request headers in the log

The proxy log (`~/.claude2kiro/logs/<date>.log`) has one `[REQ]` line for each request
to `/v1/messages` and `/v1/messages/count_tokens`. After the path and before the body,
that line shows four headers of the request:

| Field | Header |
|---|---|
| `beta=` | `anthropic-beta` |
| `origin=` | `Origin` |
| `host=` | `Host` |
| `ua=` | `User-Agent` |

```text
[2026-12-29 10:00:01.000] [REQ] ["aaaa0001":000001] "auto" POST /v1/messages beta="per-turn-control-2026-07-01" origin="app://localhost" host="localhost:8080" ua="..." | @size:80@{"model":...
```

A header the client did not send is left out. The client chooses these values, the model
and the session, so all of them are quoted, with control characters and the vertical bar
escaped (`\n`, `\x7c`). `beta=` is cut at 2000 bytes and the rest at 300; a value that was
cut ends with `… (cut)`. The headers that carry credentials, `authorization` and
`x-api-key`, are never logged. The request details in the TUI show the same fields under
`Headers`. The TUI also reads older logs, where the model and the session have no quotes.

A proxy that logs these headers declares the `request-log-headers` capability. For the
installed binary it is in `capabilities`, in the output of `claude2kiro doctor --json`. For
the proxy that is running, it is in the `X-Claude2Kiro-Capabilities` header of
`GET /health`.

### Measuring Claude Desktop in gateway mode

`scripts/medir-desktop-gateway.ps1` switches Claude Desktop to the Kiro profile, walks you
through a list of 18 checks, saves your answers with the logs of Desktop and the proxy,
and switches back to the previous profile. Its messages are in Spanish. It needs Windows,
PowerShell 7, the `claude-perfil.exe` selector and an installed proxy that logs the
headers of the previous section. The spec, in Spanish, is
[medicion-desktop.md](specs/medicion-desktop.md).

Before it changes anything, it checks that the requests will be logged with their headers.
If a check fails, it stops without changes:

- The proxy the selector would start declares `request-log-headers`. The script looks for
  it where the selector does: `CLAUDE2KIRO_EXE` if it is a file,
  `%USERPROFILE%\.local\bin\claude2kiro-proxy.exe`, and the absolute folders of `PATH`. The
  message names the binary it inspected. If there is none, or it is too old, the message
  has the command that builds and installs the one from `main`. That command needs `git` and
  `go`. It builds in a new clone in the temp folder, which you can delete afterwards, and
  keeps the old binary next to the new one. If the binary does not answer in 30 seconds, the
  message asks you to run the script again.
- The proxy that already answers on the profile's port, if any, declares it too, because
  the selector would use that one. If it is too old, the message names the port. Whoever
  started it has to stop it: the script does not stop processes.

Run it from a console of your own. Desktop has to be closed, and that ends the sessions
that live inside it.

```powershell
pwsh -File scripts\medir-desktop-gateway.ps1 -SoloVerificar  # checks that all is ready, changes nothing
pwsh -File scripts\medir-desktop-gateway.ps1 -Simulado       # goes through the steps without touching anything real
pwsh -File scripts\medir-desktop-gateway.ps1                 # the measurement
```

| Parameter | Default | What it is |
|---|---|---|
| `-PerfilKiro` | `kiro-default` | Profile to measure |
| `-PerfilVuelta` | the active profile at the start | Profile to go back to |
| `-Salida` | `%USERPROFILE%\.claude2kiro\mediciones\<yyyy-mm-dd-hhmm>` | Folder for the results |

The script never closes Desktop: it asks you to quit it from the tray and waits. If you
stop it with `Ctrl+C` after the profile changed, it goes back to the previous one and saves
the answers so far. Desktop has to be closed for that, so it asks again; `Q` stops the
wait, and the script shows the command to go back by hand. While the selector goes back,
`Ctrl+C` does nothing, and the script says so. Closing the console window ends
the script without going back, so it also shows that command before it changes the profile.

The script stops waiting for the selector after 180 seconds when it changes the profile, and
after 30 when it reads the state, with a countdown on screen. It does not stop the
selector, which can still be working. It then says that the profile can be either one, and
shows the command that reads the state and the one that goes back.

The results folder has `resultado.md`, with the table of answers, `proxy-resumen.txt`, with
the headers and the refused requests counted, the part of each log written during the
measurement, and the state of the selector before and after. If the start of a log was
lost because the program replaced the file, `resultado.md` says so.

Do not share that folder. All the proxies on the machine write to the same log, so
`proxy.log` has the full conversations of every session that used Kiro meanwhile, with
what those sessions read from files and commands. `ua=` does not tell them apart safely:
the Code tab of Desktop runs Claude Code too. In the two files taken from Desktop's log,
the script hides the values of key and token fields, the values of header lists, the user
and password of a URL, and whatever looks like a token.

To run the tests of the script, which CI also runs on Windows:

```powershell
pwsh -NoProfile -File scripts\medir-desktop-gateway.Tests.ps1
```

## Troubleshooting

### `claude2kiro doctor`

Start here when something does not work. `doctor` prints one line per check and
changes nothing: it does not refresh the token, write any file or send a model
request.

```bash
claude2kiro doctor            # text report
claude2kiro doctor --json     # the same report as JSON, to attach to a bug report
claude2kiro doctor --offline  # skip the network calls to Kiro
```

| Check | What it looks at |
|---|---|
| Config | Which config file the active profile reads, and whether it parses |
| Kiro token | Token file of the active profile: auth method, provider, region, whether a profile ARN and a refresh token are present, time left on the access token. An Enterprise (IdC) token with no saved profile is a `WARN`; when the access token is known to be live, doctor also calls `ListAvailableProfiles` (read only) and says whether the list was empty, how many profiles it holds, or why the call failed. `--offline` skips that call |
| Fallback `<name>` | The token of each profile in `auth.fallback_profiles` |
| Model catalogue | Calls `ListAvailableModels` (costs no credits) with the token as it is on disk; reports how many models the account has and whether `auto` is among them. An Enterprise (IdC) answer that means "no profile" (`400 Invalid profileArn` with no saved profile, or `403 Invalid token` with a live token and a saved profile) is explained in words, with Kiro's raw answer kept at the end |
| Proxy | The profile's port file and the proxy's `/health`, the same way `run` decides to attach; reports a stale port file or a proxy of another profile |
| Claude Code | Where the `claude` CLI is, and any persistent routing (`settings.json` env, the kiro-proxy plugin, the proxy account in `.claude.json`) |
| Claude Desktop | Whether the gateway config written by `claude2kiro desktop` is present (Windows) |
| Request settings | `history_mode`, `tool_mode`, thinking mode and the other settings that change what is sent to Kiro, with any value changed from the default |

Each line is `OK`, `WARN` or `ERROR`. The command exits with status 1 when any
check is `ERROR` (for example no token), so a script can use it as a health
check. Token values, the profile ARN and API keys are never printed, in the report
or in any error message; they are reported as present or absent. An access token
whose expiry is missing or unreadable is not treated as live, so doctor does not
conclude "no profile" or "no access" from it.

Inside Claude Code, `/kiro-proxy:doctor` runs the same report.

### Token file not found

Run:

```bash
claude2kiro login
```

### 403 Unauthorized

Your token may be expired. Try:

```bash
claude2kiro refresh
```

### Enterprise login: "no Kiro profile" or "no access to the saved Kiro profile"

These come from an Enterprise (IdC) identity that Kiro does not know as a subscriber.
Kiro's own answers (`400 Invalid profileArn.`, `403 Invalid token` with a token that has
not expired) do not name the cause, so `claude2kiro doctor`, `claude2kiro credits` and the
menu translate them:

- "This token has no Kiro profile": the identity has no subscription, or its profile could
  not be discovered.
- "This identity has no access to the saved Kiro profile": the subscription is missing, or
  you signed in with another account than the one the saved profile belongs to.

If the subscription is missing, ask an admin to assign it. Once it is assigned,
`claude2kiro refresh` is enough. If the browser held another account, sign out of the
portal there and run `claude2kiro logout && claude2kiro login`. The menu shows a one-line
summary; `claude2kiro doctor` shows the full text and Kiro's raw answer.

### Claude Code not found

`claude2kiro run` offers to install Claude Code automatically (winget on
Windows, Anthropic's install script elsewhere, npm as fallback). If the
install just finished and `claude` still isn't visible, open a new terminal
and re-run:

```bash
claude2kiro run
```
