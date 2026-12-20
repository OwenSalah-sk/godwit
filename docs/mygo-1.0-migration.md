# MyGo 1.0 迁移记录

从 MyGo v0.11.1 迁到 v1.0.0-beta.11（先迁到 beta.4，再升 beta.6、beta.9、beta.10、beta.11，见末尾"升级到 beta.6""升级到 beta.9""升级到 beta.10""升级到 beta.11"）。1.0 的 `ui` 从“每帧重跑整个视图”换成“视图只跑一次、靠信号更新”（见 MyGo 的 `docs-zh/ui/migration.md`）。

## 做法

1. `mygo migrate-ui -write .` 做机械改写（去掉 `c *ui.Context`、链式样式改 `s.*` 属性、改名），留下 `// TODO(mygo 1.0)` 注释。
2. **过渡层 `internal/live`**：Godwit 的状态仍是 `App` 上的普通字段，只在 UI 线程上改。`live` 用一个全局版本号信号桥接：
   - 改状态的地方（处理器、`Post` 进来的函数）调用 `live.Bump()`；`live.Post(post)` 包一层自动 Bump。
   - 依赖状态的显示用 `live.F(func() T)`（文本、属性）、`live.Show`（`if`）、`live.On`（`switch`/按 key 重建）、`live.Style`（样式）、`live.Dynamic`（小块、无输入框/滚动/浮层的叶子）。
   - 输入控件要信号：`live.Sig(&a.field)` 双向同步。控件自己的 `OnChange`/`OnSubmit` 比信号写回字段早，所以处理器开头要先调 `live.Sync()`。
   - `live.H(fn)`：具名处理器包一层，运行后 Bump。
   - `live.Prepare(fn)`：0.x 每帧在视图里顺手算的东西（命令面板的行、选中项夹紧、触发搜索）放进来，每次 Bump 前先跑一遍，绑定再读结果。
   - `live.Page(fn)`：粗粒度的桥，给 0.x 写法的整块页面（设置、引导、联系人侧栏、Wit 侧栏、邮件侧栏、阅读区的头部和附件等）用：任何状态变化后整块重建，**纯打字除外**（`live.Sig` 绑定字符串时只调 `live.Typed()`，输入框的 `OnChange` 处理器也要用 `live.Typed()`），否则输入框会丢焦点。代价：点开关后整块重建，开关会丢键盘焦点，打开的弹出层会重开。邮件列表、阅读区正文、回复栏输入框等重的或有输入的地方不放进 Page。
   - 依赖状态的结构用 `live.On(key, fn)`：key 是决定"长什么样"的状态摘要（页面、是否在搜索、某行数据的 `fmt.Sprint`），变了才重建那一块。输入框不要放进会频繁重建的块里，否则会丢焦点。
   - 代价：任何改动都会唤醒所有绑定（和 0.x 每帧重建相当）；热点路径以后再换成独立信号。
   - 重建一次花钱的块（邮件侧栏）用 `live.PageOn(key, fn)`：key 在每次 Bump（打字除外）后才读，和 `Page` 一样不为打字付钱，key 变了才重建。key 要带上这块建出来时读的所有状态，块多读了什么就往 key 里加（`sidebarKey`，`TestSidebarKeyFollowsWhatItShows`）。
   - 投递进窗口的函数（读的结果、事件）跑完后不立刻 Bump：`live.Post` 把同一帧之前跑的所有函数合成一次 Bump，在下一帧布局前做；窗口隐藏时没有帧，照旧立刻 Bump。投递的函数没改任何绑定读的东西（预读、只换缓存）就调 `live.Unchanged()`，不 Bump。变化频繁、只有少数绑定读的状态用 `live.Topic`：绑定里 `Get()`，改了 `Bump()`，不重建 Page（同步状态 `a.syncTopic`）。
3. **主题**：`theme.ApplySettings(st)` 给窗口装浅色和深色两套 `ui.Theme`（`SetThemes` 跟随系统，或 `SetTheme` 固定一套）；`theme.Of()` 返回 `Adaptive` 令牌，每个颜色是 `style.LightDark` 对，绘制时按当前外观取色，所以只创建一次的样式也会跟着深浅色变。`Tokens.Dark` 在自适应令牌里恒为 false，要按外观分支的地方改用 `LightDark` 颜色或在绑定里读 `c.Theme().Dark`。
   - 字号、密度这些尺寸只在视图创建时读一次：它们变化时由根视图按 key 重建。

