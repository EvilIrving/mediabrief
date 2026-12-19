# MediaBrief

跨端原生桌面端（Go 1.27.5 + NSGo v0.7.0，覆盖 macOS 与 Windows），核心是对话式媒体探索 Agent、双端各自最优的本地语音转录引擎与摘要优先的整理流程。架构与构建导览见 `README.md`，Figma 设计稿为 `https://www.figma.com/design/USJKuSY4HYmmO03dOdmuUh`。

## 桌面交互与视觉规范

- 遵循 Apple macOS 人机交互规范，聚焦主流桌面体验，除非明确要求否则不额外展开少数群体无障碍适配（VoiceOver、读屏、RTL、减弱动态、高对比度）。
- 优先使用 NSGo v0.7.0 原生桌面控件，不手搓网页式表单或假装饰：窗口采用 `nsgo.WindowTitleBar(core.TitleBarHidden, ui.HeaderHeight)`、`nsgo.WindowMaterial(core.WindowMaterialSidebar)` 与 `ui.SidebarShell`；原生菜单栏与右键菜单走 `desktop.SetApplicationMenu` / `desktop.PopupMenu` 并用 `cx.OnKey` 镜像 Windows 快捷键；设置使用 `ui.SettingsDialog` + `ui.Settings` 分组弹窗，修改即刻生效不设全局提交控件，高级项仅在自定义模式下渐进披露；主阅读区用 `ui.ResizablePanelGroup` 拖拽分栏、`ui.Tabs` 分段切换并开启 `Selectable: true` 支持正文选词拷贝；空状态支持 `OnFileDrop` / `desktop.OnOpenFiles` 直接拖放本地文件。
- 界面零装饰冗余与零虚假状态：不放置 `lucide.Sparkles` 星星图标、重复标题、营销徽章、假示例标签、未接线控件或过期路径提示（如 `~/.mediabrief`）；所有引擎与工具状态（`已就绪` / `未安装` / `待配置`）直接绑定真实运行时探测结果。
- 主题色在浅色与深色（含 macOS 毛玻璃半透明侧栏）两种外观下都清晰可读：深色半透明材质上的次级与弱化文字使用基于主文字色的半透明衰减（如 `darkText.Faded(...)`），不使用固定暗色。

## 跨端与验证

- 任何 UI 与底层改动都要同时保持 macOS 与 Windows 四端通过，运行命令统一带 `GOWORK=off`：
  - `GOWORK=off go test -count=1 -race ./...`
  - `GOWORK=off go tool nsgo check -target macos_arm64,macos_x64,windows_x64,windows_arm64 apps/mediabrief`
  - `GOWORK=off go tool nsgo build -target macos_arm64,windows_x64 -skip-installers macos,windows apps/mediabrief`
- 单元测试和编译通过不构成 UI 验收：改动界面后打包并实机启动 `MediaBrief.app`，分别在浅色与深色外观下截图目视核对标题栏、毛玻璃侧栏对比度、设置弹窗与交互状态。
