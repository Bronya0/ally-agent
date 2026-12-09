# Native UI kit

Independent native MyGo 1.0 controls, with the exact tested version in the
repository's `go.mod`. Copy the package into another Go project and import it
using that project's module path.
It depends on MyGo and, on Windows, `golang.org/x/sys/windows`; it does not
import Ally packages. The gallery is a repository-specific example and its
imports must be adjusted if copied to another module.
It contains no Ally state, filesystem access, goroutines, fonts or business logic.
Use the host's `ui.Theme` to supply typography and semantic colors.
Built-in palettes are available through `BuiltinThemes()` and
`BuiltinTheme(ThemeBlue, dark)`. `BuiltinThemeColors` exposes the corresponding
surface, text, placeholder and accent colors for hosts that compose their own
theme. Each call to `BuiltinTheme` returns an independent `*ui.Theme`.

Run `go run ./desktop/uikit/_gallery` from the Ally repository to inspect the
standalone gallery in light and dark themes. On Windows, build a GUI executable
with `go build -ldflags="-H=windowsgui" -o dist/uikit-gallery.exe ./desktop/uikit/_gallery`.
The left column shows MyGo controls and the right column shows uikit examples.
The gallery's theme selector offers the Ally accent colors and a warm khaki
palette in both light and dark appearance. It changes both columns together
and does not save app preferences.
Matched sections share a scrolling page but keep independent input state. At
the bottom, native layout primitives without kit wrappers appear only on the
left. The gallery is a development tool and is not part of the main application.
Its version-specific component inventory and demonstration gaps are listed in
[_gallery/COVERAGE.md](_gallery/COVERAGE.md).

```go
func view() {
    uikit.TabsSignal(tab, uikit.TabOptions{Style: uikit.DefaultTabStyle}, "General", "Advanced").Key("tabs")
    uikit.InlineField("auth", "Authentication", func() ui.Element {
        return uikit.Select(&state.Auth, []string{"API Key", "OAuth"})
    })
    uikit.ComboboxField(state.Group, groups, "Group", "Select or type", func(value string) {
        state.Group = value
    }).Key("group")
    uikit.Dialog(editorOpen, 580, func(panel ui.Element) {
        ui.Button("Close").OnClick(func() { editorOpen.Set(false) })
    })
}
```

`tab` and `editorOpen` are host-owned `*ui.Signal[int]` and `*ui.Signal[bool]`.

Exports. Form controls: Button, IconButton, Select, CompactMenu, editable ComboboxField, Tabs, Segmented,
Checkbox, CheckboxState, Slider, SearchField, PasswordInput, NumberInput, TextField, TextArea, FieldLabel, FieldNote. Chrome: Card,
RowCard, Divider, PageHeader, SectionHeader, EmptyState, BusyRow, Notice, InlineError,
StatCard, KV, Tag, Label, Muted, SectionTitle, HoverRow, SelectableRow. Overlays: Dialog, DialogPanel, Popup, PopupTransition. Menus: MenuButton, MenuOptions, MenuItem, MenuRow,
MenuItemOn, MenuPanel; ActionOn, ButtonOn and IconButtonOn reuse existing button
chrome on framework-owned triggers. CompactMenu keeps its toolbar interface while
reusing MenuButton/MenuItem, including neutral selection, keyboard input and run locks.

Button takes a ButtonVariant (secondary, primary, danger, ghost) and returns its label
element too, for the few call sites whose label colour is not the button's own.
IconButton takes an IconTone and a *ui.SVG: the kit does not know an app's icon table,
so the caller resolves names to images. WarningInk and FaintInk fill the two tones
ui.Theme does not carry. IconButton's size is both the pressable square and the icon
box (IconGlyphScale); IconButtonSized takes them separately, for the compact rows whose
close button needs a ≥22 DIP hit area but must keep its small glyph.