## 遇到的问题

- **浮层不继承根元素的样式。** 0.x 里 `c.Root().Style(LineHeight(LineUI))` 对对话框里的文字也生效；1.0 的对话框文字用字体自己的行高（14px 时 16.5 而不是 20.3）。`theme.TestLineUI` 暂时只检查主视图；kit 的浮层要自己设 `LineUI`。可能值得给 MyGo 提 issue（或者 Theme 加 LineHeight）。
- **`style.LightDark` 一个进程最多 224 对**，超出的显示浅色。Godwit 的令牌约 113 对（含 16 个标签色 × 4），加上代码里对自适应颜色的 `.Mix`/`.Over`（每个不同的结果占一对）。要留意别在绑定里不断混出新颜色。
- **自适应颜色的 `.Alpha(n)` 不能超过 1。** `LightDark` 颜色的 A 是乘到主题颜色上的系数，从 255 起，`Alpha(2)` 没有效果；0.x 的 `HoverTint.Alpha(2)` 是“两倍浓”。改成 `theme.Tint(n)`，从两边的具体颜色分别算再配对。
- **Toast 叠放**：1.0 的 `ToastViewportBase` 自己排一列。现在每条 toast 自己绝对定位：旧的叠在最新一条后面、窄一些，悬停、Tab 进来或 Enter 时展开，Escape 收起（`kit.ToastHost` 里的 `stacked`）。toast 根元素以标题为无障碍标签，所以收起时 `tt.HasText(标题)` 仍然为真，测试改为数可见的关闭按钮。
- **`ui.Toast.Data` 没了**，撤销类 toast 的截止时间改用 `kit.ToastDeadline(id, at)`（在 AddToast 之前调用）；`kit.ToastNow` 改成 `kit.ToastClock(func() time.Time)`。
- **`kit.HoverCard` 不能再指定"锚点下方、左对齐"**：1.0 的提示层固定在锚点上方居中，`TooltipBase` 没有放置参数；现在多了一个 `label` 参数（无障碍名称）。**未恢复**，要恢复需要 MyGo 给提示加 Placement。
- **图标式分段标签页**：选中那一项不显示 tooltip（`TooltipBase` 的文字为空时不显示，`kit.tooltipIf`）。
- **richtext 里的链接**是一整段 `ui.Link`，不再有中英文之间的 1/4 em 间距。**未恢复**：拆成几段 Link 会多出 Tab 停靠点。
- **命令面板的 `Keys`**：0.x 会把按下的键"压住"直到松开，防止字母落进下一个输入框。1.0 里被 `OnKey` 接走的键不再交给输入法（`SurfaceEvent.Handled`），所以不需要了。
- **"减少动态效果"**：1.0 在 ReduceMotion 时只去掉位移、缩放、尺寸动画，淡入淡出照常（和 macOS 一致）。kit 的浮层测试改成按这个语义检查。
- **`List.SelectionColor` 在非活动窗口里保持原色**，不会像 0.x 那样褪成"脏灰"，所以 0.x 里专门设的 `InactiveAccent` 不需要了。
- **`InputOpts.Suggest` 改成 `func() []string`**：1.0 的 `ui.Autocomplete` 跟随函数的值；静态切片不会随输入变化。
- **假 web view**：1.0 的 Tester 只放置有原生端的 web view，godwit 拿不到 MyGo 的内部类型，测试里的假 web view 放不上去。kit 加了 `kit.ShowWebView`（默认 `ui.WebView`），测试里换成 `kit.StandIn`（一个以 `kit.StandInLabel(v)` 为标签的盒子）；app 测试用 `webViewAt(tt, p)` 代替 `tt.WebViewAt`。
- **Tester 不能发自动重复的按键**（没有 `KeyRepeat`），`⌘R` 按住只起草一次的保护（`ShortcutRepeated`）测不到了。
- **Tester 用完要关闭**：beta.4 的 Tester 没有关闭方法，带 i18n 目录的应用每个窗口又被 `ui` 包的全局 `views` 强引用，每个 app 测试的整个 App、Env 都留在内存里，当时用 `go:linkname` 把引擎从 `ui.views` 里去掉。beta.6 加了 `Tester.Close()`，`views` 也改成了弱引用，这个 hack 已删除：harness 收尾和 `dropUI` 时调 `tt.Close()`，其余测试用 `newTester(t, …)`（结束时自动 Close）。最后一个测试的 App 仍会被 MyGo 内部某处留到下一个测试，不随测试数增长，`TestHarnessReleasesApp` 只检查之前的。
- **Tester 的 `Texts()`** 不再单独列出和元素文字或占位符相同的无障碍标签，按"标签 + 文字"数个数的断言减半。`PressButton(p, btn, clicks)` 的 clicks 为 2 时是双击。
- **richtext 的 `Autospace`/`runs`** 改返回自己的 `richtext.Span`（文字 + 字距 + 颜色），画的时候再转成 `ui.Span`：1.0 的 `ui.Span` 只有不透明的 `Style`，测试读不出来。搜索高亮 `highlight` 同理，返回 `[]hit`。
- **对话框/弹出层的进出场动画**改用 `s.Enter`/`s.Exit` + `ui.Animate`（删掉了 `kit/enter.go` 的逐帧计算）。

