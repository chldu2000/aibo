# 35: AskUserQuestion in Claude Code's control protocol

Probe: `35-probes/claude_ask/main.go`, Claude Code 2.1.334, `-p --input-format stream-json --output-format stream-json --permission-prompt-tool stdio --model haiku`, default permission mode, 2026-12-03. Each run is one haiku turn (under $0.01). Full logs: `35-probes/claude_ask_{answers,plain,deny}.jsonl`.

## The request

AskUserQuestion comes as an ordinary `can_use_tool` control request:

```json
{"subtype":"can_use_tool","tool_name":"AskUserQuestion","display_name":"AskUserQuestion",
 "input":{"questions":[
   {"question":"Which color do you prefer?","header":"Color","multiSelect":false,
    "options":[{"label":"Red","description":"Choose Red"},{"label":"Blue","description":"Choose Blue"}]},
   {"question":"Which pets do you have?","header":"Pets","multiSelect":true,
    "options":[{"label":"Cat","description":"…"},{"label":"Dog","description":"…"},{"label":"Fish","description":"…"}]}]},
 "tool_use_id":"toolu_…","requires_user_interaction":true}
```

- No `permission_suggestions`, no `description`.
- `requires_user_interaction: true` is new compared with other tools' requests (the Write request in `internal/agent/claude/approval_test.go` has no such field). It marks a request that must be answered by a person.
- There is no "Other" option in the input; the free-text choice is the client's to offer.

## Answers

| Response | `tool_result` Claude sees |
|---|---|
| `allow`, `updatedInput` = input + `"answers": {"Which color do you prefer?": "Blue", "Which pets do you have?": "Cat, Fish"}` | `Your questions have been answered: "Which color do you prefer?"="Blue", "Which pets do you have?"="Cat, Fish". You can now continue with these answers in mind.` |
| `allow`, `updatedInput` = input unchanged (what aibo does today) | `The user did not answer the questions.` |
| `deny`, `message: "The user declined to answer."` | `The user declined to answer.` (the message verbatim; the turn goes on) |

| `allow`, `answers` with free text: `"Green, like moss"`, and `"Cat, a parrot named Kiwi"` for the multi-select (`claude_ask_other.jsonl`) | `The user answered: …="Green, like moss", …="Cat, a parrot named Kiwi". Read the answers carefully — they may request clarification, changes, or that you not proceed — and follow what they actually say.` |

So:

- `answers` is an object keyed by the question text; each value is a string. Multi-select labels joined with `", "` were passed through as written.
- Free text works as the value, mixed with labels too. Claude Code notices when an answer is not (only) option labels and words the tool result differently ("The user answered: … Read the answers carefully…"); Claude reported them as free-text answers. So "Other" needs nothing beyond putting the typed text in `answers`.
- The answer is carried entirely by the tool result; Claude repeated every answer correctly.
- Today's aibo "allow" makes Claude think the user skipped the questions; "deny" passes the note through, so it already works as "decline to answer".

## Permission modes

| Mode | Request reaches the client? |
|---|---|
| `default` | yes |
| `bypassPermissions` (`claude_ask_bypass.jsonl`) | yes, same request |
| `auto` (`claude_ask_auto.jsonl`) | yes, same request |
| `dontAsk` (`claude_ask_dontAsk.jsonl`) | no: Claude Code denies it itself ("…denied because Claude Code is running in don't ask mode"); Claude is told and says it got no answers |

`dontAsk`'s denial is Claude Code's own and visible to Claude, not a silent "not answered"; aibo has nothing to answer there. (`plan` and `acceptEdits` not run; they ask more than `auto`/`bypassPermissions`, so they are expected to send it.)

## Codex: `item/tool/requestUserInput`

Probe: `35-probes/codex_ask/main.go`, codex-cli 0.172.0 app-server, model gpt-6.2-sol, 2026-12-03. Schema from `codex app-server generate-json-schema` (`ToolRequestUserInputParams` / `ToolRequestUserInputResponse`, both marked EXPERIMENTAL). Logs: `35-probes/codex_ask_{plan,default,default-flag,other}.jsonl`.

A server request (it needs an answer), not an approval:

```json
{"method":"item/tool/requestUserInput","params":{"threadId":"…","turnId":"…","itemId":"call_…",
 "questions":[{"id":"color","header":"Color","question":"Which color do you prefer?","isOther":true,"isSecret":false,
   "options":[{"label":"Red","description":"Choose red."},{"label":"Blue","description":"Choose blue."}]}, …],
 "isBlocking":true,"autoResolutionMs":null}}
```

Answer: `{"answers": {"color": {"answers": ["Blue"]}, "pets": {"answers": ["Cat"]}}}`, keyed by question `id`, each a list of strings.

