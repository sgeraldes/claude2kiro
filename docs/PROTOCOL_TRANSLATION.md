# Protocol Translation: Anthropic API ↔ CodeWhisperer API

This document explains why Claude2Kiro needs to translate between two different API protocols and how the translation works.

## Overview

Claude Code and Kiro/CodeWhisperer use completely different API formats. The proxy acts as a **protocol translator** - not a modifier of content, but a converter between incompatible formats.

## The Two Protocols

### Anthropic Messages API (Claude Code)

**Endpoint:** `POST /v1/messages`

**Request Format:**
```json
{
  "model": "claude-sonnet-4-20250514",
  "messages": [
    {"role": "user", "content": "Hello"},
    {"role": "assistant", "content": "Hi there"}
  ],
  "tools": [
    {"name": "Bash", "description": "...", "input_schema": {...}}
  ],
  "max_tokens": 4096,
  "stream": true
}
```

**Response Format:** Server-Sent Events (SSE)
```
event: message_start
data: {"type": "message_start", "message": {"id": "msg_...", "role": "assistant"}}

event: content_block_start
data: {"type": "content_block_start", "index": 0, "content_block": {"type": "text"}}

event: content_block_delta
data: {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "Hello"}}

event: content_block_stop
data: {"type": "content_block_stop", "index": 0}

event: message_delta
data: {"type": "message_delta", "delta": {"stop_reason": "end_turn"}}

event: message_stop
data: {"type": "message_stop"}
```

### CodeWhisperer API (Kiro)

**Endpoint:** `POST https://codewhisperer.us-east-1.amazonaws.com/generateAssistantResponse`

**Request Format:**
```json
{
  "conversationState": {
    "currentMessage": {
      "userInputMessage": {
        "content": "Hello",
        "userInputMessageContext": {
          "envState": {
            "operatingSystem": "windows",
            "currentWorkingDirectory": "G:\\Code\\Claude2Kiro"
          },
          "tools": [...]
        }
      }
    },
    "chatTriggerType": "MANUAL",
    "agentTaskType": "vibe",
    "conversationId": "session-derived-uuid",
    "customizationArn": "arn:aws:codewhisperer:..."
  },
  "profileArn": "arn:aws:codewhisperer:us-east-1:...",
  "additionalModelRequestFields": {
    "thinking": {"type": "disabled"},
    "output_config": {"effort": "medium"},
    "max_tokens": 64000
  }
}
```

Each key of `additionalModelRequestFields` is sent only when the model's catalog
schema declares it. When none applies the whole object is left out.

**Response Format:** Binary Event Stream
```
┌─────────────┬──────────────┬─────────────┬─────────────┬──────────┐
│ Total len   │ Header len   │ Headers     │ Payload     │ CRC32    │
│ (4 bytes)   │ (4 bytes)    │ (variable)  │ (variable)  │ (4 bytes)│
│ Big Endian  │ Big Endian   │             │ JSON        │          │
└─────────────┴──────────────┴─────────────┴─────────────┴──────────┘
```

**Event Types in Binary Stream:**
- `assistantResponseEvent` - Text content: `{"content": "Hello", "stop": false}`
- `toolUseEvent` - Tool calls: `{"name": "Bash", "toolUseId": "tooluse_...", "input": "{...}"}`
- `reasoningContentEvent` - The model's reasoning: `{"text": "..."}`, then `{"signature": "..."}`, or `{"redactedContent": "..."}`
- A stop frame - Why the model stopped: `{"stopReason": "TOOL_USE"}` (also `END_TURN`, `MAX_TOKENS`, `STOP_SEQUENCE`)
- `meteringEvent` - Usage tracking: `{"unit": "credit", "usage": 0.79}`
- `contextUsageEvent` - Context info: `{"contextUsagePercentage": 23.24}`

The parser tells frames apart by their payload keys; it does not read the frame
headers.

## Key Differences

| Aspect | Anthropic API | CodeWhisperer API |
|--------|---------------|-------------------|
| Transport | SSE (text) | Binary event stream |
| Content indexing | Explicit `index` field required | No indices |
| Tool format | Separate `content_block_start` + deltas | Combined events |
| Stop signaling | Single `message_delta` at end | Per-tool stop flags |
| Message structure | Flat messages array | Nested conversation state |

## Translation Process

### Request Translation (main.go: `buildCodeWhispererRequest`)

1. Extract messages from Anthropic format (see Request forms below)
2. Convert to CodeWhisperer conversation history
3. Map model names (e.g., `claude-sonnet-4-20250514` → `CLAUDE_SONNET_4_20250514_V1_0`)
4. Leave out the server tools (see Server tools below) and the tools the client
   has not loaded yet (see Tool search below), and transform the other
   definitions to CodeWhisperer format
5. Add current Kiro protocol fields (`agentTaskType`, `additionalModelRequestFields`
   with `thinking`, `output_config.effort` and `max_tokens`, and `envState` when
   Claude Code sends an `<env>` system block)
6. Add required AWS metadata (profileArn, customizationArn)

#### Request forms

The Anthropic API takes three fields as a string or as a list of blocks, and the
proxy accepts both forms of each:

- `system`. A string is the same as a list with one text block. An empty string
  is no system prompt. A text block may carry `cache_control`, which is ignored.
- `content` of a message.
- `content` of a `tool_result`, which can also be absent.