- **普通 `for` 循环里的 key 没用了。** 1.0 只在 `ui.For`/`ui.List` 里认 key，`c.Key(k)` 参数直接删掉了。
- **`ui.List` 的行对不可比较的条目（含切片的 struct）不会因为条目变化而重建。** 邮件、草稿列表的行内容改用 `live.On`，以该行数据的 `fmt.Sprint` 为 key。
- **"5 分钟前同步"**：0.x 任何事件都会重绘。现在同步状态读一个每分钟加一的信号（`minuteTick`），只唤醒这一块，不做全局 Bump（否则设置页每分钟整块重建一次）。
- **撰写窗口**：`NewComposeFrame(view, post)` 的第二个参数从 `w.Invalidate` 改成在 UI 线程上执行函数的 `w.Update`，`cmd/godwit` 要跟着改。
- **侧栏方向键**：行的顺序改成按行在屏幕上的 Y 坐标排序（行可能展开、折叠），不再靠每帧的构建顺序。
- **邮件列表、联系人邮件"接近底部就加载更多"**：按上一帧可见范围判断，滚动时检查；条目变化后用 `afterLayout`（`ui.OnFrame` 等到排版后的下一帧）再查一次，所以第一页没填满列表时也会接着加载。

- **"先交给控件、再比较后保存"的写法在 1.0 里永远不保存。** 例如 `on := r.Enabled; kit.Switch(live.Sig(&on)); if on != r.Enabled { 保存 }`。都改成了控件的 `OnChange`，处理器里先 `live.Sync()`。设置页的下拉框用新的 `settingPick(label, &v, opts, changed)`。
- **顶层对话框开头的 `if !open { return }` 在 1.0 里让对话框永远打不开**（视图只跑一次，那时还没打开）。链接、清空文件夹、命名、退订、外发确认、附件冲突、MCP 发送、回复截止日期、导入、删除视图、放弃编辑、彻底删除、发送警告这些对话框，现在都在调用处用 `live.Show(打开条件, 对话框)`，打开时才创建。0.x"对话框画完再看是否已关闭、关闭就收尾"的写法改成 `ui.Watch` 打开标志从真变假时收尾（MCP 发送、附件冲突、导入、删除视图、放弃编辑）。打开期间会变的部分（按钮禁用、导入进度）用 `live.F` 或 `live.Page`。
- **只构建一次的区域**：草稿预览、发件箱、搜索筛选条、命令面板预览、保存视图编辑器原来不会随状态更新，现在放进 `live.Page`。两个编辑器（规则、保存视图）的预览改用 `live.Prepare(schedulePreview)`，打字时也会更新。迁移脚本留下的 `// TODO(mygo 1.0)` 已逐条核对并清空。
- **设置页的保存** 原来是每帧前后调 `syncSettings` 比较草稿，现在是 `live.Prepare(p.syncSettings)`。
- **侧栏拖放**：拖着邮件悬停在折叠的组上自动展开，改成事件驱动（`mailPage.dragTarget`）。拖到行上时文件夹图标不再变成实心（只保留行高亮）。侧栏是 Page，后台事件会让它整块重建：重建时新行收不到"进入"，所以待展开的计时不随旧行取消。
- **阅读区**：消息展开、折叠的高度收放动画已恢复：`renderMessages` 改用 `ui.For` 按 key（`threadPart`/`threadHistory`）保留各部分，同一封邮件折叠和展开是同一个元素，`Transition{Height: true}` 让它随内容长高缩短；线程打开后才出现的部分用 `Enter(Height(0))` 长出来，离开的部分（展开中的邮件除外，它的原生正文页拍不进最后一帧）用 `Exit(Height(0))` 收起。回归测试 `TestReaderOpenGrows`。流式 Markdown 的打字光标已恢复（beta.9）：`Options.Block` 在段落变化时会重新渲染，`streamCursor` 把正在写的最后一段交给一个只含这一段的嵌套 `markdown.Stream`（`AtOnce`，半截语法照样补全），光标是它的 `InlineMath` 行内对象，跟在最后一个字后面闪烁。这一段因此没有逐词淡入，和 0.11 一样。
- **托盘图标**：`style.Color{A: 255}` 这种字面量在 1.0 的样式属性里会被忽略（没有内部的"已设置"标记），托盘图标变成透明，改用 `style.RGB(0, 0, 0)`。
- **Page 整块重建打断进行中的操作（已知代价）**：任何后台事件投递的函数都会 Bump，设置页、侧栏这些 Page 随之重建。
  - 设置页里正在拖的排序列表（标签、规则）会被取消；测试在按住期间只推进窗口时钟。
  - 打开着的下拉菜单所属的控件被换掉后，菜单项写进的是旧信号。`kit.SelectWith` 现在按字段（`FieldOf`）把选择交给同一字段最新的下拉框（`choosers`）。选项存在渲染里的局部变量时（`settingPick` 的多数调用处），新下拉框不认得旧菜单，旧控件的 OnChange 也随元素销毁了：`SelectOpts.OnChoose` 由菜单项直接调用，`settingPick` 用它从信号取值后保存（`TestSettingPickMenuAcrossRemake`）。
  - MyGo 代码编辑器的 `editor.State` 里带着编辑器实例：同一个 State 重建时，旧编辑器的清理会把新编辑器的 Context 置空，之后一滚动就空指针崩溃。HTML 签名模式改为每次构建用新的 State，只共享 Buffer。
  - AI 总结、翻译和技能输出是流式的，原来每段文字都要通过 `a.post` 投递，而 `live.Post` 每投递一次就 Bump 一次，整个消息头（`messageHead`，一个 Page）跟着重建。总结卡片于是每段都塌一帧，下面的正文 web view 上下跳。现在第一段文字到达时 Bump（卡片要从"思考中"切到有内容），之后的片段改用 `live.Typed()`；投递的函数里调过 `Typed`，`live.Post` 就不再补 Bump；在窗口外调用的 `Typed` 也按 `Typed` 转投给窗口。回归测试是 `TestSummaryChunkKeepsTheHead`，按 `Stats().Made` 检查一段文字新建了多少节点。
  - 以后要根治，就把这些 Page 拆成 `live.On`/`live.F`，或者让后台事件只在改了可见状态时 Bump。