ControlHeight, Radius, the Font and Gap scales and the RadiusCard / RadiusSmall pair
are shared sizing tokens; components take padding and radius as arguments rather than
baking one page's spacing into them. Choice rows use a subtle accent fill plus a check
for selection; hover and keyboard highlight use the surface hover color. CompactSelect
uses the same popup with a quiet 28-DIP toolbar trigger; its locked argument prevents
opening or changing the value without dimming or moving the trigger. Tabs set
pointer cursors on each interactive item and label.

工作区标签使用 WorkspaceTab，页面内 Tabs 使用 tabs.go 的两套独立样式。

### Ownership and styling

- The application owns values, draft lifetimes, validation and side effects.
  Use signals for state changed by the host as well as the widget. `Bind`
  adapts a plain draft field: `OnChange` writes back; other writes to the
  field are not observed. An editable combobox reports typing, clearing and
  picking through the same value callback.
- MyGo owns interaction: focus, keys, selection, scroll and dismissal. Style
  native components through the theme first. For genuinely custom chrome,
  style the native `Base` parts rather than layering another clickable box,
  hover flag or animation over the stock component. Stable `.Key(id)` values
  identify dynamic rows. An `Element` reference is only valid while mounted.
- Use palette tokens and adaptive colors in styles; compute blends in a
  theme-aware style binding (or in `Draw` with `p.Theme()`). `Checked` is the
  selected appearance; hover cannot replace its selected fill. Don't use a
  layout rebuild to update a color.
- Mount dialog/popover owners outside frequently replaced list/content regions.
  Drive visibility with the native signal. `Dialog` provides one opaque
  chrome layer; put any dynamic content inside it, not around it. Short-lived
  menus can use `PopupTransition` on the panel only. Use `TrackScroll` on the
  native scroll view when switching view fragments must preserve its position.

`FormCard(key, title, note, build, ink...)` groups preferences. `FormRow(key,
title, note, controlWidth, build, ink...)` separates label/help from a control
and returns the control for `OnChange`. Use `FormControlWidth` for selects or
an intrinsic compact slot for numbers and switches. `InlineField` keeps a
caption/control pair together in a wrapping toolbar. Both use native label
association and keep the control under the same parent when wrapping.

`Input`, `Area` and `InputChrome` share visible borders, hover and focus colors.
`InputStatus`, `AreaStatus`, `ComboboxFieldStatus` and `InputChromeStatus` accept
normal, warning or error borders in either theme. Validation remains with the
caller, which supplies the explanatory text and clears the status after correction.
`SearchFieldStatus`, `AutocompleteStatus` and `TokenFieldStatus` provide the same
validation states for their respective controls; their shorter counterparts use
`FieldNormal`. Token fields retain their natural height when tokens wrap.
`SelectFieldStatus`, `PasswordInputStatus`, `TextInputBufferStatus` and
`TextAreaBufferStatus` expose the same validation treatment for those controls.

For new Naive-style interfaces, prefer `Action`, `ColorTag`, `Radios`, `Switch`,
`SelectField` and the input helpers above. `Button` and `Radio` remain available
for existing call sites and lower-level composition. The native adapters in
`extra_controls.go` are convenience entry points, not a promise of Naive-style
variants or validation states for every MyGo widget.
For side-by-side fields, use fractional grid tracks and stretch the cell
with `style.JustifySelf(style.Stretch)`; put `style.Width(style.Fill)` on the
control inside that cell.

Prefer MyGo components before composing a replacement. Select and editable
Combobox use `SelectBase` / `ComboboxBase`; Tabs use `TabsBase`; input fields use
MyGo text inputs. This package styles their parts and preserves their native
keyboard navigation, focus, popup dismissal and value binding. Use MyGo's
`ui.ScrollView` for overflow rather than implementing wheel handling.
`SelectField` supports per-option `Disabled`; editable comboboxes show an empty
result hint while still allowing a custom value. Popup entry/exit motion stays on
the framework-owned panel, with pointer and keyboard activation tested during entry.

