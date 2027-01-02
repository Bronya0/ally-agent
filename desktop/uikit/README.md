# Native UI kit

Independent native MyGo 1.0 controls, with the exact tested version in the
repository's `go.mod`. Copy the package into another Go project and import it
using that project's module path.
It depends on MyGo and, on Windows, `golang.org/x/sys/windows`; it does not
import Ally packages. The gallery is a repository-specific example and its
imports must be adjusted if copied to another module.
It contains no Ally state or business logic. Do not import host packages or
store application services in the kit; lifecycle and resource acquisition stay
with the application. Platform-specific tray operations are isolated here.
Use the host's `ui.Theme` to supply typography and semantic colors.
Built-in palettes are available through `BuiltinThemes()` and
`BuiltinTheme(ThemeBlue, dark)`. `BuiltinThemeColors` exposes the corresponding
surface, text, placeholder and accent colors for hosts that compose their own
theme. Each call to `BuiltinTheme` returns an independent `*ui.Theme`.

`SectionRail` overlays a virtualized index in an existing right gutter. Only
mount it when the gutter covers `SectionRailInset`; it never reserves space.
Supply stable keys, the current section index, bounded plain-text previews
and a jump callback. Markers keep a fixed width and thickness; hover and
current state change opacity only. Hover highlights and opens a native
preview anchored to the mark immediately. Moving off closes it, and clicks
jump immediately. The rail slides as it grows around its center. Supply `MaxHeight` to keep
marks clear of nearby controls without shifting that center. At its
height limit it scrolls just enough to reveal the current mark. Both use
180ms native motion; opening history places the rail immediately. Manual
rail scrolling remains independent of the document.

Use `StrokeSize` in paint callbacks for repeated lines and bars. Round
thickness once at the current scale, not the two edges separately. Keep
layout, hit areas and spacing in logical units to avoid cumulative drift.
Use `Divider` for full rows and `InlineDivider` with `Grow` beside labels.

Run `go run ./desktop/uikit/_gallery` from the Ally repository to inspect the
standalone gallery in light and dark themes. On Windows, build a GUI executable
with `go build -ldflags="-H=windowsgui" -o dist/uikit-gallery.exe ./desktop/uikit/_gallery`.
The left column shows MyGo controls and the right column shows uikit examples.
The gallery's theme selector offers the Ally accent colors and a warm khaki
palette in both light and dark appearance. It changes both columns together
and does not save app preferences.
Both columns share a scrolling page but keep independent control state,
including when the theme changes. The gallery is a development tool and is not
part of the main application.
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
ui.Theme does not carry. `IconButton` derives the glyph from the requested visual
size (`IconGlyphScale`) and guarantees at least `IconButtonMinHit` (24 DIP) for
the pressable square. `IconButtonSized` and `IconButtonOn` allow callers to set
the hit area and glyph independently when the layout requires it.

ControlHeight, Radius, the Font and Gap scales and the RadiusLarge / RadiusCard / RadiusSmall scale
are shared sizing tokens; components take padding and radius as arguments rather than
baking one page's spacing into them. Choice rows use a subtle accent fill plus a check
for selection; hover and keyboard highlight use the surface hover color. CompactMenu
uses the same popup with a quiet 28-DIP toolbar trigger; its locked argument prevents
opening or changing the value without dimming or moving the trigger. Tabs set
pointer cursors on each interactive item and label.

工作区标签使用 WorkspaceTab，页面内 Tabs 使用 tabs.go 的两套独立样式。

## Desktop visual standards