- **"控件改完再比较"还有几处漏网**：规则编辑器的条件字段和触发方式、保存视图编辑器的条件字段，都改成了 `OnChange`。动作行按类型清空/补全字段（标签、转发、文件动作的文件夹和命名）原本在构建时做，现在放进 `live.Prepare(v.fitActions)`，否则"保存"按钮的可用状态读到的是旧值。代理设置的草稿同步移到 `syncProxy`，和 `syncSettings` 一起在 Prepare 里跑；代理地址、排除列表的错误提示改为绑定，跟着打字更新。
- **打字只 `Typed`、不重建 Page**，所以 Page 里依赖输入框内容的部分要用绑定或 `live.On`：设置侧栏的搜索结果按查询词 `live.On` 重建；模型设置里的请求地址预览改为 `live.F`。
- **滑块**：1.0 的 `SliderBase` 在按下时触发一次 `OnChange`，拖动中只改值，松手时再触发。标签颜色条的 `OnChange` 和信号都改为 `Typed`（`live.SigTyped`），否则第一次 Bump 重建 Page 就把拖动断掉了。
- **代码编辑器没有变更回调**：0.x 每帧比较 `Buffer.Version()`，现在 HTML 签名模式在窗口时钟上每 100 ms（`codeLook`）看一次。
- **`ui.List` 会被父级压缩**：空间不够时它缩小并自己滚动。设置页的排序列表（`reorderList`）加了 `NoShrink`，按行高展开、由页面滚动；标签列表另有半窗高的上限。
- **邮件列表回到顶部行**：`Visible()` 的第一行可能只是上一行露出的一条细缝（行间的发丝间隔），所以记下它的下一行。列表重建后在 2 秒内（`restoreFor`）跟着那一行，返回途中新到的邮件插在上方也不会挤动它。
- **阅读区标题收起时**，元信息行完全淡出后用 `ui.Show` 移除（0.x 也是不建），否则读屏和 Tab 还能碰到透明的按钮。规则列表的"编辑"按钮仍然常驻、透明，悬停或键盘聚焦时显示，测试改为按像素判断。
- **MyGo 的悬停提示按节点 ID 记"正在显示谁"**：提示打开时锚点被重建移除，新元素复用了同一个节点 ID，就被当成"已经在显示"，新的悬停卡片不出现。测试在改分类前先把指针移开。值得给 MyGo 提 issue。
- **转换脚本误改**：除了前面记的两处，还有 `ComposeFrame.Origin()`、`Window.Position()` 这类和样式属性同名的方法被改成了 `.Style(s.Origin())`，已改回。`chosenfix` 把一处 `if !…Clicked() { continue }`、一处"菜单里记下链接、构建完再打开"改坏了，已修。