- No multi-select flag; each answer is a list anyway. `options` may be null (a free-text question). `isOther` (Codex set it to true on every question) asks the client to offer free text; `isSecret` asks to hide what is typed.
- Free text in place of a label (`"Green, like moss"`) was taken and repeated by the model (`codex_ask_other.jsonl`).
- The model may decorate labels itself ("Red (Recommended)"); the answer then has to carry the label as given.
- There is no `item/started` for the tool call: the request is its only trace in the thread's notifications.
- When it is offered: only in the **plan collaboration mode** (`turn/start` with `collaborationMode: {mode: "plan", settings: {model}}`). In default mode the model says the tool "is unavailable in this mode" (`codex_ask_default.jsonl`). The `default_mode_request_user_input` feature (under development, off) makes it available in default mode too, with `isBlocking: false` (`codex_ask_default-flag.jsonl`); what a non-blocking request may do without an answer is not documented.
- aibo today: never sets a collaboration mode (`internal/agent/codex` has no `collaborationMode`), so the tool is never offered. Were the request to come, `session.ask` would not recognise it and the server would answer `-32601 aibo does not support item/tool/requestUserInput` (`internal/agent/codex/codex.go`).

## ACP: `elicitation/create`

Sources: [ACP elicitation (v1)](https://agentclientprotocol.com/protocol/v1/elicitation), [stabilization announcement](https://agentclientprotocol.com/announcements/elicitation-stabilized) (2026-07-24), [schema](https://agentclientprotocol.com/protocol/v1/schema) (read in part).

- Agent → client request `elicitation/create`, based on MCP elicitation. `mode` is `form` (a restricted JSON Schema in `requestedSchema`: flat object of primitive / enum properties) or `url` (out-of-band, e.g. OAuth; for sensitive data). Scope: `sessionId` (+ optional `toolCallId`), or `requestId` outside a session.
- Response: `{"action": "accept", "content": {…matching the schema}}`, or `decline`, or `cancel`.
- The client opts in at `initialize`: `clientCapabilities.elicitation.form` (and/or `.url`) non-null. aibo sends no such capability, and answers any request but `session/request_permission` with `-32601` (`internal/agent/acp/transport.go`).

### opencode

opencode 2.4.2 (installed). The live probe (`35-probes/acp_ask/main.go`) could not run a turn: the account hit opencode's free usage limit (`provider.free-limit`). Read instead from the JS bundled in `opencode.exe` (minified; names below are the bundle's):

- Its `question` tool raises a "form" (metadata `kind: "question"`). The ACP layer sends `elicitation/create` with `mode: "form"`, `sessionId`, `toolCallId` (the tool call already reported), `message` = the form's title, and a `requestedSchema` built from the form's fields, **only when the client advertised `elicitation.form`** (`formElicitation: s?.form!==void 0&&s.form!==null`).
- Field → property: single-select `{type: "string", oneOf: [{const: value, title: label, description}]}`; multi-select `{type: "array", items: {anyOf: [{const, title, description}]}, minItems, maxItems}`; free text `{type: "string", format, minLength, maxLength, pattern}`; also `number` / `integer` (`minimum`, `maximum`) and `boolean`. A field that allows its own answer gets a second property `<key>_custom` (`{type: "string", title: "<title> (other)", description: "Type your own answer"}` / "Add your own answer"); a non-empty one replaces the single answer or is appended to the multi-select's.
- `accept` maps `content` back onto the fields; anything else cancels the form.
- Not elicited (form cancelled instead): the client lacks the capability, or a field looks sensitive (`/password|passphrase|secret|token|api[_ -]?key|credential|private[_ -]?key/i`), or uses features the schema can't express. For a question the cancel tells the model: "The question couldn't be shown to the user in this client. Continue without an answer: make reasonable assumptions and state them, or ask the user in your reply if you can't proceed." So in aibo today opencode's questions are skipped, not hung (older versions hung: opencode issues #17920, #30343).

### Cursor

Cursor CLI has an extension method `cursor/ask_question` for its AskQuestion tool, but per a [Cursor forum report](https://forum.cursor.com/t/agent-acp-never-offers-the-askquestion-tool-so-cursor-ask-question-is-never-sent/172976) (2026-09-25; staff acknowledged, no fix announced) `agent acp` never offers AskQuestion, in agent or plan mode, whatever the client advertises. Its params were not found (the docs URL now redirects elsewhere). Cursor is not installed here; not probed.

## One model for all three

| | Claude Code | Codex | ACP (opencode) |
|---|---|---|---|
| Request | `can_use_tool`, `AskUserQuestion` | `item/tool/requestUserInput` | `elicitation/create`, form |
| Question key | question text | `id` | schema property name |
| Options | `label`, `description` | `label`, `description` | `oneOf`/`anyOf` `const`, `title`, `description` |
| Multi-select | `multiSelect` | no | `type: array` |
| Own answer | any string | `isOther` | `<key>_custom` property (opencode's convention); plain string property |
| Secret | no | `isSecret` | sensitive fields not elicited (url mode instead) |
| Other types | no | no | number, integer, boolean, constrained strings |
| Answer | `updatedInput.answers{text: "a, b"}` | `answers{id: {answers: [..]}}` | `{action: accept, content{…}}` |
| Decline | `deny` + message | not probed | `decline` / `cancel` |
| aibo needs | handle the tool | plan collaboration mode first | advertise `elicitation.form` |

Codex's MCP elicitations (`mcpServer/elicitation/request`, already shown as an approval) carry an MCP `requestedSchema` too, so a form renderer for ACP could serve them as well.