PasswordInput combines a native text input and a visibility button. NumberInput
is a thin wrapper around MyGo's NumberInput: numeric editing,
stepping, range validation, keyboard input and accessibility belong to MyGo.
Use the standard inner layout; do not reimplement it to stretch the input.

Checkbox and CheckboxState retain MyGo's selection and mixed-state semantics
with kit typography. Slider and Progress retain MyGo's native drawing, keyboard
input and accessibility; SearchField applies the shared input chrome.

`extra_controls.go` provides kit entry points for the remaining common input,
navigation, feedback and data controls, including Autocomplete, TokenField,
date/time inputs, Calendar, ColorPicker, RangeSlider, Rating, Breadcrumbs,
Sidebar, Accordion, FindBar, List, GridView, Table, Tree and OutlineTable.
Autocomplete and TokenField receive input chrome; other adapters use kit
typography where appropriate and otherwise retain MyGo's theme-driven native
look. These are not all individually restyled to match Naive UI. Lists and
tables keep MyGo virtualization, and overlays retain their native focus and
keyboard behavior.

`content_controls.go` exposes Markdown/streaming Markdown, code editor, diff
viewer, rich-text editor and chart plot. The host owns their persistent state,
options and resource lifetimes. These adapters preserve MyGo's theme and native
behavior rather than replacing editor rendering. Image, icon, link, buffered text
inputs, video, modal and popover adapters are in `extra_controls.go`; WebView is
only a host for an existing view and does not change Ally's preview restrictions.
Basic layout primitives and `Base` parts remain directly available from `ui`.


## Naive 风格公共组件

动态控件用 `.Key(stableID)`；选择值必须绑定持久状态。

- `Action(label, ActionOptions{Tone: Primary, Style: Secondary})`：次要（彩色浅底）、`Tertiary` 次次要（中性浅底）、`Ghost` 透明描边。支持 Small、Round、Circle、Disabled、Loading、Icon。返回原生按钮，可追加 OnClick、Tooltip、Label。
- `ColorTag(label, TagOptions{Tone: Success})`：彩色标签，支持 Small、Round、Borderless、Disabled、Icon、OnClose。
- `Radios(&state.Value, []RadioOption[T]{...}, buttons)`：原生单选组；buttons 为 true 时采用按钮选项外观。支持选项禁用及方向键。
- `Switch(&state.Enabled, "名称")`：原生开关，支持链式 Disabled、Tooltip、OnChange。
- `Message(Success, "保存成功", 0)`：原生悬浮信息；返回 ID，可用 `ui.Current().CloseToast` 关闭。更复杂的加载、更新或操作提示使用 ui.Current().AddToast(ui.Toast{ID: ..., Type: "loading", Timeout: -1})。Type 支持 info/success/warning/error/loading。
- `Notification(NotificationOptions{Title: "连接成功", Description: "服务器已连接", Tone: Success})`：窗口内通知卡片，支持操作、关闭和自动消失；负数 Timeout 保持显示。与 Message 共用一个 `Messages` 视口。
- `Messages()`：每个窗口调用一次，负责悬浮提示的统一外观；超时、暂停和无障碍由 MyGo 管理。

语义颜色统一由 ToneColor 提供，Primary 跟随用户强调色，其他语义色分别适配深浅主题。未配置颜色时使用 Default。尺寸单位为 DIP；仅样式保存在此包，不保存跨帧 Element 或 Context。

`SwitchWithOptions` 可配置 Small、Square、Tone、Disabled、Loading。按钮式 Radios 使用相连描边，普通 Radios 使用细环和主题色圆点。

`Quaternary`（次次次要）默认仅显示文字，悬停或按下时显示浅底；`ActionOptions.Selected` 可持续显示选中底色。Card 内的文字操作统一使用此样式，语义颜色保持不变。

## 交互动效约束