## 进度（2026-12-08）

| 范围 | 状态 |
|---|---|
| `go.mod` → v1.0.0-beta.11，`migrate-ui -write` | 完成 |
| `core`、`backend` 等非 UI 包 | 不受影响 |
| `internal/theme`（自适应令牌、`ApplySettings`、`Tint`） | 完成，测试通过 |
| `internal/live`（过渡层） | 完成，测试通过 |
| `internal/kit` 及其测试 | 完成，测试通过 |
| `internal/richtext`、`webui` 及其测试 | 完成，测试通过 |
| `cmd/godwit` | 编译通过；托盘图标颜色已修；撰写窗口改为 `w.Update` 挂载，登录验证码横幅的拖动改用 `ui.OnFrame` |
| `app` | 编译通过；`TODO(mygo 1.0)` 注释已逐条核对并清空；测试见下 |
| `app` 测试（954 个） | 全部通过（单进程约 170 秒） |
| `mise run check` | `go:check` 通过（gofmt 那步会报已删除未提交的 `internal/kit/enter.go`，提交后消失）；`web:check` 只有 `components` 从上游 shadcn 拉到新版 `input-group.tsx` 一处差异，与迁移无关；所有 Go 测试通过 |
| 运行应用 | `mise run dev` 能启动，日志无错误；界面待人工检查 |

`app` 已手工改完的：窗口框架（`View`、标题栏、侧栏滑动和统一的拖动条、同步状态、更新卡片）、撰写窗口、邮件列表（key 选中、拖出、日期分组标题、右键菜单、快捷键、分页）、草稿列表、搜索头、命令面板、侧栏方向键、标签颜色条。

`app` 已自动处理的：样式属性转换（`attrfix.py`）、255 个处理器闭包加了 `defer live.Bump()`、74 个具名处理器包成 `live.H(...)`、`Deps.Post` 包成 `live.Post`。

### kit 对调用方的 API 变化（app 要跟着改）

