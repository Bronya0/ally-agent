[简体中文](docs/README.zh-CN.md) · [English](docs/README.en.md) · [日本語](docs/README.ja.md) · [한국어](docs/README.ko.md)

# Ally Agent

Ally Agent 是一款轻量的原生桌面 AI 编程助手，使用 Go 与 [MyGo](https://github.com/egoist/mygo) 构建，支持 Windows、macOS 和 Linux。通过对话理解项目、修改代码、运行命令，也可以授权 SSH 节点，把工作交给远程主机。

**极低资源占用、超高缓存命中率、多工作区并行开发、并行子代理、原生支持 SSH 远程开发、无头运行与本地 HTTP API、可选模型服务，还有一只陪你写代码的大肥鱼。**

⭐ 如果 Ally 帮到了你，欢迎在 GitHub 点个 Star，这是对项目最大的支持，谢谢！

<p>
  <a href="https://github.com/Bronya0/ally-agent/releases">
    <img alt="下载 Ally" src="https://img.shields.io/badge/下载_Ally-GitHub_Releases-2ea44f?style=for-the-badge&logo=github">
  </a>
  <a href="https://awesomemygo.dev/apps/ally">
    <img alt="Listed on Awesome MyGo" src="https://awesomemygo.dev/badge.svg" height="28">
  </a>
</p>

前往 [Releases 页面](https://github.com/Bronya0/ally-agent/releases)下载 Windows、macOS 或 Linux 安装包。

## 界面预览

<p align="center">
  <a href="docs/imgs/desktop-preview.webp"><img src="docs/imgs/desktop-preview.webp" width="100%" alt="Ally 界面：深色工作区与浅色首页"></a>
</p>

<details>
<summary>查看四种主题原图</summary>

[浅色 · 蓝色](docs/imgs/desktop-themes/light-blue.webp) · [浅色 · 琥珀](docs/imgs/desktop-themes/light-amber.webp) · [深色 · 蓝色](docs/imgs/desktop-themes/dark-blue.webp) · [深色 · 琥珀](docs/imgs/desktop-themes/dark-amber.webp)

</details>

### 用手机接着聊

电脑上跑着任务，离开桌面也能看进度。用手机发一张报错截图、追加一句要求，或切到另一个工作区，看看 SSH 排查到了哪一步。

<p align="center">
  <a href="docs/imgs/mobile-preview.png"><img src="docs/imgs/mobile-preview.png" width="800" alt="Ally 手机 Web 端示例对话，左侧展开订单修复的工具调用，右侧查看 SSH 排查进度"></a>
</p>

在电脑的「设置 → Web 端」开启服务，用同一可信局域网内的手机扫码。先核对浏览器中的证书 SHA-256 指纹与电脑显示的一致，再输入 API Token。无法核对时请勿继续。

## 主要功能

### 本地编程与远程开发

- 读取、搜索、创建、编辑及删除项目文件，写入受工作区边界、文本匹配和原子写入保护；发行包内置 ripgrep 和 fd，无需额外安装。
- 在聊天中查看可视化 Diff、多文件修改、命令输出与工具失败原因，配合原生文件浏览器和编辑器处理项目。
- 授权 SSH 节点后，读写远程文件、执行命令，并在本机与远端之间批量传输普通文件；支持本机免密、私钥和密码认证。
- 同时管理多个工作区和聊天会话，将复杂任务交给并行子代理。在输入框上方查看最新工具、耗时、上下文、步数和结果，也可以单独停止。子代理缺少决定时由主代理处理，确需你回答才弹出问题。
- 支持短时命令与后台进程，在任务中心查看日志；Windows 自动发现 Git Bash，必要时回退到 PowerShell。
- 会话可选择标准、聊天（禁用所有工具）或实验性 [Python PTC](docs/ptc-mode.md) 模式；会话工具配置优先于全局默认。PTC 需要本机 Python 3，且 Python 本身不受沙箱隔离。
- 已完成的回复可在新对话中分支：继承截至该回复的历史及会话工具配置，共用原工作区，但使用独立会话身份、运行状态和用量记录。

### 模型与对话

- 支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 及兼容服务，也可通过 ChatGPT 登录接入已授权账号的模型。
- 每个工作区独立选择模型；内置 models.dev V2 服务商与模型预设，主动选择预设时自动填充接口、地址及 Token 上限，自定义模型可手动配置。高级设置支持自定义请求头、输出上限字段及 JSON 请求体。
- 支持多个 API Key，按优先级故障转移与冷却恢复；自动识别服务商结构化推理字段，并兼容回复开头的 `<think>…</think>` 标签。
- 支持附件与图片输入，由上游模型判断是否支持图片；生成的图片可在聊天中预览；Windows 支持配置语音转写模型，按住快捷键说话后填入输入框。
- 保存聊天历史，通过全文总结或本地裁剪压缩长会话上下文；Token 统计仪表盘展示用量趋势。
- 会话的系统提示词、工作区目录图和工具集在首次请求时冻结，复用稳定前缀，最高可达 99.9% 的 prompt 缓存命中率。

### 工具与扩展

- MCP 支持 stdio、SSE 和 Streamable HTTP，可通过表单或原始 JSON 配置，并选择向新会话开放的工具。
- 自动发现工作区与用户目录下的 Skills，按需加载技能和引用文件；通过全局记忆保存跨项目知识。内置 `ally-agent`、`ally-playwright-cli`、`ally-anydoc`、`ally-md2other` 等技能。
- 支持网页抓取与 HTTP API 调用，带响应大小上限、超时、重定向限制和每主机限速。
- 在聊天中预览沙箱 HTML、Mermaid 图表和高亮代码块；图表支持滚轮缩放、拖拽平移与双击复位。
- 导入一个 zip 即可安装 JS/TS 插件，在侧栏添加工具页面；通过公开宿主 API 使用 HTTP、存储和工作区访问能力。
- 提供[本地 HTTP API](docs/api.md)，供插件、脚本、IDE 与自动化工具调用，首次集成见 [API 最小接入实践](docs/api.md#最小接入实践)；同一程序支持 [`--headless` 无头运行](docs/headless.md)，服务器无需桌面环境，API 自动开启，`--port` 指定端口；管理 Todo 和持久化定时任务，重启后继续调度。

### 原生桌面体验

- 主界面与常规页面由 Go 和 [MyGo](https://github.com/egoist/mygo) 原生绘制；插件与 HTML、Mermaid、媒体预览按需使用受控 WebView。
- 支持深色、浅色和按本地时间自动切换的主题，以及多种配色；阅读字号和聊天背景图透明度也可调整。
- 欢迎页与桌宠提供大肥鱼、小机器人等内置形象，也可上传自己的图片。
- Windows 与 macOS 支持自动下载更新并提示重启，Linux 提供版本检测与手动更新。
- 可跟随 Windows 或 macOS 系统代理，也可手动配置 HTTP/HTTPS/SOCKS5 代理，统一应用到模型、HTTP 工具、MCP、命令和后台服务。
- 支持中文、英语、日语和韩语界面；默认跟随系统语言，未匹配时回退英语，可在设置中即时切换。

## 开始使用

1. 从 [GitHub Releases](https://github.com/Bronya0/ally-agent/releases) 下载对应平台的软件包。
2. 启动 Ally 并选择一个项目目录。
3. 打开「模型」页，添加模型服务，填写模型名称、API 地址和 API Key，或选择 ChatGPT 登录。
4. 在聊天输入框下方选择模型，发送你的任务。需要远程开发时，先添加 SSH 节点，再在当前工作区勾选授权。

**系统要求：** 当前 macOS 版需要 macOS 13 Ventura 或更新版本（Intel 和 Apple Silicon 均适用）。macOS 12 Monterey 不受支持。

Windows 发行包为 ZIP，解压后运行 `Ally.exe`。macOS 发行包为 DMG，将 `Ally.app` 拖入「应用程序」后打开。应用使用免费的 ad-hoc 签名且未做公证；如果首次打开时被系统拦截，确认下载来源可信后，在「系统设置 → 隐私与安全性」中选择「仍要打开」。Linux 提供 x64 和 ARM64 压缩包，当前需要手动下载和替换版本。

Ally Agent 沿用原有的 `~/.ally_agent` 配置和会话数据。新版每个会话只保存一份精简记录，旧格式仍可读取，打开时不改写旧文件。

常用快捷键：Enter 发送，Ctrl+Enter 换行。桌面聊天中，主代理正在执行时按 Esc 只中断主代理；再按 Esc 才停止剩余子代理。如果主代理已经在等待子代理，Esc 直接停止剩余子代理。

## 大肥鱼陪你写代码

新用户默认使用大肥鱼形象并开启桌宠。可以在「设置 → 通用 → 外观」切换形象、调整桌宠或关闭它。

- 拖动身体移动，点击头部互动；大小和位置会保存。
- 右键菜单支持摸头、主动聊天、查看好感度、调整大小和开关闲聊。
- 工作时显示对应动作，任务完成后提示耗时；摸头与完成任务会积累好感度，各形象分别记录。
- 闲聊使用本地短句，不会自动调用模型。欢迎页和桌宠共用形象；开启桌宠时，欢迎页显示静态形象。

## 插件系统

插件是一个包含清单与页面源码的 zip 包，安装后在侧栏新增页面。使用 JavaScript/TypeScript 编写，不需要编译 Ally 或重启应用；页面通过宿主提供的 `host` 使用 HTTP、插件私有存储、工作区只读访问、事件和主题，AI 与会话能力统一调用[本地 HTTP API](docs/api.md)。

在**插件**页管理插件：导入 zip（也可以直接拖进来）、从已展开的目录安装、导出（可选是否包含插件数据）、启用或禁用、删除。

一个最小的 `plugin.json`：

```json
{
  "id": "my-helper",
  "name": "工单助手",
  "version": "1.0.0",
  "entry": "index.js",
  "menu": [{ "key": "helper", "title": "工单", "icon": "ApiOutlined" }],
  "permissions": { "http": ["api.example.com"], "workspace": "read" }
}
```

入口模块导出 `mount(element, host)`，返回值是卸载函数。

- 清单只认文档列出的键，写了未知键会在导入时报错。
- 未在 `permissions.http` 中声明的主机，HTTP 请求一律拒绝。
- 用相同 `id` 重新导入即为覆盖升级，`host.store` 中的数据会保留。
- 插件页面使用独立的 WebView，通过公开宿主 API 接入能力，不注入旧版 Wails 绑定。请只安装你信任的插件。
- 页面按首次访问创建，最多缓存 3 个插件 WebView；被回收后再次进入会重新加载，插件应及时保存重要数据。

完整说明（`host` API、样式规范与常见坑）见 [docs/plugin-system.md](docs/plugin-system.md)。也可以把这个链接发给 AI 助手，让它帮你写插件。

## 本地构建

需要 Go 1.27.3 和 Python 3.9+，原生 UI 使用 [MyGo](https://github.com/egoist/mygo)。Windows 与 macOS 开发构建可以直接使用以下入口：

| 系统 | 入口 | 产物 |
| --- | --- | --- |
| Windows | `scripts/build.bat` | `dist/ally-native.exe` 与 `dist/tools/rg.exe`、`dist/tools/fd.exe` |
| macOS | `scripts/build.command` | 当前机器架构的 `dist/Ally.app` |

也可以从命令行运行：

```bash
go run .
python scripts/build.py dev
```

全平台发行构建仅在 macOS 上执行，需显式指定稳定版标签：

```bash
BUILD_TAG=v2.1.0 bash scripts/build-all.sh
```

构建会生成 Windows x64/ARM64、macOS Universal/Intel/Apple Silicon 和 Linux x64/ARM64 共七个发行包。更多构建与架构说明见 [升级兼容文档](docs/update-compatibility.md)。

## 许可证

Copyright (C) 2026 Bronya0。

Ally 是采用 [GNU General Public License v3.0 only](LICENSE)（`GPL-3.0-only`）发布的自由软件。你可以依照该许可证使用、研究、修改和重新分发本项目。分发 Ally 或其修改版本时，必须提供对应源代码并保留 GPLv3 许可证声明。

发行包包含采用自身 MIT/Unlicense 条款的 [ripgrep](https://github.com/BurntSushi/ripgrep)。其他第三方资源保留各自的许可证，详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 联系方式

问题反馈、建议或合作请联系：[tangssst@qq.com](mailto:tangssst@qq.com)

## 参考项目

Ally 在部分实现细节上参考了下列项目与工程文章的做法，在此致谢。各项目遵循其自身许可证，Ally 与它们没有隶属关系。

- [Anthropic — Building Effective Agents](https://www.anthropic.com/engineering/building-effective-agents)
- [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)
- [Anthropic — Managed Agents](https://www.anthropic.com/engineering/managed-agents)
- [Kimi Code CLI（kimicode）](https://github.com/MoonshotAI/kimi-code) — 亮色主题色板、图片 token 估算、中断提醒等交互与计量细节
- [Codex CLI](https://github.com/openai/codex) — Responses 协议的会话缓存键与用量字段处理
- [pi](https://github.com/earendil-works/pi) — 编辑模糊匹配、上下文估算、思考档位能力判定、溢出恢复压缩
- [OpenCode](https://github.com/sst/opencode) — 请求头与 User-Agent 等兼容性约定

<sub>大肥鱼社区同人素材来源于 <a href="https://github.com/Small-tailqwq/dsh-deep-whale">dsh-deep-whale</a>，采用 CC BY-NC-SA 4.0；<a href="resources/avatar/whale/README.md">作者署名与素材说明</a>。</sub>