所有新增或改动的公共组件遵守本节；动效实现集中在 `motion.go` 和组件内部，页面不另设动画时长。

| 场景 | 行为 | 时长 |
| --- | --- | --- |
| 按钮、图标按钮、选项、单选、Tab、Card 行 | 悬停、按下、选中时底色／文字／边框柔和变色 | 140ms |
| 输入框 | 聚焦边框、底色过渡；文字输入、选区和光标即时响应 | 140ms |
| 开关 | 复用 MyGo 原生滑块位移和底色渐变，不叠加第二层位移 | 原生 140ms |
| 短时下拉浮层 | 面板淡入淡出，最多 4–6 DIP 位移，不弹跳 | 180ms |
| 对话框和持续更新的面板 | 不透明底板；数据显示变化不重播入场动画 | 即时 |
| 全局悬浮通知 | 淡入淡出、4 DIP 位移，连续通知的位置平滑过渡 | 180ms |
| 折叠内容 | 优先原生 Collapsible；已有自定义触发器使用 Reveal 平滑高度并裁剪内容 | 200ms |

- 只给状态变化添加过渡，不给静态文字、正常输入、流式输出每个 token 加动画。
- 悬停和按下不得改变按钮尺寸、字重、内边距或文字位置；不使用放大、弹跳或循环闪烁。
- 布局需要稳定：按钮／开关不参与压缩，加载占用固定空间；不在相邻按钮之间临时插入加载图标。
- 一个元素、一个动画 key 每帧只设置一个目标。先计算目标颜色，再调用 AnimateColor，避免目标互相覆盖。
- 使用稳定的 `.Key(id)`；动画状态交给 MyGo，Element 只由挂载期所有者保存，不创建后台动画线程或手工 sleep。
- 显隐退出期间保留稳定父容器；退出快照不能接收点击或焦点。通知使用原生 ToastViewportBase 管理生命周期。
- 尊重系统 Preferences.ReduceMotion，原生动画 API 自动立即完成，不强制播放。
- 复杂代码编辑器、diff 和长列表保持滚动、输入即时响应，不强制对内容重排添加高度动画。
- 长清单或占据剩余空间的滚动区可用 `FadeReveal`：用只重绘的淡入淡出代替逐帧高度重排，关闭时立即停止交互，动效结束后释放内容；减少动态效果时立即收起。
- 验证至少覆盖过渡中间帧、最终状态、减少动态效果，以及加载期间按钮位置／尺寸不变。

回归测试：`motion_test.go`、`message_animation_test.go`、宿主的 `skill_card_layout_test.go`。

### 小尺寸动画的像素取整案例

2026-10-30：运行状态三线动画在请求 60 FPS 时仍有轻微停顿感。柱高在 9～16 DIP 之间按连续余弦曲线变化，但 MyGo v0.7.3 的 `Painter.Fill` 会将边缘对齐整数物理像素。相邻帧的小数变化被舍去，视觉上变成“保持几帧，再跳一个像素”；曲线在最高／最低附近减速时更明显。循环首尾连续，并非重置跳变。

- 修复：保留原有曲线、1300ms 周期、208ms 错峰和固定布局，改用 `ui.Path + Painter.FillPath` 绘制圆角轮廓，请求 30 FPS。该版本路径绘制按四分之一物理像素量化，配合抗锯齿，比整数边缘能表现更细微的变化；并非无限精度。
- 排查顺序：先检查坐标量化与抗锯齿，再检查曲线端点速度、循环衔接和实际帧间隔；提高 FPS 无法消除整数坐标造成的阶梯。
- 验证：`desktop/thinking_motion_test.go` 覆盖整数取整后边缘相同的两个高度仍产生不同像素覆盖，以及 ReduceMotion 下静止且不持续请求帧。用户运行新版后确认卡顿感已修复；静态截图不能单独证明动画流畅。
- 实现入口：`desktop/composer.go` 的 `runSpinner`、`drawThinkingBar`；周期与错峰集中在 `motion.go`。只请求重绘，不为动画重建布局或创建后台定时线程。30 FPS 是该动画的请求值，窗口实际绘制频率仍由 MyGo 和其他动效共同决定。