- 开关类控件收信号：`Dialog`、`Popover`、`PopoverAt`、`MenuAt`、`Collapsible`、`Switch`、`Checkbox`、`Radio`、`Select`、`Tabs`、`Input`、`TextArea`、`TemplateField`、`DateTimeDialog`、`Palette`、`SidebarItemOpts.Open`、`FieldOpts.Switch`。可用 `live.Sig(&field)` 过渡。
- `PopoverAt`/`MenuAt` 收 `ui.Placement`（`kit.Below(s.Start)`）而不是两个 Anchor。
- `MenuItem`、`PaletteRow`、`Chevron` 收 `func() bool`。
- `Resizer` 改成 `Resizer(size func() float32, ResizerOpts{Gap, Over, Label, OnClick, OnMove, OnEnd}, first, second)`，不再返回 changed/dragging。
- `kit.List` 与 `ui.List` 同签名（items、key、row）。
- `kit.NewFrame` 删除；`kit.DialogShown()` 在绑定里读取会跟随。
- `ChoiceCardOpts.Chosen func() bool` 可替代 `Selected`。
- `GalleryState` 用 `kit.NewGalleryState()` 创建。
- `InputOpts.Suggest` 是 `func() []string`。
- `kit.ShowWebView`（默认 `ui.WebView`）和 `kit.StandIn`/`kit.StandInLabel`：测试用的 web view 替身。
- `kit.ReorderList`：只拖动排序、不选择的列表，即原样的 `ui.List`（规范检查不允许 app 直接用 `ui.List`）。
- `ResizerOpts.OnStep`：方向键的一步（默认当作 OnMove + OnEnd）。侧栏折叠时，右方向键展开它；拖动松手时不再因为有一点拉动就展开（0.x 只对方向键这样做）。
- `PaletteOpts.KeysOn func() bool`：`Keys` 只在它为真时接管输入框（菜单打开时）。

### `live` 的使用要点（踩过的坑）

