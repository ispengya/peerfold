# Peerfold 配图

[文档目录](../README.md) · [项目首页](../../README.md)

## 首页与架构

- [多主机挂载示意图](../../assets/readme/workspace.svg)用三种颜色对应原主机目录和挂载路径。底部展示同一个本机 Agent 对这三台主机上的文件进行读写的例子。
- [系统架构图](../../assets/readme/architecture.svg)用绿色单向箭头表示目录变化的传播，蓝色双向箭头表示文件请求和响应。命令行和挂载端都通过服务端访问共享。

两张图都是独立 SVG。修改示例时，请同步更新[首页](../../README.md)中的设备名、共享名、路径和图片替代文字。

## 使用指南中的目录示意图

[`overview.png`](../../assets/readme/overview.png) 展示「设备名 / 共享名 / 文件」层级，原文件留在共享主机。该图由内置 imagegen 工具生成。

配图使用浅底与深绿，延续桌面端配色。生成提示词如下，后续调整时应保留目录层级、名称与文件留在原设备的语义。

```text
Create a polished flat vector-style product explainer illustration for the README of peerfold, an open source filesystem tool. NEW illustration, not a screenshot. Landscape 1600 by 800, generous margins, warm off-white background #f6f8f5, forest green #087664, muted sage borders #dce5dc, charcoal text #20372f. No gradients, no 3D, no glow, no decorative texture, no giant marketing heading, no logo. Precise clean readable typography and crisp thin line icons. Layout: left third two small vertically stacked source-device panels, middle a simple merging connector, right half a large elegant file-browser panel. Source panel 1 has laptop icon, label 'MacBook', sublabel 'macOS', and ONE green folder icon labeled 'docs'. Source panel 2 has server computer icon, label 'Linux', sublabel 'Linux', and ONE sage green folder icon labeled 'projects'. Two subtle rounded lines from these panels merge into ONE right pointing arrow to the file browser, representing aggregation (not file copying). File browser title exactly 'Peerfold Drive'. In file browser show a clear nested directory tree, with EXACT nesting: at first level folder 'macbook', its child folder 'docs', its child file 'notes.md'; at first level folder 'linux', its child folder 'projects', its child file 'main.go'. All names lowercase as specified. Use pale green row highlights on the two first level folders, sensible hierarchy guide lines and small folder/file icons. This must explain that folders on multiple computers appear in one local directory. No server or cloud icon, no sync arrows, no transfer animation, no upload symbols. A single small quiet footer caption centered at bottom exactly 'Files stay on their original devices.' Nothing else. Beautiful spacious composition that remains readable at GitHub README width 850px. Avoid unnecessary nested bordered cards, avoid dense captions.
```
