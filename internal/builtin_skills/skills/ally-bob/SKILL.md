---
name: ally-bob
description: 用 Bob 编写或修改 .pipe 脚本，制作 3D 模型、可打印零件、游戏资产和产品渲染图。
type: 3d-modeling
whenToUse: 用户需要参数化建模、3D 打印、场景布光、渲染或导出 GLB、STL 等三维文件时。
---

# Bob

沿用 [Bob 官方技能](https://github.com/Bndrwe/bob/tree/main/skills/bob) 的工作流程。语法、参数和导出能力以当前安装的 Bob 为准。

1. **查一次。** 用 `command` 运行 `bob spec`，按任务把需要的操作和主题合并查询，例如 `bob spec gear thread`。沿用已有结果，遇到版本差异再查 `bob --help` 或对应主题。做户外场景或游戏套件时按需参考官方技能目录中的 `scenes.md`。
2. **建模并预览。** 用 `create` 或 `edit` 在工作区维护一份可继续修改的 `.pipe`。用 `bob eval --preview --render preview.png scene.pipe` 一次完成检查和预览。文件名随项目调整，避免覆盖无关文件。
3. **集中修正。** 对照需求核对尺寸、实体数量、孔洞和接合处，处理警告。用 `read` 查看预览图，检查取景、材质和光照。合并修改后再预览。
4. **一次交付。** 按需一起导出成品，例如 `bob eval -q --render final.png --out model.glb scene.pipe`。确认产物后给出源脚本和成品路径。

如已配置 Bob MCP，可用 `ToolSearch` 查询实际工具定义，再用 `ToolExec` 完成同一流程。复用返回的图片和已有场景，后续只提交工具支持的增量修改。没有可用的 CLI 或 MCP 时，说明缺少的依赖并提供[官方安装入口](https://github.com/Bndrwe/bob#readme)，未经验证的脚本标明尚未运行。