- 处理器改了状态必须 Bump：闭包里 `defer live.Bump()`，具名函数用 `live.H(fn)`（`fn` 为 nil 时返回 nil）。**以变量或方法值传给 kit 的回调**（`OnClick: tl.click`、`kit.InputButton(opts, a.openPalette)`、`OnKey: p.key`）最容易漏。
- 平台直接调用的 App 导出方法（菜单栏的写邮件、设置、折叠侧栏、关于，通知点击，`SetForeground` 等）自己 Bump。
- `live.Sig` 修过一个 bug：处理器里先 `live.Sync()` 会把字段同步掉，信号自己的 watch 随后看到"没变化"就不 Bump，界面不刷新。现在 `synced.moved` 记着，watch 里补 Bump。
- 0.x 的"视图开头 `if !open { return }`""构建完再看是否关闭、关闭就收尾""每帧做一次的副作用（写剪贴板）"在 1.0 里都只跑一次：用 `live.Show`、`ui.Watch`、`live.Page` 改写。
- Page 在每次 Bump 时整块重建：要在重建之后做的事（例如把焦点放到侧栏的行上）用 `c.Post`；列表的 key 里不要放会频繁变的状态（命令面板的选中项），用绑定跟随。
- 测试：harness 的 `drain` 在跑过投递的函数后 Bump；测试直接改字段（`p.st.X = …`、`h.app.mail.searchOpen = true`）后要自己 `live.Bump()`；导航用 `h.navigate`。
- **在窗口外调用 `Bump`**（测试自己的代码、平台回调）：绑定里会调 `ui.Current()`（`theme.Of()` 等），窗口外跑会 panic。`Bump` 发现不在窗口里时改为 `Post` 到最近建过绑定的窗口（`live.win`，窗口里的组件全部销毁时清空）。
- **`Element.Size()` 每次调用都新建一个信号**：只能在建元素时调一次、存起来，绑定里反复调会一直读到 0（阅读区分段加载、正文高度、滚动位置都踩过）。
- **`Sig` 的三种写回方式**：字符串用 `Typed`（不重建 Page，打字不丢焦点），其余 Bump；`SigChoice` 一律 Bump（下拉框、单选、标签页选的是字符串也要重建依赖它的块）；`SigTyped` 一律 `Typed`（滑块，方向键连续改值时不重建 Page、不丢焦点）。
- **重建时焦点立刻交给新控件**：有焦点的旧控件在重建中被清理时，`kit.KeepFocus` 当场把焦点交给同一字段最新建的控件，所以下一帧之前按下的键不会随旧控件丢掉（`TestKeyReachesControlMadeAnew`、`TestTypingReachesFieldMadeAnew`）；文本框的光标（选区）一并交过去，键落在原来的光标处（`TestTypingAtCaretReachesFieldMadeAnew`）。交接不滚动（`FocusOptions{PreventScroll}`，`TestKeepFocusDoesNotScroll`）。刚重建、还没排版的行站在同一视图的行上次排版的位置，侧栏方向键按这个位置排序（`TestSidebarArrowKeyAsMadeAnew`）。
- **Page 重建后的焦点**：`kit.KeepFocus(el, field)` 让同一字段新建的控件接过焦点（`c.Post` 里聚焦，用代数防止旧的投递抢焦点）；`kit` 的 `Input`、`TextArea`、`Switch`、`Checkbox`、`Select` 通过 `kit.FieldOf`（app 里设为 `live.FieldOf`）自动这样做。失焦时要做的事（规范化地址、拉模型列表）用 `kit.OnBlur(el, field, fn)`：重建时焦点交给新控件不算失焦，否则会"失焦 → 保存 → 重建 → 又失焦"循环。
- **Page 重建后的滚动位置**：`live.Page`、`PageOn`、`DynamicOn` 里的 `ui.ScrollView()` 每次重建都是新元素，滚动位置在元素里，所以从顶部开始（同步状态、新邮件、开关一变就会触发；设置页、侧栏都踩过）。在 Page 之外放一个 `kit.ScrollKeeper`，用 `keep.Track(ui.ScrollView()…, key)` 包住容器：同一个 key 的新容器接着旧容器滚到的位置，换 key（换了一页）从顶部开始，`Reset()` 让下一个从顶部开始（`TestSettingsKeepsScroll`、`TestSidebarKeepsScroll`）。`kit.KeepFocus` 交接焦点时用 `PreventScroll`：滚走的用户不会被拉回有焦点的控件（`TestKeepFocusDoesNotScroll`、`TestSettingsScrollIgnoresFocusedControl`）。
- **测试里直接调用改状态的方法**（`p.openDialog`、`r.toggle`、`p.BreadcrumbUp`、`h.app.back`）或直接改字段后，都要 `live.Bump()`。平台入口（`BeforeClose`、`SignatureHTML`、`SignatureLink`）和富文本/Markdown 的 `OnLink`（`openLink`）现在自己 Bump。
- **测试结束要关闭 Tester**：没关闭的 Tester 上的视图一直订阅 `live` 的全局版本号，之后每个测试的每次 Bump 都会在这些不再出帧的窗口里重建 Page。MyGo 只在出帧时回收样式，单进程跑几百个测试后会 panic（"more than 4M distinct styles in a window"），也让 app 测试慢了 4 倍。harness 的 `unmount`（收尾、`dropUI` 时）和 `newTester(t, …)` 会在测试结束时关闭 Tester；app 测试不要直接用 `ui.NewTester`。
- **测试里不走 harness、直接 `ui.NewTester` 的**，结束时如果还开着对话框，`kit` 的全局对话框计数会一直加着（Tester 不会关闭），下一个测试的 `DialogShown()` 就为真。这类测试结束前要把对话框关掉（`TestComposeSendLater`）。
- **toast 锚点**：`ToastHost` 重建时，旧 host 的清理晚于新面板登记锚点，曾把新锚点删掉（toast 跑到窗口角）。现在每个 `ToastAnchor` 在自己的面板消失时只删自己那一条。
- **点完输入框立刻打字**：`drain` 跑的后台回调可能让页面重建，`KeepFocus` 投递的聚焦要等下一帧，`typeUnder` 在打字前先跑一帧。
- **窗口时钟和应用时钟**：toast 撤销截止、拖到边缘自动滚动、`c.After` 都走窗口时钟（Tester 的 `Advance`），`h.advance` 只推进应用的假时钟，两边都要推进时要各推一次。
- **`kit` 的对话框计数**：对话框在关闭动画中途被移除时计数曾经卡住（`DialogShown()` 一直为真），`countOpen` 改为按每个对话框自己是否已计数来增减。

## 升级到 beta.6