### 全局结果提示策略

应用自定义右键菜单统一使用 `uikit.ContextMenu(anchor, build)`，内部复用 MyGo `PopoverMenu` 的文字测量、布局、键盘导航和关闭行为，避免 Windows 原生 owner-draw 菜单测量不足裁切末字。菜单挂在覆盖目标区域的视口，行菜单优先；检查长中文、快捷键、大字号和窗口边缘。组件自带系统菜单不由此入口接管。不得为应用菜单问题直接修改 MyGo 依赖源码。

- 设置页内部切换分区及偏好即时写入静默成功，只在离开整个设置页后提示一次实际保存结果；失败即时提示。
- 查看／打开文件等导航操作不提示成功，失败才提示。
- 手动点击刷新，在异步结果返回且仍有效后提示成功或失败；页面进入、后台同步及变更后的自动重新加载不提示成功。
- 通过 UI 线程的通知队列发送结果，不在发起异步操作时提前报成功。

浅色主题强调色须由宿主提供独立配色，不能把深色主题的浅强调色直接与灰色正文混合，否则会失去色相。文字／图标强调色与浅色背景、白色面板对比至少 4.5:1；主操作与开关、选中项共享强调色。普通操作保留中性色，避免整页所有按钮都变成主操作。

Tooltip 必须使用 `uikit.Tooltip(c, anchor, text)` 或侧栏的 `RightTooltip`，不要直接调用 Element.Tooltip 绕过公共动效。统一 180ms 淡入淡出，保留原生 600ms 悬停延迟、键盘焦点和点击／Esc 关闭行为；右侧菜单提示保持右侧定位。公共入口提前挂载原生 overlay 父容器，保证第一个提示也有入场动画、最后一个提示有退场动画。

需要指定方向时，使用 `TooltipWithPlacement(c, anchor, text, TooltipBottom)`；可选 `TooltipTop`、`TooltipBottom`、`TooltipLeft`、`TooltipRight`。方向为优先位置，空间不足时由 MyGo 自动避让。`Tooltip` 和 `RightTooltip` 分别保持原有上方、右侧行为。

菜单和浮层里的行不要用不加方向的 `Tooltip`：默认提示画在锚点行上方，正好盖住上一行，被 hover 的行还带底色，看起来像两行同时选中。行内放不下的完整文字用 `MenuItemOptions.Subtitle`，确需提示时显式给方向（`TooltipRight`），并先确认那一侧没有要点的按钮。

## 应用菜单

