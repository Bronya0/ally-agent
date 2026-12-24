# Persistent Python PTC (experimental)

The chat composer offers **Standard** (initial default), **Chat** (no tools) and **PTC**.
New conversations use the last explicitly and successfully selected mode across
restarts; existing snapshots and forks retain their own modes.
The compact toolbar menu and per-session settings are localized. Session tool
overrides take precedence over the frozen global defaults in both Standard
and PTC. Chat always disables all tool schemas and execution, removes the MCP
catalog, skill directory and memory index from its request projection, and preserves
the original configuration for switching back. It can answer from general knowledge
and the supplied conversation/context, but cannot verify new external information.
PTC requires a locally installed Python 3 executable. It does not install dependencies
or bundle Python. Selecting PTC and sending a PTC message preflight Python availability
without consuming the user's input; backend admission independently rechecks it.
The mode is saved in the conversation snapshot; switching while idle resets the
worker. Standard retains the existing native tool calling behavior.

PTC exposes `run_code(code, description, timeoutMs?)` and keeps workflow-control/image tools
directly callable. The generated binding catalog comes from the session's existing
tool definitions. Standard retains its original system rules. PTC replaces only
the tool-use rules with a mode-specific system section and publishes the SDK in
the same system message, not in the run_code tool description. The SDK
distinguishes direct-only tools from program-only bindings. Common local coding
bindings and MCP dispatchers have complete argument schemas and concise result
contracts up front; other tools use a compact catalog with full definitions loaded via `inspect(tools.describe("exact_name"))`.
Definitions are retrieved from the same frozen session list; disabled and
direct-only tools cannot be discovered through this API. The examples show
parallel read-only work and how to keep and reuse selected results. Context export
uses the selected mode's identical projection; the frozen native prefix stays
unchanged, so switches do not contaminate subsequent Standard requests.
A Python worker retains variables and functions across calls in
one live conversation. `tools.call(name, args)`, `tools.name(**args)` and
`tools.parallel([(name, args), ...])` (also accepts the original name/args
dictionaries) use the existing Go dispatch, availability, argument validation and
batch conflict checking. Only consecutive known-safe observational tools overlap;
mutating or opaque shell/MCP/network calls execute in input order, while the whole
batch still rejects conflicting writes to the same target. Use `tools.parallel`
rather than separate Python threads for SDK calls. Stored variables, functions,
and bound SDK methods continue to work across cells within the same worker.
`inspect(value)` and `print()` return selected output, plus a reset notice and
subcall, parallel lane and schema lookup counts. A cell's interpreter status is
separate from its nested tool outcomes; failures, partial operations, cancellations
and unknown effects are not shown as successful tools. Discovering a schema does
not execute a tool. Consecutive run_code calls share the existing collapsed tool
activity row; expand a call to see its program, output and nested receipts with
bounded, redacted resolved arguments. Large numeric arguments retain their JSON
precision across the bridge.

User-uploaded images still enter the model as ordinary multimodal user content, not
through Python. Images read via the nested `read` tool are forwarded through the
same native image-injection pipeline, limited to eight images and 16 MiB of data URLs
per cell. Python receives file metadata rather than duplicating base64 in the SDK
result. Model input modality filtering remains in effect.

The initial worker is lazy, isolated by conversation identity (subagents remain
Standard), with a 120-second default cell deadline (optional `timeoutMs`, maximum
600 seconds including nested calls), 256 nested call/schema lookup attempts, a
12 KiB UTF-8 output preview and five-minute idle reclamation. Cancellation, crash,
mode/model switch, session tool override changes, history rewind or idle expiry
clears the REPL. The model is told before a request when the namespace is fresh;
if the observed worker disappears before its cell executes, the host rejects the
stale cell without running it. No interpreter heap is persisted or inherited by
a fork. Completed tool side effects are not rolled back or replayed.

**Security:** PTC executes arbitrary Python with the current user's operating
system permissions. It is not sandboxed. Go tools retain their existing
validation and guards, but direct Python OS access is not constrained by them.
Use PTC only for trusted tasks. Standard remains usable without Python.

The design borrows the in-memory runtime model from DeepSeek Harness without
introducing SQLite or a second tool registry.