A body that does not parse, or that has no `model` or no `messages`, gets a `400`
with `Content-Type: application/json` and an Anthropic envelope of type
`invalid_request_error`. Nothing is sent to Kiro.

#### Thinking (`advanced.thinking_mode`)

Without a `thinking` field the backend applies its default, which is adaptive
thinking on. Claude Code launched by `claude2kiro run` has thinking disabled
(`CLAUDE_CODE_DISABLE_THINKING=1`) and sends no `thinking` field, which in the
Anthropic API means no thinking. On one real agent step of 91k input tokens,
Opus 5.5 with adaptive thinking took 329 s and 8.26 credits, while Opus 4.8 with
thinking disabled took 13.2 s and 0.86 credits. Lowering the effort did not
shorten the reasoning.

The setting `advanced.thinking_mode` decides what the proxy sends:

- `client` (default) translates the client's request. A request with no
  `thinking` field, or with `"type": "disabled"`, becomes
  `"thinking": {"type": "disabled"}` when the model's schema lists `disabled`.
  A request with `"type": "enabled"` or `"adaptive"` becomes
  `"thinking": {"type": "adaptive"}` when the schema lists `adaptive`. The
  budget tokens are not forwarded. When the schema does not list the value
  needed, nothing is sent: Opus 5.5 lists only `adaptive` and Sonnet 5.5
  lists `adaptive` and `between_tools`, so thinking cannot be turned off for
  them.
- `backend` never sends a `thinking` field, as the proxy did before this
  setting existed.

An unknown value counts as `client`. Models with no schema (`auto`, the 4.5
models, DeepSeek, MiniMax, GLM, Qwen), models whose schema has no `thinking`
property (GPT, Grok) and models the catalog does not list get no thinking
field in either mode.

#### max_tokens

In both modes, when the model's schema declares `max_tokens` and the client sent
a positive `max_tokens`, the proxy sends it clamped to the schema's `minimum` and
`maximum`. Claude Code sends 128000; Opus 5.5 accepts at most 64000, so it gets
64000.

### Response Translation (parser/sse_parser.go)

1. Parse binary frames (length headers, CRC)
2. Extract JSON payloads from each frame
3. Convert to Anthropic SSE events:
   - `assistantResponseEvent` with `content` → `content_block_delta` with `text_delta`
   - `toolUseEvent` start → `content_block_start` with `tool_use`
   - `toolUseEvent` with `input` → `content_block_delta` with `input_json_delta`
   - `toolUseEvent` with `stop: true` → `content_block_stop`
4. Give each content block its index in arrival order, as the stream translator
   does: a run of text takes the next index when it starts, each tool call the
   next index when first seen, and text after a tool starts a new block
5. Add single `message_delta` at the end

Reasoning frames (`text`, `signature`, `redactedContent`), `contextUsagePercentage`
and metering frames produce no client events and do not take a block index.
The context percentage goes into `usage` (see Usage below).
Reasoning is not forwarded to the client. The proxy counts its characters and
keeps it to give it back to the backend on later turns (see below).

#### Reasoning given back (`advanced.reasoning_history_max_bytes`)

The backend streams the model's reasoning: `{"text": "..."}` frames, then one
`{"signature": "..."}`, or a `{"redactedContent": "..."}` blob. For `auto` the
signature is an opaque envelope starting with `.KTR~~` of 140 to 180 KB; for
Claude models it is a base64 string of up to about 70 KB. The official Kiro
client sends the reasoning of earlier turns back inside the history, and the
proxy does the same:

```
assistantResponseMessage: { content, toolUses: [...], reasoningContent: X }
X is one of:
  { "reasoningText": { "text": "<reasoning text>", "signature": "<signature>" } }
  { "redactedContent": <the blob, in the JSON encoding it arrived in> }
```

Without it the model plans every turn from scratch. In a controlled second turn
of a real 91k-token agent step with model `auto`, the request without the
reasoning took 290 s, produced 36,815 reasoning characters, cost 4.22 credits
and made one trivial tool call. The same request with the reasoning took 44.5 s,
produced 55 reasoning characters, cost 1.36 credits and did the real work.

Claude Code runs with thinking disabled and never receives or sends thinking
blocks, so the client is not involved. Both translators keep the last
reasoning block of each response: text appended across frames, the latest
signature and the latest redacted blob. Reasoning that arrives after assistant
text or a tool call starts a new block that replaces the earlier one. A block
goes back only when it has text with a signature, or redacted content; unsigned
reasoning is dropped. When a block has both, the text and signature are sent.

After a successful response the proxy stores the block in memory. Every key
is scoped to the conversation: the full session id Claude Code sends in
`metadata.user_id` (the one the stable `conversationId` is derived from) plus
a fingerprint of the conversation's first message. Claude Code sends one
session id for a conversation and for every Task subagent it spawns, so the
session alone would let a parent and its subagent share keys.

