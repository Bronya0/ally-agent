[简体中文](README.zh-CN.md) · [English](README.en.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

# Ally Agent

Ally Agent is a lightweight native desktop AI coding assistant built with Go and [MyGo](https://github.com/egoist/mygo), for Windows, macOS and Linux. Ask it to understand a project, edit code and run commands, or authorize an SSH node to work on a remote host.

**Low resource usage, a very high prompt cache hit rate, parallel workspaces and subagents, native SSH remote development, headless mode with a local HTTP API, your choice of model providers, and a Big Whale to keep you company while you code.**

⭐ If Ally helps you, a Star on GitHub is a great way to support the project. Thank you!

<p>
  <a href="https://github.com/Bronya0/ally-agent/releases">
    <img alt="Download Ally" src="https://img.shields.io/badge/Download_Ally-GitHub_Releases-2ea44f?style=for-the-badge&logo=github">
  </a>
  <a href="https://awesomemygo.dev/apps/ally">
    <img alt="Listed on Awesome MyGo" src="https://awesomemygo.dev/badge.svg" height="28">
  </a>
</p>

Download a Windows, macOS or Linux package from [GitHub Releases](https://github.com/Bronya0/ally-agent/releases).

## Desktop preview

<p align="center">
  <a href="imgs/desktop-preview.webp"><img src="imgs/desktop-preview.webp" width="100%" alt="Ally desktop: dark workspace and light welcome screen"></a>
</p>

<details>
<summary>View the four original theme screenshots</summary>

[Light · Blue](imgs/desktop-themes/light-blue.webp) · [Light · Amber](imgs/desktop-themes/light-amber.webp) · [Dark · Blue](imgs/desktop-themes/dark-blue.webp) · [Dark · Amber](imgs/desktop-themes/dark-amber.webp)

</details>

## Features

### Local coding and remote development

- Read, search, create, edit and delete project files. Workspace boundaries, text matching and atomic writes protect writes. Packages include ripgrep and fd, so no separate installation is needed.
- Inspect visual diffs, changes across files, command output and tool errors in chat, alongside a native file explorer and editor.
- Authorize SSH nodes to read and write remote files, run commands and transfer files or directories. Authentication supports local SSH configuration/Agent, private keys and passwords.
- Manage multiple workspaces and chat sessions, and delegate complex tasks to parallel subagents. The card above the composer shows the latest tool, elapsed time, context, steps and results, and lets you stop each subagent separately. The main agent handles subagent questions and only asks you when it needs a decision.
- Run short commands and background processes, with logs in the task center. Windows detects Git Bash automatically and falls back to PowerShell when needed.

### Models and conversations

- OpenAI Chat Completions, OpenAI Responses, Anthropic Messages and compatible services, plus ChatGPT login for models available to your authorized account.
- Choose models independently per workspace. Selecting a built-in models.dev V2 provider and model preset fills the API format, URL and token limits; custom models remain manually configurable. Advanced settings support custom headers, output-limit fields and JSON request-body overrides.
- Multiple API Keys with priority-based failover and recovery after cooldown. Automatically recognize structured reasoning and a leading `<think>…</think>` block.
- Attach images as native multimodal input; the upstream model determines support. Preview generated images in chat. On Windows, configure a speech transcription model and hold a shortcut to dictate into the composer.
- Save chat history and compact long conversations using a model-generated summary or local trimming. Track usage trends in the Token dashboard.
- The session system prompt, workspace directory tree and tool set are frozen on the first request, so reusing a stable prefix can reach up to a 99.9% prompt cache hit rate.

### Tools and extensions

- MCP over stdio, SSE and Streamable HTTP. Configure servers using forms or raw JSON, and choose which tools are available to new sessions.
- Automatically discover Skills in workspace and user directories, loading content and reference files on demand. Global memory retains knowledge across projects. Bundled skills include `ally-agent`, `ally-playwright-cli`, `ally-anydoc` and `ally-md2other`.
- Fetch web pages and call HTTP APIs with response size caps, timeouts, redirect limits and per-host rate limits.
- Preview sandboxed HTML, Mermaid diagrams and highlighted code blocks in chat. Diagrams support wheel zoom, dragging and double-click reset.
- Install JS/TS plugins from ZIP packages to add sidebar pages, with HTTP, storage and workspace access through the public host API.
- A [local HTTP API](api.md) for plugins, scripts, IDEs and automation. Manage Todo lists and persistent scheduled tasks that resume scheduling after restart.

### Native desktop experience

- Go and [MyGo](https://github.com/egoist/mygo) draw the main UI and regular pages natively. Plugins and HTML, Mermaid and media previews use controlled WebViews on demand.
- Dark, light and time-based automatic appearance, with several palettes. Adjust reading font sizes and chat background opacity.
- Built-in welcome avatars and desktop pets, including Big Whale and a small robot, with support for custom images.
- Automatic update downloads and restart prompts on Windows and macOS; version checks and manual updates on Linux.
- Use the Windows or macOS system proxy, or configure HTTP/HTTPS/SOCKS5 manually. Proxy settings apply to models, HTTP tools, MCP, commands and background services.
- English, Simplified Chinese, Japanese and Korean UI. The default follows the system language, falls back to English, and can be changed instantly in Settings.

## Getting started

1. Download the package for your platform from [GitHub Releases](https://github.com/Bronya0/ally-agent/releases).
2. Launch Ally and choose a project directory.
3. Open **Models**, add a provider and enter the model name, API URL and API Key, or sign in with ChatGPT.
4. Select a model below the chat composer and send your task. For remote development, add an SSH node and authorize it in the current workspace.

**System requirements:** The current macOS release requires macOS 13 Ventura or later on both Intel and Apple Silicon. macOS 12 Monterey is not supported.

On Windows, extract the ZIP and run `Ally.exe`. On macOS, open the DMG and drag `Ally.app` into Applications. The app uses ad-hoc signing and is not notarized; if macOS blocks the first launch, verify the download source and choose **Open Anyway** in **System Settings → Privacy & Security**. Linux packages are available for x64 and ARM64 and currently require manual downloads and replacement.

Ally Agent retains the existing `~/.ally_agent` configuration and can still read old sessions. New saves use one compact record per session; opening an old session does not rewrite it.

Shortcuts: Enter to send and Ctrl+Enter for a new line. In desktop chat, Esc interrupts the main agent while it is working; press Esc again to stop remaining subagents. If the main agent is already waiting on subagents, Esc stops the remaining subagents directly.

## Code with Big Whale

New users start with Big Whale and the desktop pet enabled. Change the avatar, adjust the pet or disable it in **Settings → General → Appearance**.

- Drag the body to move it and click its head to interact. Size and position are saved.
- Right-click to pet its head, start a chat, view affection, change its size or toggle chatter.
- Animations reflect ongoing work, and completed tasks show elapsed time. Petting and completed tasks build affection, tracked separately for each avatar.
- Chatter uses local phrases without automatically calling a model. The welcome page shares the avatar and shows a static image while the desktop pet is enabled.

## Plugins

A plugin is a ZIP containing a manifest and page source. Install it to add a sidebar page. Write plugins in JavaScript/TypeScript without rebuilding Ally or restarting it. The `host` API offers HTTP, private plugin storage, read-only workspace access, events and themes. Use the [local HTTP API](api.md) for AI and session capabilities.

On the **Plugins** page, import or drag in a ZIP, install from an extracted directory, export with optional plugin data, enable, disable or delete.

A minimal `plugin.json`:

```json
{
  "id": "my-helper",
  "name": "Ticket helper",
  "version": "1.0.0",
  "entry": "index.js",
  "menu": [{ "key": "helper", "title": "Tickets", "icon": "ApiOutlined" }],
  "permissions": { "http": ["api.example.com"], "workspace": "read" }
}
```

The entry module exports `mount(element, host)` and returns a cleanup function.

- Unknown manifest keys are rejected during import.
- HTTP requests to hosts absent from `permissions.http` are rejected.
- Importing the same `id` replaces the plugin while preserving `host.store` data.
- Plugin pages use independent WebViews and the public host API, without legacy Wails bindings. Install plugins you trust.
- Pages are created on first access, with at most three plugin WebViews cached. Evicted pages reload on the next visit, so plugins should save important state promptly.

See [plugin-system.md](plugin-system.md) for the `host` API, styling and common pitfalls. You can also give that document to an AI assistant to help write a plugin.

## Building locally

Requires Go 1.27.3 and Python 3.9+. The native UI uses [MyGo](https://github.com/egoist/mygo).

| Platform | Script | Output |
| --- | --- | --- |
| Windows | `scripts/build.bat` | `dist/ally-native.exe`, `dist/tools/rg.exe` and `dist/tools/fd.exe` |
| macOS | `scripts/build.command` | `dist/Ally.app` for the current architecture |

From the repository root:

```bash
go run .
python scripts/build.py dev
```

Build all release platforms on macOS with an explicit stable version tag:

```bash
BUILD_TAG=v2.1.0 bash scripts/build-all.sh
```

This produces seven packages: Windows x64/ARM64, macOS Universal/Intel/Apple Silicon and Linux x64/ARM64. See [update-compatibility.md](update-compatibility.md) for details.

## License

Copyright (C) 2026 Bronya0.

Ally is free software under the [GNU General Public License v3.0 only](../LICENSE) (`GPL-3.0-only`). You may use, study, modify and redistribute it under that license. Distributions of Ally or modified versions must include corresponding source code and retain the GPLv3 notices.

Packages include [ripgrep](https://github.com/BurntSushi/ripgrep) under its MIT/Unlicense terms. Other third-party resources retain their own licenses; see [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).

## Contact

For feedback, suggestions or collaboration: [tangssst@qq.com](mailto:tangssst@qq.com).

## References

Some implementation details draw on these projects and engineering articles. Each has its own license; Ally is independent of these projects.

- [Anthropic — Building Effective Agents](https://www.anthropic.com/engineering/building-effective-agents)
- [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)
- [Anthropic — Managed Agents](https://www.anthropic.com/engineering/managed-agents)
- [Kimi Code CLI (kimicode)](https://github.com/MoonshotAI/kimi-code) — light palettes, image Token estimates and interruption reminders
- [Codex CLI](https://github.com/openai/codex) — Responses session cache keys and usage fields
- [pi](https://github.com/earendil-works/pi) — fuzzy editing, context estimates, reasoning levels and overflow recovery
- [OpenCode](https://github.com/sst/opencode) — request header and User-Agent compatibility

<sub>Big Whale community artwork comes from <a href="https://github.com/Small-tailqwq/dsh-deep-whale">dsh-deep-whale</a> under CC BY-NC-SA 4.0. See <a href="../resources/avatar/whale/README.md">credits and asset details</a>.</sub>