Follow [Apple HIG](https://developer.apple.com/design/human-interface-guidelines/designing-for-macos),
[Windows Fluent](https://learn.microsoft.com/en-us/windows/apps/design/basics/content-basics),
[Carbon spacing](https://www.carbondesignsystem.com/building-blocks/foundations/spacing/overview)
and [Nielsen usability heuristics](https://www.nngroup.com/articles/ten-usability-heuristics/)
as design guidance. Use [WCAG 2.2](https://www.w3.org/TR/WCAG22/) contrast and target-size
criteria as desktop design targets, not a claim of web accessibility conformance.

- Hierarchy: body 14 DIP; dense list/supporting text 13; metadata 12; title 18,
  page heading 22, display 28. Reserve 11 for tiny title-bar captions, not
  essential information. Host chat prose uses 16 by default. Use weight and
  spacing before adding colors or decorations.
- Spacing: use 4/8/12/16/24 DIP for groups, 6/10 for compact inner alignment;
  use shared 6/12/16 radii for controls, cards and large message/input surfaces.
  Keep trees, tabs and toolbars dense rather than expanding all controls.
- Appearance: neutral reading surfaces; separate secondary ink from placeholder
  ink, with ordinary readable text targeting at least 4.5:1 against its surface.
  Essential icons and focus/selection cues target 3:1. Use accent for actions,
  selection and links, semantic colors for status; don't convey state by
  decoration alone. Check both light and dark, including tinted hover fills.
- Interaction: normal icon hit areas at least 24 DIP; keep the glyph size
  independent. Tight existing rows may use explicit smaller targets with
  sufficient surrounding space. Keep high-frequency actions visible,
  uncommon actions contextual, and native keyboard focus visible without
  highlighting the entire composer. Hover must not shift layout.
- Tooltip: provide missing information, not echo the visible label; use native
  truncation handling for clipped values. Preserve meaningful details and
  accessible labels for icon-only actions.
- Distinguish initial loading, empty collections, empty search results and errors.
  Give the user a short next action for an empty result; never show 'no data'
  during an initial load. Keep destructive actions directly reachable, but
  confirm irreversible removal through the host's existing confirmation flow.
  Provide extra context for compact metadata through a label/tooltip, and
  preserve the full name of a truncated tag.
- Localize fixed UI and accessibility labels, not user paths, model IDs or
  response content. Check translated long labels and device scaling, and let
  native text composition own candidate keys before any app-level picker.
- Avoid extra layers, custom scroll/focus machinery, per-item assets and
  continuous decorative animation. Reuse native controls, shared SVGs and
  mounted state. Review the existing Gallery, narrow windows, long labels,
  keyboard flow, light/dark themes and the relevant layout/performance tests.

## Composite components

These helpers implement the shared surface, spacing, visual hierarchy and
interaction boundaries. Use configuration fields and content callbacks instead
of repeating card, border, scrollbar, hover or caption styles in a page.

| Component | Responsibility | Caller owns |
| --- | --- | --- |
| `FormDialogPanel`, `DialogBody`, `DialogTitle`, `DialogActions` | Bounded form body with optional scroll state, fixed title / toolbar / actions | Open signal, labels, controls, actions |
| `FormField`, `RequiredFormField`, `FormGrid` | Native caption association, stretch and column layout | Draft, validation and stable keys |
| `FilterBar`, `ListItemHeader`, `ListItemCard`, `CardGrid`, `WrapGrid`, `GridCard` | Management toolbar, title/metadata/actions, card layout | Query signal, list data, actions and column choice |
| `MenuFixedGroup`, `MenuScrollingRows`, `HorizontalScroller`, `ScrollableTabStrip`, `ScrollTabs`, `ScrollTabsSignal`, `ScrollToolbar`, `PaneToolbar`, `PaneBar`, `PanelPage`, `PageScroll` | Bounded scroll, wheel handoff, fixed actions, clipping | Caller-owned scroll state and contents |
| `CollapsibleCard` | Framed disclosure that mounts its body only while open and visible | Open/hidden signal and body content |
| `TabbedCard` | Framed tabs that mount only the selected pane while open | Stable tab keys, selected index, open signal, header and body slots |
| `FindBar`, `FindExcerpt` | Extended search toolbar with flags, IME-aware Enter/Escape, custom status and excerpts. Use native `ui.FindBar` for plain search | Search results, focus integration, navigation callbacks. Mount native shortcuts only in the active pane |
| `TimeInput` | Native time segments and separator with shared typography | Bind a persistent time value. The returned `*ui.TimeInputElement` supports focus and segment styling |
| `NavItem`, `CaptionButton`, `NavRailToggle`, `RowActions`, `HoverAction`, `QuietTree`, `IndentedTreeRow` | Native navigation and tree row presentation | Current selection, icons, item identity and action callbacks |
| `ChoiceChipOn`, `SelectionRow`, `ChoiceCard`, `StatusDot`, `StatusInk`, `IndicatorInk`, `FooterBadge` | Consistent state / selection presentation | Tone mapping, label, value, enabled state |
| `EllipsisText`, `PropertyRow`, `PropertySection`, `AttachmentChip`, `CompactNotice`, `CodePreview` | Bounded content display, tooltip, optional actions | Text/image and its resource lifetime |
| `MetricCard`, `MetricValue`, `MetricPair`, `MetricProgress`, `LegendSwatch`, `StackedBars`, `CalendarHeatmap`, `Donut` | Dashboard typography, reusable charts and legend layout | Calculated metrics, formatting, time range |
| `AdaptiveInputCard`, `AdaptiveInputHeader`, `AdaptiveInputBody`, `AdaptiveTextAreaChrome`, `BoundedContent`, `ChipLane` | Framed/inline editor chrome, optional transparent header with reactive themed decorative motif; bounded auxiliary content; keep input mounted during mode switches | Bound native text area, heights, header content/motif, drop callback, shared file hover signal and draft state |
| `MessageBubble`, `TranscriptRow`, `HoverFooter` | Selectable message surface, stable action area and hover/focus reveal | Message content, labels, optional actions |
| `PickerPopover`, `PickerHeader`, `PickerList` | Bounded native popover and virtualized selectable rows | Anchor and signal, item keys, callbacks and matching |
| `ActivityHeader`, `ActivityBranchHeader`, `ActivityTitle`, `ActivitySummary`, `ActivityLiveTitle`, `ActivityLiveSummary`, `ActivityLiveText`, `ActivityLiveRichText`, `ActivityStatus`, `PulsingStatusDot`, `PathDetailRow`, `CompactDetailRow`, `DiffRow`, `DiffSummaryRow` | Compact and expanded chat diffs use DiffLineHeight and DiffRow colors, with subdued context, slightly muted additions and deletions, and neutral line numbers. Deletions use original line numbers, other rows use saved line numbers; zero gutter width hides the gutter for sampled previews. Use `ActivityTreeStyle()` for detail lists, `ActivityDetailStyle()` for compact branch text and `BranchPrefix` with `BranchMarker` for connectors. They share `ActivityTreeGap` and `FontSmall`; titles and inline metadata keep their own sizing. | Event data, formatting, expanded states and labels |
| `TitleBar`, `NavigationRail`, `SidebarSectionHeader`, `DocumentTabsBar`, `PreviewHeader`, `ToolPane` | Native window and pane layout, insets, navigation slots and section actions | Window/route/workspace state, logo, native actions and page contents |
| `TitleText`, `TitleRole`, `SupportingText`, `CodeText`, `CommandValue`, `FieldGroup`, `RequiredFieldGroup` | Semantic text hierarchy, literal code and compound input shells | Text, platform font, actions, control state and validation |

`ActivityLiveRichText` preserves a native single-line paragraph and its inline icons.
Use its supplied text function for animated runs; native run bounds clip the sweep
without measuring text or independently truncating each run. It shares sweep timing,
completion tails and live reduced-motion handling with `ActivityLiveText`. Runs
must be supplied in left-to-right display order. The native paragraph layer owns
its cached content and releases it on unmount. Frame requests originate in the
paragraph's native `Draw` callback, which owns repaint scheduling; the layer effect
only composites the current sweep. Inline icons should declare their text baseline
with `Element.Baseline` instead of resting their bottom on the paragraph baseline.
The paragraph eagerly composes all supplied runs, even with single-line ellipsis.
For long summaries, the caller must bound the supplied prefix using `LayoutWidth()`
from a width-constrained parent and native `Context.ShapeText` in the same font.
Use a conservative width budget and include the crossing run; let the native
paragraph keep ownership of final sizing and ellipsis. Refill on width changes
instead of mounting every hidden entry or imposing a fixed preview count.

`PanelPage` centers management content up to 1024 DIP wide. Use `Icon` and
`Accessory` for the heading and `HeaderActions` for page actions. Use `Secondary`
with the `Primary` tone for an add action in the header and `Quaternary`
for adjacent commands. Reserve solid `ButtonPrimary` for confirmation.
Inactive `NavItem` labels use a softer foreground in dark mode.
Compact `NavigationRail` uses native window dragging on blank space; navigation
buttons and the footer keep their own click actions, and overflowing modes retain
native scrolling. Expanded rails do not act as window drag regions.
`FilterBarOptions.Tabs`
shares the filter row with search. Use `SummaryRow` with compact `ColorTag` metadata for
aligned list details, and `EmptyPanel` for an empty list with optional actions.
Use `CaptionBadge` in the heading accessory for a short count.
`AttachmentChip` bounds its decorated text column and uses native single-line
ellipsis for both names and errors, with full text on hover. Pass original text
instead of pre-truncating it; thumbnails and remove buttons keep their fixed size.

`LayoutWidth()` reads a constrained parent's width during native layout. Use
it inside the parent's children for first-frame sizing or breakpoints that
would visibly jump with a previous-frame `Element.Size()`. Keep the parent's
width independent of the result. `ScrollToolbar` uses native grid tracks to
reserve the fixed badge group and shrink the action group to its minimum content
width before horizontal overflow. Its content box keeps its native min-content
width and the badge group keeps max-content width, so overflow expands the
scrollable area instead of squeezing badges to zero. Fixed actions must not shrink; flexible labels
use native single-line ellipsis instead of subtracting sibling widths.

For example, a management row and a form grid can be composed without custom
visual styles:

```go
uikit.ListItemCard("item", uikit.ListHeaderOptions{
    Title: "Project",
    Metadata: func() { uikit.ColorTag("Ready", uikit.TagOptions{Tone: uikit.Success}) },
    Actions: func() { uikit.Action("Edit", uikit.ActionOptions{}).OnClick(edit) },
}, func() { uikit.FieldNote(description) })

uikit.FormGrid("fields", func() {
    uikit.FormField("name", "Name", func() ui.Element { return uikit.Input(&draft.Name).Element })
    uikit.FormField("group", "Group", func() ui.Element { return uikit.Input(&draft.Group).Element })
})
```

The gallery includes a configured search toolbar, list card, disclosure card
and form dialog; it is an example, not a comprehensive widget catalog. The
component package and its tests do not import the host; a separate Go module
can copy the top-level `uikit/*.go` files and use the tested MyGo dependency
versions. `TestPortableImports` checks all source files, including inactive
platform variants, for forbidden host-package dependencies. The optional gallery needs its `ally-dev/desktop/uikit` import path
adjusted to the new module.

### Ownership and styling

- The application owns values, draft lifetimes, validation and side effects.
  Use signals for state changed by the host as well as the widget. `Bind`
  adapts a plain draft field: `OnChange` writes back; other writes to the
  field are not observed. An editable combobox reports typing, clearing and
  picking through the same value callback.
- `MenuSearch(key, prompt, query)` mounts a signal-bound search input in its own
  input layer, isolated from menu letter-key navigation. Keep it in the fixed
  header and rebuild only matching rows, preserving typing focus and composition.
- MyGo owns interaction: focus, keys, selection, scroll and dismissal. Style
  native components through the theme first. For genuinely custom chrome,
  style the native `Base` parts rather than layering another clickable box,
  hover flag or animation over the stock component. Stable `.Key(id)` values
  identify dynamic rows. An `Element` reference is only valid while mounted.
- Use palette tokens and adaptive colors in styles; compute blends in a
  theme-aware style binding (or in `Draw` with `p.Theme()`). `Checked` is the
  selected appearance; hover cannot replace its selected fill. Don't use a
  layout rebuild to update a color. Keep the window's theme object stable until
  the actual theme changes; setting a new theme pointer every build invalidates
  text styles and repaint even if its colors are unchanged.
- Mount dialog/popover owners outside frequently replaced list/content regions.
  Drive visibility with the native signal. `DialogChrome` applies `FadeInOut`
  to the panel; MyGo fades the backdrop with it. Keep dynamic content inside. Short-lived
  menus can use `PopupTransition` on the panel only. Use `TrackScroll` on the
  native scroll view when switching view fragments must preserve its position.

`FormCard(key, title, note, build, ink...)` groups preferences. `FormRow(key,
title, note, controlWidth, build, ink...)` separates label/help from a control
and returns the control for `OnChange`. Use `FormControlWidth` for selects or
an intrinsic compact slot for numbers and switches. `InlineField` keeps a
caption/control pair together in a wrapping toolbar. Both use native label
association and keep the control under the same parent when wrapping.

`SelectSignal` and `ComboboxSignal` accept an owner-controlled signal and a configuration struct, so external updates do not require remounting the control. Legacy pointer/value helpers remain compatible. `Input`, `Area` and `InputChrome` share visible borders, hover and focus colors.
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
keyboard navigation, focus, popup dismissal and value binding. Select and editable
combobox popups with more than 50 matching options use the native virtual
option list. Its rows own scrolling; the outer popup does not scroll.
Short popups retain intrinsic option sizing; truncated labels reveal their full
text on hover. Use MyGo's
`ui.ScrollView` for other overflow rather than implementing wheel handling.
`SelectField` supports per-option `Disabled`; editable comboboxes show an empty
result hint while still allowing a custom value. Popup entry/exit motion stays on
the framework-owned panel, with pointer and keyboard activation tested during entry.

For file-drop feedback, share a hover signal between `AdaptiveInputCard` and
`AdaptiveTextAreaOptions.FileHover`. The native textarea is the sole drop target;
passive drag hover changes the outer card border in integrated mode or the textarea
border in inline mode without changing layout or accepting drops over the footer.
The integrated card does not change border color on keyboard focus.

PasswordInput combines a native text input and a visibility button. NumberInput
is a thin wrapper around MyGo's NumberInput: numeric editing,
stepping, range validation, keyboard input and accessibility belong to MyGo.
Use the standard inner layout; do not reimplement it to stretch the input.

Checkbox and CheckboxState retain MyGo's selection and mixed-state semantics
with kit typography. Slider and Progress retain MyGo's native drawing, keyboard
input and accessibility; SliderWithValue adds a live formatted readout. SearchField applies the shared input chrome.

`extra_controls.go` provides kit entry points for the remaining common input,
navigation, feedback and data controls, including Autocomplete, TokenField,
date/time inputs, Calendar, ColorPicker, RangeSlider, Rating, Breadcrumbs,
Sidebar, Accordion, List, GridView, Table and Tree.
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
only a host for an existing view; creation and disposal belong to the application.
Basic layout primitives and `Base` parts remain directly available from `ui`.


## Naive 风格公共组件

动态控件用 `.Key(stableID)`；选择值必须绑定持久状态。

- `Action(label, ActionOptions{Tone: Primary, Style: Secondary})`：次要（彩色浅底）、`Tertiary` 次次要（中性浅底）、`Ghost` 透明描边。支持 Small、Round、Circle、Disabled、Loading、Icon。返回原生按钮，可追加 OnClick、Tooltip、Label。
- `ColorTag(label, TagOptions{Tone: Success})`：彩色标签，支持 Small、Round、Borderless、Disabled、Icon、OnClose。
- `Radios(&state.Value, []RadioOption[T]{...}, buttons)`：原生单选组；buttons 为 true 时采用按钮选项外观。支持选项禁用及方向键。
- `Switch(&state.Enabled, "名称")`：原生开关，支持链式 Disabled、Tooltip、OnChange。需要从外部重置开关时，使用 `SwitchSignal(value, label, options)` 绑定已有的布尔 Signal。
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
| 按钮、图标按钮、选项、单选、Tab、Card 行、提问短线 | 悬停、按下、选中时立即更新底色、文字、边框和亮度 | 即时 |
| 侧栏分组标题、树行 | 折叠只更新图标和下级列表，保留标题和操作按钮；可选操作预留位置，避免删除键移动 | 即时 |
| 悬停操作、标签关闭键、消息操作栏 | `HoverVisibility` 原位显隐，刷新时不从透明重播；隐藏按钮用 `HoverAction` 同步禁用 | 即时 |
| 输入框 | 聚焦边框、底色、文字输入、选区和光标即时响应 | 即时 |
| 开关 | 复用 MyGo 原生滑块位移和底色渐变，不叠加第二层位移 | 原生 140ms |
| 短时下拉浮层 | 面板淡入淡出，最多 4–6 DIP 位移，不弹跳 | 180ms |
| 应用内模态框 | 面板和遮罩同步淡入淡出，不位移、不缩放；内容更新不重播。原生警告框和系统对话框沿用平台行为 | 180ms |
| 全局悬浮通知 | 淡入淡出、4 DIP 位移，连续通知的位置平滑过渡 | 180ms |
| 折叠内容 | 小面板可用 Reveal；虚拟列表、长内容不做高度过渡，箭头可用 DisclosureTurn 转向 | 200ms |
| 活动单行转树 | `NewActivityTreeMotion` 随已挂载的单行保留；`Promote` 平移分支滚动区，只淡入标题和新增分支。首行不淡出，列表按最终高度布局；流式刷新、历史重挂不重播 | 180ms |
| 搜索栏、详情面板 | FadeIn 首帧即占最终尺寸，移除不覆盖回流内容；绝对定位的悬浮按钮可同时淡出 | 180ms |
| 主动短距离导航 | ShortGlide 只用于已知一屏内的滚动；跨屏跳转、未测量目标、恢复和精确查找直接定位 | 180ms |

- 只给状态变化添加过渡，不给静态文字、正常输入、流式输出每个 token 加动画。
- 悬停和按下不得改变按钮尺寸、字重、内边距或文字位置；不使用放大、弹跳或循环闪烁。
- 布局需要稳定：按钮／开关不参与压缩，加载占用固定空间；不在相邻按钮之间临时插入加载图标。
- 一个元素、一个动画 key 每帧只设置一个目标。控件显隐可淡入淡出，不用透明度渐变模拟悬停和选中变色。
- 使用稳定的 `.Key(id)`；动画状态交给 MyGo，Element 只由挂载期所有者保存，不创建后台动画线程或手工 sleep。
- 显隐退出期间保留稳定父容器；退出快照不能接收点击或焦点。通知使用原生 ToastViewportBase 管理生命周期。
- 尊重系统 Preferences.ReduceMotion，原生动画 API 自动立即完成；自绘持续动画在 Draw 回调读取 Painter.ReduceMotion()，不在挂载期缓存偏好，实时切换时停止或恢复请求帧。
- 工具标题扫光用于等待和运行中的可见行，首次显示即以 180ms 淡入，固定宽度高光以 2 秒从左向右扫过文字，再停顿 1 秒；扫动时请求 24 FPS，不改变布局、字体、图标或结果样式，结束时状态立即更新，正在扫动的高光扫完当前这一趟即停，不再开启下一趟；快速完成也保留首趟扫光；停顿期间结束不再启动新的一趟，减少动态效果时不扫光。
- 复杂代码编辑器、diff 和长列表保持滚动、输入即时响应，不强制对内容重排添加高度动画。
- 长清单或占据剩余空间的滚动区可用 `FadeReveal`：用只重绘的淡入淡出代替逐帧高度重排，关闭时立即停止交互，动效结束后释放内容；减少动态效果时立即收起。
- 验证至少覆盖过渡中间帧、最终状态、减少动态效果，以及加载期间按钮位置／尺寸不变。

回归测试：`motion_test.go`、`message_animation_test.go`、宿主的 `skill_card_layout_test.go`。

浅色主题强调色须由宿主提供独立配色，不能把深色主题的浅强调色直接与灰色正文混合，否则会失去色相。文字／图标强调色与浅色背景、白色面板对比至少 4.5:1；主操作与开关、选中项共享强调色。普通操作保留中性色，避免整页所有按钮都变成主操作。

有额外信息的 Tooltip 使用 `uikit.Tooltip(anchor, text)` 或侧栏的 `RightTooltip`；重复可见文字的提示改用 MyGo 原生 `TooltipTruncated()`，仅在文字确实被截断时显示。普通提示统一 180ms 淡入淡出，宿主设置 900ms 悬停延迟并关闭连续提示预热，保留键盘焦点和点击／Esc 关闭行为；右侧菜单提示保持右侧定位。公共入口提前挂载原生 overlay 父容器，保证第一个提示也有入场动画、最后一个提示有退场动画。

需要指定方向时，使用 `TooltipWithPlacement(anchor, text, TooltipBottom)`；可选 `TooltipTop`、`TooltipBottom`、`TooltipLeft`、`TooltipRight`。方向为优先位置，空间不足时由 MyGo 自动避让。`Tooltip` 和 `RightTooltip` 分别保持原有上方、右侧行为。

菜单和浮层里的行不要用不加方向的 `Tooltip`：默认提示画在锚点行上方，正好盖住上一行，被 hover 的行还带底色，看起来像两行同时选中。行内放不下的完整文字用 `MenuItemOptions.Subtitle`，确需提示时显式给方向（`TooltipRight`），并先确认那一侧没有要点的按钮。

## 应用菜单

- 普通操作、链接、工作区历史、附加目录、插件分组和 Git 仓库菜单统一走 `MenuButton`，内部使用 MyGo `MenuBase`；`MenuItem` 负责统一外观，框架负责键盘导航、选择后关闭、焦点归还和滚动。
- 动态菜单用 `.Key(id)`；`open` 为 nil 时由控件持有，旧 `*bool` 只接收菜单事件，宿主主动开关用 `MenuButtonSignal`。不要再给菜单触发器挂 OnClick 手工切换开关，也不要给普通菜单项写关闭回调。触发器最终 Disabled 会关闭菜单，锁定外观可用 DimDisabled(false)。
- 选中项保留淡底色与强调色字重，不画前置勾；菜单、Select 和 Combobox 的高亮使用 MyGo 的 MenuHighlight。宿主设好 SurfaceHover 与 Text 后调用 ApplyMenuHighlight，让框架绘制的菜单与 UIKit 使用相同的中性底色和正文色，独立于 Accent。副标题、尾部文本、图标与危险操作颜色在 `MenuItemOptions` 配置，次要文字显式接收宿主色，不借用占位色 TextMuted。
- `MenuOptions` 保留固定宽度、窗口限宽、高度上限、At/Self 对齐和间距；`MenuRow` 给自绘的 Git 状态行等内容提供同一份外观。信息面板仍用 PopoverBase，但其外观可复用 MenuPanel/MenuItemOn，不把信息列表变成可选菜单项。
- 菜单里要固定的表头或底栏用 `NoScroll` 关掉面板整块滚动，固定分组用 `MenuFixedGroup`，中间的列表用 `MenuScrollingRows(窗口百分比, 高度上限, 固定分组高度)`。sticky 分组仍然让面板自己滚，滚动条会跨过表头与底栏，看起来像放错了位置：滚动条要始终属于它实际滚动的那个列表。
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
需要底色代替下划线时使用 A / C 的 `TabsBase`。横向拖动使用 `ScrollTabs` 或 `ScrollTabsSignal`，宿主只保留 ScrollState，MyGo 通过父容器的 DragAxis 区分点击与拖动。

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
- 页面水平溢出使用 `HorizontalScroller` 与调用方持有的滚动状态，不换行挤压内容区。滚轮与标签平移使用 MyGo `ScrollState.Target()` 累加尚未到达的目标位置，保留原生横向/Shift 滚动；到达边缘后将纵向滚轮交还外围滚动容器。
- 当前页面统一采用 C；窗口顶端的工作区标签保持独立样式。

## 标题栏标签与窗口控件

`WorkspaceTabOn`、`WorkspaceTabLabelOn` 和 `FileTabLabelOn` 提供独立的标题栏标签外观；页面内 Tabs 保留 A/C 变体。标题栏标签常规尺寸为 40 DIP 高、64–220 DIP 宽，活跃和悬停背景只改变绘制，不改变命中区和文字布局。关闭动作、标签文字、是否可关闭及提示由调用方提供。工作区原生拖拽采用 8 DIP 启动距离和不透明主题拖影，文件标签仍保留其自有交互。分栏统一使用 `SplitHandleWidth`（10 DIP 命中范围），不增加 1 DIP 分隔线的视觉厚度或改变面板布局。

主题色、状态色、图标按钮和 Tooltip 统一走组件入口。文本对比和状态灯填充是不同的视觉语义，不以固定深色模式色值绘制浅色主题。Tooltip 身份绑定锚点，正文更新不重播动画，且不抢锚点悬停。

Ally 特有的标题栏、工作区历史、终端、通知与启动策略见宿主仓库的 [应用界面约定](../../docs/native-ui-host.md)（复制组件包到其他项目不需要该文档）。

`DragHandle` is a compact native in-window drag grip for editable lists.
Pass an opaque row token instead of row data, and attach native `OnDrop`
and `OnDragOver` to the destination row. The host owns validation, order
updates, and rebinding after a structural edit; the grip never drags the
row contents or native/system clipboard data.

- Mount one `Confirmation` per window and call `Ask` on the UI thread. Windows uses AlertDialog with cancellation as default. Other hosts use system dialogs.