- 普通操作、链接、工作区历史、附加目录、插件分组和 Git 仓库菜单统一走 `MenuButton`，内部使用 MyGo `MenuBase`；`MenuItem` 负责统一外观，框架负责键盘导航、选择后关闭、焦点归还和滚动。
- 动态菜单用 `.Key(id)`；`open` 为 nil 时由控件持有，旧 `*bool` 只接收菜单事件，宿主主动开关用 `MenuButtonSignal`。不要再给菜单触发器挂 OnClick 手工切换开关，也不要给普通菜单项写关闭回调。触发器最终 Disabled 会关闭菜单，锁定外观可用 DimDisabled(false)。
- 选中项保留淡底色与强调色字重，不画前置勾；未选中的悬停和键盘高亮用 SurfaceHover。副标题、尾部文本、图标与危险操作颜色在 `MenuItemOptions` 配置，次要文字显式接收宿主色，不借用占位色 TextMuted。
- `MenuOptions` 保留固定宽度、窗口限宽、高度上限、At/Self 对齐和间距；`MenuRow` 给自绘的 Git 状态行等内容提供同一份外观。信息面板仍用 PopoverBase，但其外观可复用 MenuPanel/MenuItemOn，不把信息列表变成可选菜单项。
- 菜单里要固定的表头或底栏用 `NoScroll` 关掉面板整块滚动，固定分组用 `menuFixedGroup`，中间的列表用 `menuScrollingRows(窗口百分比, 高度上限, 固定分组高度)`。sticky 分组仍然让面板自己滚，滚动条会跨过表头与底栏，看起来像放错了位置：滚动条要始终属于它实际滚动的那个列表。
- MyGo v0.8.1 的 MenuBase 子菜单在 Esc 后离开并回到同一点时漏掉重新展开；模型菜单暂用局部 `HoverMenus` 管悬停归属，子菜单继续使用 ContextMenuBase。仅这一处使用兼容层，不修改依赖。框架修复后，经同点重入、跨供应商、最近使用、键盘选择回归再换回 SubmenuItem/Submenu。
- HoverMenus 与 MenuParts 归当前弹出内容；Element 仅在有效挂载内使用。模型元数据与悬停状态挂在弹出内容上，关闭即随内容释放；不保存模型凭据。
- Windows/macOS 托盘右键菜单用 `TrayMenu` + 按需 `NewFlyout` 自绘，保持中性浅色外观；Windows 以本次右键的鼠标位置为锚点，优先对齐菜单面板左下角（不含阴影），在鼠标所在显示器边缘翻边或避让；FitContent/DPI 尺寸变化后保持同一锚点。macOS 仍按托盘图标居中弹出并由平台避让。基础尺寸为 140 DIP 宽、28 DIP 行高、12 DIP 字号和 16 DIP 图标；显示 DPI 由平台缩放，系统大字体仍参与文字测量与 FitContent。圆角、边框、阴影只画一层，复用 ContextMenuBase 的导航与关闭。Linux AppIndicator 保留可靠系统菜单入口。左键仍唤回主窗口，不全局切换 SetMenuPresentation；桌宠菜单及组件自带菜单不变。

## 可复用托盘菜单

uikit 提供托盘和菜单的完整默认行为。MyGo 就绪后创建，应用退出时关闭：

```go
import "ally-dev/desktop/uikit" // 在其他项目中改为该项目的 uikit 导入路径

mygo.App.WhenReady(func() {
    tray, err := uikit.NewTray(uikit.TrayOptions{
        ID: "my-app", Tooltip: "My app",
        Items: []uikit.TrayItem{
            {Label: "Open", OnClick: showWindow},
            {Label: "Quit", SeparatorBefore: true, OnClick: mygo.App.Quit},
        },
    })
    if err != nil { log.Print(err); return }
    mygo.App.OnWillQuit(func(*mygo.QuitEvent) { tray.Close() })
})
```

默认使用内置模板图标、中性浅色菜单和最大 `480 DIP` 宽度。Windows 菜单锚定右键位置并处理多屏、DPI 和边缘避让；macOS 使用托盘图标锚点；Linux 使用系统菜单。默认左键和右键打开菜单；设置 `OnClick` 可替换左键动作（Linux 的系统托盘菜单由桌面管理）。`Icon` 和 `IconIsTemplate` 可替换托盘图标，菜单项可设 `Icon`、`Disabled`、`SeparatorBefore` 和 `OnClick`。未设 `Key` 时用 `Label` 作身份；动态改名或有同名项目时应提供稳定且唯一的 `Key`。

`Options.Theme` 可返回自定义 `*ui.Theme`，`Font`、`MaxWidth` 可调整字体和宽度；原生辅助功能偏好仍会应用。`Placement` / `Gap` 控制 MyGo 托盘锚点，Windows 默认点击锚点可通过 `CapturePosition` 自定义；要使用 MyGo 锚点可传入 `func() func(*mygo.Window) { return nil }`。`SetItems`、`SetTooltip`、`SetIcon` 可更新内容；`CloseMenu` 只关闭菜单，`Close` 幂等释放托盘和事件。所有方法及回调在 UI 主线程调用，宿主仍负责在退出时调用 `Close`。Linux 系统菜单的分组可用 `NativeSeparatorBefore` 单独覆盖。`TrayMenu` 仍可作为只负责绘制的低层组件使用。