The fingerprint is a SHA-256 hash of the role of `messages[0]` and its text,
truncated to its first 128 bits. Claude Code opens that message with
`<system-reminder>` blocks (instructions, a git status snapshot, an
attribution note) that can change between requests of one conversation, and
ends it with the prompt, which for a subagent is the task its parent wrote.
The hash therefore covers the text blocks joined with a space, with every
`<system-reminder>...</system-reminder>` span removed and whitespace collapsed
as for turn text. The spans are removed from the joined text, so a reminder
that opens in one block and closes in a later one is removed too. The result
is stable across a conversation's turns and differs between a parent and its
subagents. A first message that is all reminders hashes all its text; one
with no text at all hashes its JSON with `cache_control` removed, since the
client moves cache markers between requests. The proxy computes the
fingerprint once per request, when it builds the backend request: lookup (the
history's turns) and capture (storing the response) both use that value, and
a resend of the same request, without reasoning or to another identity, keeps
it. A later request computes it from its own `messages[0]`. When the client
compacts or rewrites the first message the fingerprint changes, and every
earlier entry of that conversation, text or tool keyed, becomes a miss: the
turns carry no reasoning and the model thinks again. It never gets another
conversation's reasoning.

- A response that emitted tool calls is stored under the conversation scope
  plus each `toolUseId`, and a history turn with tool calls is looked up by
  those keys only, never by its text.
- A response with no tool call is stored under a SHA-256 hash of the
  conversation scope, the turn's position and its assistant text. The text is the concatenation of
  the response's text frames, or of the turn's text blocks in a later
  request, with every run of whitespace collapsed to one space and the ends
  trimmed, so a turn the client sends back split into several blocks is still
  found. The position is the number of
  assistant messages in the request that produced the response; in a later
  request it is the turn's index among that request's assistant messages. Both
  count the client's `messages`, not the history sent to the backend, so a
  history mode that drops entries does not shift them. Two turns of one
  conversation that said the same thing therefore each get their own
  reasoning, and so do a parent and a subagent that said the same thing at
  the same position.
- A request with no session id (a client that sends no `metadata`) uses
  unscoped tool keys only (tool use ids are unique) and no fingerprint. Its
  text-only turns are neither stored nor looked up, so two clients without a
  session never share reasoning.

A response whose reasoning is not stored (unsigned, too large, or the feature
off) removes whatever an earlier response left under the same keys, so a turn
can only get reasoning that its own response produced. After the client
compacts a conversation the positions restart and the summarised turns are
gone: their entries are simply not found (a miss), and a new turn at a reused
position replaces the old entry when its response arrives. Two conversations
of one session whose first messages have the same text once the reminders are
removed (for example two subagents given the identical task) share a scope, as
two turns of one conversation would.

The entry records the Kiro model id of the request (`auto` for `auto`). The
store holds all sessions together, bounded to 128 MiB in total, and evicts the
least recently used entries first. It is not written to disk: after a restart
the next turn simply carries no reasoning and the model thinks again.

When the proxy builds a request, it looks up each assistant turn of the history
by the keys above and attaches `reasoningContent` only when the entry's model
id equals the current request's Kiro model id. It attaches newest turns first and skips any turn
whose reasoning would take the request past
`advanced.reasoning_history_max_bytes` (default 4194304, 4 MiB; text plus
signature or redacted bytes), then keeps trying older turns, so one oversized
block does not leave every older turn without its reasoning. `0` turns the feature off: nothing is kept and
nothing is attached. Turns a history mode drops carry nothing, and the cap only
counts turns that are sent. In `tool_mode: none_text` nothing is attached,
because that history holds tool calls as text, which is not what the reasoning
was signed with. A turn with no entry has no `reasoningContent` key at all.

If the backend answers 400 with reason `THINKING_SIGNATURE_INVALID` to a request
that carries reasoning, the proxy resends it once with every `reasoningContent`
removed, forgets the turns it had attached (only that request's entries:
the keys are scoped to its conversation) and logs one info line starting with
`THINKING_SIGNATURE_INVALID`. The resend does not count as a retry. A request
that carries no reasoning and still gets that reason is not resent; the client
gets a non-retryable error.

The request log line shows `reasoningAttached=<turns> reasoningBytes=<bytes>`.
When a response frame carries a `modelId`, the `Parser:` line ends with
`servedModel=<id>`, the last one seen; this is how to learn which model `auto`
picked.

#### Stop reason

The `message_delta` carries the stop reason the backend sent in its
`stopReason` frame: `END_TURN` becomes `end_turn`, `TOOL_USE` becomes
`tool_use`, `MAX_TOKENS` becomes `max_tokens` and `STOP_SEQUENCE` becomes
`stop_sequence`. When the frame is missing or holds another value the proxy
derives it as before: `tool_use` if the response used a tool, else `end_turn`.
Both the streaming and the non-streaming paths do this.

A model can spend its whole output budget on reasoning and stop with
`MAX_TOKENS` before writing anything. The proxy then answers a normal message
with one text block, `[Kiro stopped at the output limit before producing an
answer]`, and `stop_reason: "max_tokens"`, and logs an error line with the
reasoning size. A response with no content and any other stop reason is
answered as before (`[Error: No response received from backend]` when
streaming).

### Streaming (parser/stream.go, stream_keepalive.go)

A streaming request (`"stream": true`) is forwarded frame by frame. `parser.ReadFramePayload` reads one binary frame from the backend response and `parser.StreamTranslator` turns it into Anthropic events, which the proxy sends before it reads the next frame. The client sees text and tool input while the backend is still generating.

- Blocks get their index in the order the client receives them. Tool calls are held until the response ends (see Kiro's idle cut below), so on the stream path they follow the text. A text block is closed before a tool block starts, and text that arrives after a tool opens a new block. A tool block stays open until its own stop frame or the end of the stream: text that arrives while it is open goes to a new text block, so two blocks can be open at once and no tool input is lost. That order is handled defensively: in the live responses captured so far text always came before the tool frames. Clients follow blocks by index.
- `message_start` goes out as soon as Kiro returns HTTP 200, before the proxy reads its first body frame. `message_delta` and `message_stop` close the response only when the backend stream ends on a frame boundary. A stream that ends inside a frame, a frame with impossible lengths or a transport error is a failed response: the client gets an `error` event (`overloaded_error`, so it retries) and no `message_stop`. Because the HTTP status is already 200 by then, every failure after Kiro's 200 (a cut connection, a recovery the backend rejects, recovery switched off or used up) arrives as an `error` event inside the 200 stream, as with Anthropic's API once its stream has begun. Only failures before Kiro answers get an HTTP error status.
- While the stream is silent the proxy sends a `ping` event every `network.stream_keepalive_interval` (default 15s, `0` turns the pings off), including the time before the backend's first byte, so a `ping` can arrive before `message_start`. The value is read when a request starts, so a change in the settings screen applies to the next request. Without the pings, a client that hears nothing for minutes gives up and resends the whole request while the first one is still running.
- When the client disconnects, the backend request is cancelled (streaming and non-streaming) and its slot in `max_concurrent_requests` is freed. A streaming request that is still waiting for a slot stops waiting and never reaches the backend, and a retry backoff ends at once. Whether Kiro stops charging for a generation cancelled midway has not been measured.
- Each streaming write (event frames and pings) has a 60-second write deadline; the servers have no global write timeout, which would cut long streams. A client that stops reading without closing makes a write miss its deadline, and the proxy then treats it as disconnected: nothing more is written and the backend request is cancelled as above. A non-streaming answer is written and flushed under the same 60-second deadline, which is cleared afterwards, so a client that stops reading cannot hold that handler either.
- The log line `Parser: N events, ... queueWait=… firstEvent=… stopReason=… reasoningChars=…` shows how long the request waited for a concurrency slot, how long it took from the dispatch that produced the first translated content to its translation, the stop reason as the backend sent it (`none` when it sent none) and how many characters of reasoning it produced. `contextPct=…` is the context percentage Kiro reported, when it did. A trailing `servedModel=…` names the model the backend said served the response, when it said.
- The request's `Stream timing` entry records preflight, queue wait, upstream dispatches and headers, first observed body byte and frame, translation, successful client flushes, periodic keepalive pings, and the terminal outcome. Milestones are elapsed from HTTP request entry. Queue wait and each dispatch's time to headers are measured separately. A dash marks a milestone the proxy did not observe.

Non-streaming requests (`"stream": false`) still read the whole backend response and translate it with `parser.ParseEventsWithSummary`, which also returns the stop reason and the reasoning size. Their log line is `Parser (non-stream): N events, hasText=…, hasToolUse=…, stopReason=… reasoningChars=…`, with `contextPct=…` and `servedModel=…` when the backend sent them. The answer's `content` keeps the arrival order: one `text` block per run of text and one `tool_use` block per tool call, each with its own `id`, `name` and `input`. A tool call with no input gets `input: {}`. A tool call whose input the backend sent as JSON that does not parse is not turned into an empty input: the proxy logs an error line naming the tool, its id and the parse error, and answers `502` with an `api_error` envelope saying the backend sent malformed tool input. The streaming path forwards the backend's input fragments unchanged as `input_json_delta` events, and the client parses the assembled JSON itself.

A non-streaming response that breaks while it is being read is logged as `CodeWhisperer response read failed (non-stream) convId=… after N bytes, … since sent, backend silent …: <error>` and answered with an `api_error` envelope (`500`, which Claude Code resends). The streaming path logs the same timings on its `CodeWhisperer response read failed` line.

#### Kiro's idle cut (backend_idle_cut.go)

Kiro resets a response stream (HTTP/2 `RST_STREAM`, `INTERNAL_ERROR`) after 240 seconds in which it sent nothing. It also holds a tool call's input value until the model has finished writing it: a `Write` call's name and `file_path` arrive at once, then nothing, then the whole content in one burst. A tool input that takes the model longer than 240 s to write (a large file in one `Write` call) therefore never arrives. Measured on 2026-11-20 by replaying one request straight against the backend, without the proxy: one send stayed silent after the `file_path` and was cut 240.0 s after its last frame; the identical body ten minutes later burst its content after 97 s of silence and finished. In the three task runs that hit it, Claude Code resent the request as a non-streaming request every four minutes until the run's 45-minute limit, and every resend was cut. Cut requests were not charged. The Kiro CLI 3.5.0 over HTTP/1.1 to runtime.us-east-1.kiro.dev showed the same pattern in a live run: the tool call started, 142 s of silence, then 9,311 chunks of input at once.

The proxy recovers an interrupted response the way the Kiro clients do (`recovery.go`; their shared agent core: `recoverInterruptedToolCalls`, a same-request retry only while no tool frame has arrived, at most 3 recoveries in a row), when `advanced.interrupted_tool_recovery` is on (default):

- Tool calls are held. On the stream path every `tool_use` block (start, input, stop) is sent only when the response has ended normally; text and other blocks go out as they arrive, and block indices follow the order the client receives them. Kiro sends a tool call's input in one burst and the client can run a tool only after the message ends, so holding costs nothing the client could use. Without streaming the answer keeps Kiro's order.
- An attempt counts as interrupted when reading it fails with a transport error (Kiro's idle cut is an HTTP/2 `RST_STREAM`), or when it ends inside a frame after at least `network.backend_idle_cut_after` (default 230s) of silence, or when it stops at `MAX_TOKENS` with a tool call still open. A malformed frame, or a body that ends inside a frame at once, is a failed answer as before.
- **Path 1** (`[WRN] Interrupted response ... path 1`): no tool frame and no text yet. The same request is sent again after 400 to 600 ms.
- **Path 2** (`[WRN] Interrupted response ... path 2`): text was already sent, or a tool frame arrived, or the output limit cut a tool call. The request is extended with an assistant turn (the attempt's text and its tool calls, each input completed into valid JSON by `jsonCompletionSuffix`) and a user turn: a failed tool result per tool call, or, without one, Kiro's "The previous response was interrupted. Continue from the recorded response; do not repeat completed work." The tool result texts are Kiro's, adapted to Claude Code's tools: a `Write`, `Edit`, `MultiEdit` or `NotebookEdit` cut after at least 2,000 input characters gets "The connection was interrupted while this tool call was still streaming its content for <path>; about N argument characters had arrived. This interrupted call did not write anything. Retry with less input per call: write the first part of the file with Write (at most about 50 lines), then add the rest with several small Edit calls. Do not repeat parts already written successfully by earlier calls."; a file write cut by the idle limit gets the same guidance whatever arrived of it ("The connection was interrupted while this tool call was still producing its content for <path>: the backend closes a response after about 240 seconds without output, and the input of this call took longer than that to produce. This interrupted call did not write anything." and the split guidance), because Kiro holds a Write's content back and only the `file_path` (128 characters in the live run) has arrived, which under the 2,000-character rule alone gave the generic text and the model sent the same whole-file Write twice more; a call cut by the output limit gets Kiro's truncation text with the same guidance; any other call "The tool was NOT executed because its input stream was interrupted. Review the completed tool results and decide the next step." The extended request goes to the same conversationId, and its answer streams to the client as the rest of the same message (pings continue meanwhile; the open text block is closed first).
- **Path 3** (`[ERR] Interrupted response ... path 3`): the switch is off, or 3 recoveries were already made. After 3 recoveries, after an idle cut, or after a cut by the output limit, the client gets an error it does not resend, because sending the same request again ends the same way: a non-retryable `invalid_request_error`, sent on a stream as described in Errors on a streaming request below and as a `400` without streaming. With the switch off, a stream broken some other way (no idle silence) still fails as `overloaded_error`, which Claude Code resends, and without streaming as `500 api_error`.
- The hidden exchange (the turns of path 2 and the texts the client received during interrupted attempts) is stored per session and conversation, keyed by the tool use ids of the message the client recorded for that response, or by its text when it has none; at most 256 entries and 16 MiB together (the oldest go first), six hours each. Without streaming, each attempt's text stays its own text block in the answer, as on the stream path, so the next request can move the first one into the hidden turn whole. Every later request of the conversation gets the exchange back in its history before that message, with those texts moved into the hidden turns, so every tool result in the history answers a tool use before it. The request metrics line counts it as `recoveredTurns=N`. The credits of every attempt are logged, on both paths.

#### Usage

Kiro reports no token counts. It reports how full the model's context is, in a `contextUsagePercentage` frame, and the proxy turns that into `input_tokens`: percentage / 100 × the model's `maxInputTokens` in the live catalog, rounded and never above that limit. When several frames carry a percentage the last one counts, and after a recovery the last attempt's. A value that is not a number is ignored. When Kiro sends no percentage or one of 0 or less, or the catalog has no limit for the model, `input_tokens` is an estimate: the size of the request sent to the backend in bytes / 4, rounded down.

`output_tokens` is always an estimate: the bytes of text and tool input / 4, rounded up so an answer with any text never reports 0.

`usage` has the same four fields everywhere. `cache_creation_input_tokens` and `cache_read_input_tokens` are always 0, because Kiro does not say how much of a request it read from its cache.

- `message_start` goes out before Kiro reports the percentage, so it carries the estimated `input_tokens` and `output_tokens: 0`.
- `message_delta` carries the final `input_tokens` and `output_tokens`.
- A non-streaming answer carries the same final values.

The `Parser:` log line shows the percentage as `contextPct=…` when it arrived.

Kiro's percentage is relative to the catalog's `maxInputTokens`. Measured on 2026-12-24 with one real request to `auto` (limit 1,000,000): 110,944 request bytes, a `contextPct` of 4.314 (rounded), so 43,140 tokens against a size estimate (`approxInputTokens`) of 27,736. The measured count ran 1.56 times the estimate, which counts bytes / 4. To check another model, compare `contextPct` / 100 × its limit with `approxInputTokens` on the request's `Request` line; a result several times larger or smaller than the estimate means Kiro uses another limit for that model. A percentage above 100 is capped at the limit, and one of 0 or less falls back to the estimate.

### Token counting (count_tokens.go)

`POST /v1/messages/count_tokens` answers `{"input_tokens": N}`, where N is the size of the client's request in bytes / 4. With `advanced.tool_search` on, the deferred tools that `/v1/messages` would leave out are not counted (see Tool search below). Server tools are never counted, and a count that names one is answered. When the request carries the session `metadata` that finds a recovered exchange, the turns of that exchange are counted, and so is a deferred tool the model called only in them. It does not contact Kiro, spend credits or read the token. The count comes from the client's request because building the Kiro request has side effects: it can refresh the model catalog, which calls Kiro, and it marks stored reasoning as recently used. The size therefore differs from that of the translated request.

With `advanced.anthropic_direct` on, the request is forwarded to Anthropic's own `/v1/messages/count_tokens` and the client gets that answer unchanged, as `/v1/messages` does in that mode.

The request and its answer are logged like those of `/v1/messages`, so they show in the dashboard. CORS works as on every other route (see [Requests from a browser](#requests-from-a-browser)).

Errors use the Anthropic envelope. The type is `invalid_request_error` for a `405` (any method other than POST and OPTIONS) and for a `400` (a body that does not parse or has no `model` or no `messages`).

### Request size limit

`/v1/messages` and `/v1/messages/count_tokens` read at most 256 MB of body. A larger request gets a `413` with an Anthropic envelope of type `request_too_large` and nothing is sent to the backend.

### Tool search (tool_search.go, `advanced.tool_search`)

Claude Code marks the tools it has not loaded with `defer_loading: true` and gives the model a `ToolSearch` tool. A `ToolSearch` result is a `tool_result` whose content is a list of `tool_reference` blocks, each naming a tool. The Anthropic API keeps a deferred tool's definition away from the model until a reference names it. Kiro has no equivalent, so the proxy filters the tools before it builds the request. It sends:

- every tool without `defer_loading`;
- a deferred tool named by a `tool_reference` in a tool result of any message;
- a deferred tool that the model already called in the history.

The filter runs before the `network.max_tools_per_request` cut, so a deferred tool never takes the place of one in use. The request log line counts the tools left out as `deferredTools=N`. With the switch off every tool is sent, as before.

In the tool result Kiro receives, each `tool_reference` becomes a line of text, `Tool loaded: <tool_name>`, in the current message, in the history and in `tool_mode: none_text`. This happens with the switch on or off.

### Server tools (server_tools.go)

The Anthropic API runs some tools itself. A client asks for one with an entry of `tools` that has a versioned `type` (`web_search_20250305`, `web_fetch_*`, `code_execution_*`) and no `input_schema`. Kiro has none of them and answers `400 Invalid tool use format.` to a request that carries one, so the proxy never forwards them:

- When `web_search` is all the request asks for, as Claude Code's WebSearch does, the proxy runs it (`web_search.go`) on the search Kiro offers at `POST /mcp` (`tools/call`, name `web_search`). The query is the text of the last user message after `Perform a web search for the query:`, cut to 200 characters. The answer has a `server_tool_use` block, a `web_search_tool_result` with the results and a text block that lists them; `allowed_domains` or `blocked_domains` is applied (both together get a `400`): each entry is compared by host name, ignoring case, scheme, port, path and a trailing dot, and covers its subdomains. `max_uses` and `user_location` are ignored: one search runs. A rejected bearer or spent credits are recovered as in a chat request, fallback identities included. No model is called. A failed search is reported in the answer as a `web_search_tool_result_error`.
- When the request has no other tool and asks for another server tool, the client gets a `400` of type `invalid_request_error` that names the tool, for example `The web_fetch server tool is not available through this gateway`.
- When the request also has client tools, it is served without the server tool (the proxy would have to run a tool in the middle of the model's turn; Claude Code and Desktop ask for web search in a request of its own, so their search is not affected), and the log says `Server tools dropped from the request: web_search`.

Any versioned type without `input_schema` counts as a server tool, except the ones Anthropic defines and the client runs (`bash_*`, `computer_*`, `memory_*`, `text_editor_*`) and `tool_search_tool_*`, which are passed on as they came. In Anthropic direct mode the request is forwarded unchanged. `splitServerTools` is the one place that decides what happens to each kind.

### Model list (`GET /v1/models`)

Claude Desktop lists only ids that look like Anthropic ones, unless the row carries `anthropic_family_tier`. The proxy sets it to `sonnet` on every id without `claude`, so the Kiro models of other vendors appear in its picker. Claude rows do not carry it.

### Context exceeded

When Kiro rejects a request because it is too long, the client gets an `invalid_request_error` whose whole message is

```
prompt is too long: N tokens > M maximum
```

Claude Code matches that text and reads both numbers to know how much to trim, so the proxy adds nothing to it. Kiro's rejection carries no numbers. `M` is the model's `maxInputTokens` in the live catalog and `N` is the size of the rejected request in bytes / 4, raised to `M + 1` when the estimate falls short. When the catalog has no limit for the model, `M` is the estimate minus one. A recovery request that exceeds the limit gets the same error, with its own size. The advice for a person (`/compact`, `/clear`, fewer MCP servers) is on the error line in the log.

The error is a `400`, except on a stream that has already started (next section).

### Errors on a streaming request

An error the client must not resend (`invalid_request_error`: context exceeded, unknown model, invalid body, access denied or any other refusal Kiro explains in a `403`, a rejected reasoning signature that the one resend without reasoning did not fix, no credits left on any identity, a rejected bearer token with no identity left, an interrupted response that recovery cannot complete) goes out as a plain HTTP `400` with `Content-Type: application/json` and the Anthropic envelope when the proxy has sent nothing yet. Once the stream has started, the `200` is already out and the same envelope goes as an SSE `error` event. A keepalive `ping` also starts the stream, so a rejection that takes longer than `network.stream_keepalive_interval` to arrive is an event.

A retryable error (`overloaded_error`) is always an SSE event on a `200`, first or not.

Without streaming, Kiro's rejections that a resend cannot fix (context exceeded, unknown model, invalid body, access denied and the other explained `403`s, reasoning signature, no credits left) get the same `400`, type and message: both paths take them from `classifyKiroError` (`kiro_errors.go`), so Kiro's own `402` or `403` does not reach the client in those cases. Kiro's other errors, a rejected bearer token included, keep Kiro's status with the type `api_error`.

A `403` whose body is a JSON object is Kiro's own refusal and a resend does not fix it, unless it describes a rejected token. When it names `AccessDeniedException` in `__type` or `reason`, the message says that the model is usually not available on the account or plan; otherwise it says that Kiro refused the request. A `403` with any other body, such as an empty one or the HTML page of a firewall, stays retryable.

A `403` describes a rejected token when its `__type` contains `ExpiredToken`, or when its text says `bearer token`, `security token`, `invalid token`, `token is invalid`, `token expired`, `token has expired` or `invalid_token`, in any case. The word token alone does not count. Any `402` counts as no credits left, whatever its body says.

The client message quotes at most 500 bytes of Kiro's answer and says when it was cut. An answer that is not a JSON object is not quoted. The log has the whole answer in both cases.

The request that recovers an interrupted response is treated the same way. A rejection that a resend cannot fix gets the type and message a first request gets: a `400` without streaming, and an `error` event once the stream has started. If Kiro rejects a reasoning signature in it, it is resent without reasoning; that resend happens once per client request, counting the first request and every recovery, and no reasoning is sent again after it. If Kiro rejects the bearer token, the request is resent with the token of the current identity or with a refreshed one, and each set of credentials is refreshed once per client request. If the identity runs out of credits and another one is available, the proxy moves to that identity and the error stays retryable, so the client's resend is served. Any other failure of that request is an `overloaded_error` event, or a `502` `api_error` without streaming.

The log and the dashboard record the status that was sent. A client that leaves before the first byte is recorded as `499`, as without streaming.

### Requests from a browser

Any page open in the user's browser can reach a local port, so the proxy checks the `Host` and `Origin` headers of every request, on every route, before doing anything else (`guardLocal`, in `origin.go`).

`Host` must be `localhost`, `127.0.0.1` or `[::1]`, with a port from 1 to 65535 or none. Any other host, an empty one included, gets a `403` with a `permission_error` that names it. A request line with a full URL is checked by the host of that URL, which replaces the header. This stops a site that points its own domain at `127.0.0.1`: for the browser its requests are same-origin, so a `GET` carries no `Origin` and the page could read the answer. The proxy listens only on `127.0.0.1`, so a client that reaches it through another name, such as an entry in the hosts file or `host.docker.internal`, has to send one of those three hosts.

| `Origin` | Result |
|---|---|
| None (Claude Code, curl, SDKs) | Served, without CORS headers |
| `app://localhost` (Claude Desktop) | Served |
| `http` or `https` on `localhost`, `127.0.0.1` or `[::1]`, with a port from 1 to 65535 or none | Served |
| Anything else, `null` included | `403` with a `permission_error` that names the origin, without CORS headers |

In both headers the host is compared whole, so `localhost.evil.example` is refused, and so are other spellings of the same address (`127.1`, `localhost.`). When a request has several `Origin` headers, all of them must be allowed. The `403` and its log line quote the refused value with control characters escaped, cut to 200 bytes. The check covers a `POST` that the browser sends without a preflight.

For an allowed origin, answers carry `Access-Control-Allow-Origin` with that origin and `Vary: Origin`. This applies to `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models`, `/credits`, `/credits/history` and `/resolve`, successes and errors, with and without streaming, including the ones given before Kiro is asked. `/agents`, `/health` and `/dashboard` send no CORS headers. In Anthropic direct mode the CORS headers of Anthropic's answer are replaced by the proxy's.

`OPTIONS` gets a `204` on `/v1/messages` and `/v1/messages/count_tokens` (`POST, OPTIONS`) and on `/v1/models` (`GET, OPTIONS`). It allows the headers named in `Access-Control-Request-Headers`, or `content-type`, `authorization`, `x-api-key`, `anthropic-version` and `anthropic-beta` when it names none.

The local server that waits for the browser during an Enterprise login makes the same check, so another site cannot end a login in progress. The browser comes back to it with a plain `GET` to `127.0.0.1`, which passes.

### Beta headers and auto mode

The proxy does not read `anthropic-beta`. Values such as `context-1m-2025-08-07`, `dangerous-tool-use-2026-09-03` and `per-turn-control-2026-07-01` are accepted and change nothing; the input limit is the one in Kiro's catalog.

In auto mode Claude Code adds a `safeguards` object to the request and expects `safeguard_results` in the answer. The provider runs that review and Kiro has none, so the proxy ignores the field and answers without `safeguard_results`. Claude Code then classifies the actions itself for the rest of the session. According to Anthropic's documentation that local check stops being available on 2027-02-16; from then on, actions that need a review wait for approval or are refused.

## Credit-Efficiency Optimizations

Credits scale with how many tokens the backend ingests, so the proxy mirrors the
current Kiro IDE session identifier behavior and keeps protocol-level cache
markers where Claude Code supplies them. Default behavior remains conservative:
stable conversation IDs are on, while history/tool shrinking stays off until
benchmarks prove the trade-off is safe.

- **Stable conversationId per session (default ON).** Current Kiro IDE uses its
  `chatSessionId` as the `conversationId` and reuses it across turns while still sending
  previous turns in `history`. Claude2Kiro mirrors that by hashing the per-session UUID
  Claude Code sends in `metadata.user_id` (current builds use a JSON string with
  `session_id`; older builds used `..._session_<uuid>`) into a deterministic,
  well-formed `conversationId` (`stableConversationID`), so all turns of one Claude Code
  session map to the same backend conversation id. Disable
  `advanced.stable_conversation_id` to restore the older proxy behavior of a fresh
  random UUID per request, or when a client sends no session UUID metadata.
- **Tool-level `cache_control` → Kiro `cachePoint`.** When Claude Code marks a tool
  with Anthropic `cache_control`, the proxy emits a sibling `{"cachePoint":{"type":"default"}}`
  entry in the CodeWhisperer `tools` array immediately after that tool. The current Kiro
  protocol SDK supports `cachePoint`, but installed Kiro IDE request-builder code does
  not appear to add it in the q-developer-converse path; treat this as a compatibility
  optimization for Claude-provided cache boundaries. The total emitted entries (tool
  entries + cachePoint entries) are capped at the tool-count limit
  (`network.max_tools_per_request`, default 85) so cachePoints cannot push the array past
  the backend's ~90-tool / ~260KB body limit.
- **Each tool result is sent once.** A `tool_result` block travels only in
  `userInputMessageContext.toolResults`. The user message `content` holds that
  message's own text blocks, and is the empty string when the message has only tool
  results, which Kiro accepts. This applies to the current message and to every history
  entry. Before, the result text was also copied into `content`, so a large file read
  was ingested twice; in one captured request 99,159 of about 340,000 bytes were such
  copies. `tool_mode: none_text` is unchanged: there the results are plain text in
  `content` and no structured results are sent. The request log reports
  `contentChars` (the `content` field) and `toolResultChars` (current tool results)
  separately.
- **Images inside a tool result.** A `tool_result` whose `content` array holds an
  `image` block (a screenshot tool, for example) has its text items sent in
  `toolResults` and its base64 images sent in the current message's `images`,
  after the message's own top-level images, in order. Only the current message
  carries images: history user messages have no `images` field in the request
  format, so images of earlier turns, top-level or inside a tool result, are
  not sent.
- **Native effort passthrough.** Claude Code `output_config.effort`, or `thinking`
  of type `enabled` or `adaptive` (which get the default effort), is translated to Kiro's
  `additionalModelRequestFields.output_config.effort` for models that advertise an
  effort enum. Unsupported or absent effort is omitted. The enum is read from the
  live catalog (`additionalModelRequestFieldsSchema` in `ListAvailableModels`), so a
  model released after this build gets the requested effort too. A static table of
  the levels known at build time covers the case where the catalog is unreachable.
  `auto` accepts no request fields, so no effort is sent for it and Kiro decides.
  Effort is sent next to `thinking` and `max_tokens` when those apply (see
  Request Translation above). When the proxy sends `thinking: disabled`, it
  does what the official Kiro CLI does: the effort is still sent, but `xhigh`
  and `max` are lowered to the highest other level the model lists (`high` for
  the current Claude models); `low`, `medium` and `high` pass unchanged. The
  backend accepted `claude-opus-5` with `thinking: disabled` and effort
  `medium` in a live check.
- **Environment state passthrough.** Claude Code's `<env>` system block is parsed for
  working directory and platform, then attached to the current message as
  `envState`. This is protocol parity with current Kiro clients, not a direct token
  saving feature.
- **Metering event logging.** Kiro binary `meteringEvent` frames with `unit: credit`
  are parsed separately from Claude-facing SSE conversion and logged as
  `Kiro metering: ...`, so benchmark runs can compare exact per-response credit usage
  when the backend sends it.
- **Experimental request diet settings (default OFF).** The TUI exposes:
  `advanced.history_mode` (`full`, `recent`, `current_only`),
  `advanced.history_recent_turns`, `advanced.tool_mode` (`full`, `compact`,
  `none_text`), `advanced.tool_compact_max_chars`, and
  `advanced.aggressive_cache_points`. These can reduce request size for controlled
  tests, but they can remove context or tools Claude Code expects, so defaults preserve
  full history and full tools. History trimming remains protocol-aware: if a kept
  current or historical `tool_result` references a prior assistant `tool_use`, the
  proxy keeps the minimal matching user/assistant tool-use pair to avoid backend
  `TOOL_USE_RESULT_MISMATCH` errors.
- **Runtime endpoint status.** The helper `kiroRuntimeEndpoint(region)` documents the
  current Kiro runtime host shape (`https://runtime.<region>.kiro.dev/`). The proxy
  still defaults to the existing CodeWhisperer endpoint until local captures confirm
  the exact current Kiro CLI header/signing requirements for the runtime endpoint.

## Why This Matters

The proxy doesn't modify the semantic content - it translates the protocol. Like a translator converting between English and Japanese, the meaning stays the same but the grammar and structure change completely.

Without this translation:
- Claude Code would receive binary garbage it can't parse
- Request formats would be incompatible
- Streaming wouldn't work
- Tool calls would fail completely