- 编译不受影响，测试全过，没有需要跟着改的 API。
- **`Tester.Close()`** 和弱引用的 `ui.views`：删掉了 harness 里的 `go:linkname` 和"挂载开关"规避，见上文。
- **`OnChange`** 明确为"用户输入的处理器里、控件写信号时"触发，应用自己 `Set` 信号不触发。现有用法都符合。
- **开发版会报"在绑定外读取信号"**，而且把 `Context.Theme()`、`Preferences()`、`Zoom()`、`Modifiers()`、`Direction()` 也算进去。构建时读一次窗口主题拿间距尺寸是有意的（尺寸变化时根视图按 key 重建），这 292 处改成 `ui.Untrack(c.Theme)` 标明。另外修了四处：
  - 联系人行构建时读列表，改为 `Peek`；
  - 阅读区标题的提示是否需要，`Untrack`；
  - AI 图标是否脉动，读 `Preferences`，`Untrack`；
  - 日历读地区，`Peek`。
- `theme.Of()` 保持被追踪：没有 Apply 时它要跟随窗口明暗，所以开发版控制台会留下 `internal/theme/theme.go` 这一条提示。
- 测试里收集 `Tester.Untracked()`/`OwnedWrites()` 时，还发现 toast 叠放列表在每条 toast 构建时写信号，这是有意的，标了 `OwnedWrite()`。`kit/tabs.go` 那条写入发生在 MyGo 的 `ui.Icon` 内部。

## 升级到 beta.9

- 编译不受影响，没有需要跟着改的 API。迁移改动从 92479a71 搬到 main 的 1e08f3f7 上，和 main 新提交的冲突有三处：Wit 页的注释、Linux 不透明 web view 的 `pageViewOptions`（`ui.Color` 改 `style.Color`）、`TestMailListStaysAtTopOnNewMail` 的滚轮（用 main 的帧时钟推进，配 1.0 的 `Wheel` 签名）。
- **`List.KeepOffset`**（beta.8 恢复）：列表停在最顶端时，新邮件插在上方也留在顶端，不跟着原来的第一行往下走。之前用一个监听第一行 key、再 `ScrollTo(0)` 的 Watch 代替，现在换成 `l.KeepOffset(func() bool { return scroll.Y() <= 0.5 })`。它只管同一个列表内的数据变化；列表重建后找回原位置仍靠 `topKey`。
- 还没逐个验证的绕路：beta.7 修了"`ui.Dynamic` 用同一个 `editor.State` 重建后不重绘"，签名编辑器每次新建 State 的做法也许能去掉，但我们遇到的是滚动空指针，未必是同一个问题；beta.7 起 `Dynamic` 重建时保留焦点，kit 的 `KeepFocus` 可能有部分多余。

## 升级到 beta.10

- 导出 API 与 beta.9 相同，编译不受影响；其余改动是各平台后端与渲染的内部修复。
- **内置控件的圆角重新跟随 `Theme.Radius`**：按钮、输入框、分段控件和标签页、菜单和弹出层、列表/树/表格的行，按主题 `Radius` 相对 6 的差值放大或缩小（菜单的 8、分段的 4 跟着动），`s.Radius` 显式设的不变。我们传给 MyGo 的 `Radius` 是 `t.Radius.Lg`（8），所以这些控件从 beta.9 固定的 6 回到 8，和迁移前（0.11 时内置控件取主题圆角）一致。kit 自己设了 `s.Radius` 的组件不受影响。

## 升级到 beta.11

- 只有新增 API，我们的代码不改就能编译，`web/src/mygo.ts` 重新生成后也没有变化。
- 新功能（`ScrollView.FollowEnd`、表格直接输入编辑、标签页拖动排序等）这次都没用上。
- 跟我们有关的修复：
  - 代码设置焦点时，焦点环是否显示会沿用上一次输入的方式，和 0.11 一样。
  - 一帧里的尺寸和滚动变化合成一次通知，监听回调不再连跑两次。
  - 输入框的状态只在变化时才交给系统，不再每帧都交。
  - 窗口关闭后，长期保留的 `ScrollState` 和计时器不再让它留在内存里。
- macOS 最低版本升到 13，和 Go 本身的最低要求一致。Godwit 本来就没有支持更低的版本。