## 页面 Tabs：A / C 两套样式

默认 `Tabs(&state.Tab, labels...)` 使用 **C 紧凑分段**，由 `DefaultTabStyle = TabSegmented` 集中决定。

`TabsWithOptions(&state.Tab, TabOptions{Style: TabNative}, labels...)` 保留
MyGo 原生外观。框架允许通过 `Choice(i)` 配置单个标签，但原生选中下划线仍由组件绘制。
需要底色代替下划线、或需要 `TabOptions.Gesture` 拖动平移时，使用 A / C 的 `TabsBase`。

```go
// A：笔直细线一级导航；二级只以文字色强调。
uikit.TabsWithOptions(&state.Tab,
    uikit.TabOptions{Style: uikit.TabLine}, "对话模型", "图片模型").Key("top")

// C：紧凑底框，一二级选中项均使用主题色浅底与主题色文字。
uikit.TabsWithOptions(&state.Provider,
    uikit.TabOptions{Style: uikit.TabSegmented, Secondary: true}, providers...).Key("provider")
```

- 两套均复用 MyGo TabsBase，保留角色、方向键、Home/End、焦点与 OnChange 行为。
- 选中用原生 `Checked` 样式，与 `Hover` 分开；鼠标停在刚选中的项上时仍显示选中色。
- 一级和二级使用不同强调方式，不叠加两条下划线或两层完整底框。
- 标签字重固定，切换时不改变文字测量宽度；仅颜色／底色／底边平滑变化。
- 页面水平溢出使用宿主现有 tabScroller，不换行挤压内容区。
- 当前页面统一采用 C；窗口顶端的工作区标签保持独立样式。

状态色分为文字色与指示灯填充色。文字／图标使用 Theme.Success、Warning、Danger（浅色模式深一些以保证可读性）；小圆点由宿主 pillDotColor 提供清晰填充色，停用态使用浅灰。不要再在页面里调用固定深色模式常量充当状态文字色；不能把深色文字色直接用于浅色模式的小状态灯。Git 增删、工具结果、计划完成、子代理、更新标记均遵循此规则。

资源树用原生 `Tree.SelectionColor` 设置 18% 主题色浅底，聚焦和未聚焦时使用同一种选中色，保留选择语义、方向键和焦点环。文件内容预览优先原生 List / Table 的虚拟化，不为 Office 文档创建 WebView；仅保留一个有界文档预览，关闭时清空文档数据与列表状态。

## 标题栏工作区标签：填满式标签

`WorkspaceTab` 默认高 44 DIP，顶部留 6 DIP；活跃项使用 Theme.Background，与正文、左侧菜单、右侧资源管理器严格共用底色，顶部两角保留圆角，左右两侧平直并填满自身宽度、与下方衔接，底部不再外扩成弧脚，取消强调色下划线。非活跃项融入淡主题色标题栏，悬停显示圆角背景，右侧显示短分隔线。状态点和关闭按钮始终占据固定槽位，活跃项的关闭按钮常显，非活跃项在悬停或键盘焦点进入时显示；运行中的标签不可关闭。标题字重固定、底边始终预留空间，切换时文字不移动。标题只保留工作区目录名，悬停时 Tooltip 给出完整路径（运行中的标签在路径上一行标「运行中」），同名目录不会认错。页面内 Tabs 继续使用 C 紧凑分段，互不影响。

