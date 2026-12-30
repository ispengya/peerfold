# 目录示意图

[文档目录](../README.md) · [项目首页](../../README.md)

[`overview.png`](../../assets/readme/overview.png) 是目录汇聚概念图，由内置 imagegen 工具生成，展示实际的「设备名 / 共享名 / 文件」层级。它不是应用截图，也不表示文件会被复制到挂载端。首页的 Mermaid 图展示用户和 Agent 的访问方式，[架构文档](./architecture.md#连接与数据流)展示服务端的转发路径。

配图使用浅底与深绿，延续桌面端配色。生成提示词如下，后续调整时应保留目录层级、名称与文件留在原设备的语义。

```text
Create a polished flat vector-style product explainer illustration for the README of peerfold, an open source filesystem tool. NEW illustration, not a screenshot. Landscape 1600 by 800, generous margins, warm off-white background #f6f8f5, forest green #087664, muted sage borders #dce5dc, charcoal text #20372f. No gradients, no 3D, no glow, no decorative texture, no giant marketing heading, no logo. Precise clean readable typography and crisp thin line icons. Layout: left third two small vertically stacked source-device panels, middle a simple merging connector, right half a large elegant file-browser panel. Source panel 1 has laptop icon, label 'MacBook', sublabel 'macOS', and ONE green folder icon labeled 'docs'. Source panel 2 has server computer icon, label 'Linux', sublabel 'Linux', and ONE sage green folder icon labeled 'projects'. Two subtle rounded lines from these panels merge into ONE right pointing arrow to the file browser, representing aggregation (not file copying). File browser title exactly 'Peerfold Drive'. In file browser show a clear nested directory tree, with EXACT nesting: at first level folder 'macbook', its child folder 'docs', its child file 'notes.md'; at first level folder 'linux', its child folder 'projects', its child file 'main.go'. All names lowercase as specified. Use pale green row highlights on the two first level folders, sensible hierarchy guide lines and small folder/file icons. This must explain that folders on multiple computers appear in one local directory. No server or cloud icon, no sync arrows, no transfer animation, no upload symbols. A single small quiet footer caption centered at bottom exactly 'Files stay on their original devices.' Nothing else. Beautiful spacious composition that remains readable at GitHub README width 850px. Avoid unnecessary nested bordered cards, avoid dense captions.
```