Tooltip 身份绑定锚点自身的 Local 轻量标记，不用提示文字作为 identity；文字更新不得重播入场动画。提示正文 Unselectable + PassThrough，不抢锚点悬停。Painter.AnimationFrameRate 用于思考等持续装饰动画，不用 Context.Invalidate/Loop 反复重建整页。纯 reasoning token 事件只更新底部计数，不碰正文位置；跟随由听众滚轮意图和列表末尾决定。

工作区标签宽度按名称自然测量（最小 64、最大 220 DIP），不等分剩余空间；只给溢出名称截断，短名称不占固定 100 DIP。顶栏历史菜单每次新建会话／标签，不复用已打开的同路径标签；历史项身份按完整路径区分，同名目录用 Tooltip 展示路径。菜单右边缘对齐触发按钮并向左展开，历史列表滚动，取消旧系统菜单 16 项截断。

标题栏工作区标签无外部横向间隔，命中区填满 44 DIP 标题栏；活跃底色与悬停背景只改变绘制，不改变命中区和文字布局。关闭按钮继续固定槽位、悬停／聚焦显隐。

深色 Tertiary 普通按钮文字采用 TextMuted 向 Text 混合 55%，中性底色使用正文色 8.5% 透明度，避免工具栏按钮像禁用态；浅色普通按钮保持原配色。Card 内 Quaternary 仍然静止透明。底部附加工作区菜单使用原生 MenuBase，对齐触发器上边、菜单下边，并保留 6 DIP 间距，不使用跟随鼠标向下展开的系统菜单。

页面 C Tabs 的一级、二级选中态均跟随 Theme.Accent，统一使用 18% 主题色浅底和主题色文字；不能以中性 Surface/Text 覆盖一级选中态。深浅主题及切换强调色时都应即时更新，未选中项保持中性。

窗口最小化／最大化／关闭按钮必须铺满宿主标题栏高度（宽 46 DIP，最小高 44 DIP），常态绘制宿主传入的不透明 header 背景色，与标题栏共用 palette.headerColor()，不使用透明底色淡出到原生背板。边框／内边距为零，图标与底色同步过渡；关闭悬停为系统红色。普通内容区 Quaternary 按钮仍保持透明，不套用窗口按钮规则。

终端工具的标题命令与回显正文采用独立文字层级：浅色命令行使用 Text 向 TextMuted 混合 30%，回显使用 TextMuted 向 Background 混合 12%；两者对背景对比均至少 4.5:1。深色沿用原配色。折叠／展开、本地／远程命令和服务回显共用此规则；文件代码与 diff 不随终端配色改变。高亮缓存 key 包含基础文字色，避免命令与回显共用缓存后串色。

命令输出（本地与远程）的正文左缘与命令标题动词对齐，折叠／展开均不添加额外左缩进。输出字号为 fsTool - 1（当前 14 DIP，对应标题 15 DIP），与文件代码字号独立；create 的既有轻微缩进不受影响。

标题栏分隔线必须在不透明背景之后绘制：窗口控制按钮用 DrawOver 在底部补画 1 DIP Theme.Border；工作区标签使用独立曲线背景，活跃标签底部不画分隔线。不能只在父容器背景层画线，否则子控件悬停底色会遮住底线。完整标题栏回归需覆盖窗口控制按钮的上下边界及逐像素底线连续性。

启动期间沿用正式窗口标题栏／侧栏和主题背景，不另建品牌 Splash、转圈或闪烁动画；初始化完成后直接填入正文。宿主在创建窗口前读取主题偏好，首帧与原生窗口底色一致。后台初始化保持异步，失败以静态错误信息显示，不留永久加载动画。

思考状态的三条波形线以 Painter.AnimationFrameRate(60) 绘制连续、错峰的余弦波，不保留每轮静止等待段；固定 15×16 DIP 布局，不用 Loop/Invalidate 逐帧重建视图。系统 ReduceMotion 开启时显示静态标记，不继续请求动画帧。

框架升级的自动回归与原生手测项见 [MyGo 升级回归](../../docs/testing.md#mygo-升级回归)。
