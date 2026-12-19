---
status: proposed
---

# 程序和链接可以把草稿或邮件显示在 Godwit 窗口里，但不能发信

用户已经在 Godwit 之外处理邮件：AI 工具通过 `godwit mcp` 起草回复，脚本按 Message-ID 跟踪一封邮件，笔记里的链接指向一个会话。这些流程最后都停在同一步：用户要在 Godwit 里看到草稿或邮件，读完再决定。到现在为止，程序能写草稿（`NewDraft`、`SaveDraft`），却不能把它显示出来；Godwit 也只在自己的窗口里打开 `mailto:` 链接。「程序起草、用户发送」（[0043](0043-program-drafts-approve-and-send.md)）差最后一步：用户得自己去找那封草稿。

所以 Godwit 让程序或链接把一封草稿或邮件放到屏幕上，只走一条路径：

- **一个目标字符串，一个入口。** 要显示什么是一个字符串，`godwit --open` 本来就接受它（`window`、`compose`、通知 ID），现在还接受 `draft:<id>`、`mailto:` 链接和 `godwit:` 链接。只有 `app.App.Open` 处理它。启动、第二次启动（`OnSecondInstance`）、系统交给界面或后端的链接（`mygo.App.OnOpenURL`）、`godwit open TARGET` 和本机 API 最后都到这里。
- **后端通过事件请界面打开。** `core.OpenDraft(draftID)` 和 `core.OpenMessage(messageID)` 先确认草稿或邮件存在（对 `mcp` 角色，还要在访问范围内，见 [0045](0045-mcp-access-scope.md)），再调用 `Options.ShowUI`。后端在有桌面会话时设置它。`ShowUI` 就是托盘的 `showUI`（[0038](0038-backend-process-owns-the-engine.md)）：已连上的界面收到一个 `open.requested` 事件，新字段 `Open` 带着目标；没有界面时，后端用 `--open=<target>` 启动一个。没有桌面会话的后端（通过 SSH 运行的 `godwit --headless`、Linux 服务器）没有 `ShowUI`，两个方法都返回 `ErrNoWindow`（`no_window`）。
- **链接。** `godwit://draft/<id>`、`godwit://message/<id>`、`godwit://message?message-id=<Message-ID>`、`godwit://compose?mailto=…`（或 `to`、`cc`、`bcc`、`subject`、`body`）和 `godwit://reply?message-id=…&body=…&all=1`，都可以带 `account`（地址或 ID）。`mygo.config.ts` 的 `urlSchemes` 在 `mailto`（Godwit 作为系统邮件应用，#1012）之外加上 `godwit`，macOS 的 Info.plist、Linux 的 desktop 条目和 Windows 安装程序都会注册它；MSIX 目前只声明 `mailto`。`godwit://link/…` 仍是 core 给模型看的链接引用，界面拒绝打开它。
- **两个进程都处理链接。** 界面和后端是同一个应用包，macOS 可能把链接交给其中任何一个，和通知点击一样。两边都处理，后端通过 `showUI`。界面在 5 秒内收到同一个目标会丢掉重复的那次（通知点击已经用这个时间窗口），因为 mygo 也会在第二次启动的参数里找到链接。

## 打开窗口的副作用与 egress

显示一封草稿或邮件不发任何邮件，也不会在之后无人值守时发送邮件；草稿保持原来的 revision 和程序标记（[0043](0043-program-drafts-approve-and-send.md)），只有用户在那个窗口里点「发送」才会发出。但显示一封邮件并非完全没有副作用或网络请求：

- 阅读器显示邮件时会把它标为已读（`\Seen`），并按正常规则同步回邮件服务器。
- 若发件人受信任或用户设置允许加载远程图片，阅读器会请求这些图片的远程主机。
- 为了避免外部调用在用户未交互时把邮件正文发给云端模型，`OpenMessage` 和 `godwit://message` 链接打开的邮件会话会在首次显示时抑制自动 AI 摘要、折叠行一句话摘要和快捷回复建议（`noAutoSummary`）。只有用户在界面里主动点击「总结」才会调用模型。`OpenMessage` 通过 `godwit://message/<id>` 与通知点击（`message:<id>`）区分。

`OpenDraft` 和 `OpenMessage` 不写审计行、不需要批准，属于 `full` 角色。它们也在 `mcp` 白名单里，`godwit mcp` 有 `open_draft`、`open_message` 和 `create_draft` 的 `open`。程序最多能把 Godwit 调到前台，这会打扰用户，但程序什么也拿不到：两个方法都不返回草稿或邮件的内容。撰写窗口开着时，`RequestMCPSend` 拒绝这封草稿（`mcp_send_composing`），所以打开草稿不会变成一种发信途径。

在访问范围下（[0045](0045-mcp-access-scope.md)），范围外的草稿或邮件和不存在的一样：同一个错误，什么也不显示。

外部 `godwit://reply` 和 `godwit://compose` 链接生成的草稿会标成来自程序的草稿（`FromProgram = true`，见 [0043](0043-program-drafts-approve-and-send.md)），通过仅限 UI 角色的 `NewProgramDraft` / `NewProgramMailtoDraft`（内部复用 `withProgram(ctx)`）创建，避免外部链接静默塞入一封看起来像用户自己写的「全部回复」或预填草稿。链接里的正文是纯文本，其中的链接引用会被拆掉（`core.TextToDraftHTML`），这样发送草稿时不会把预先埋下的 `godwit://link/` 展开成用户邮件里的链接。普通 `mailto:` 链接仍按用户操作处理，不打程序标记。

## 按 Message-ID 查找

`FindMessagesByMessageID` 按 RFC 5322 Message-ID 找邮件，带不带尖括号都可以，也可以是 `mid:` URL（RFC 2392）。它查所有账户，因为同一封邮件在每个收到它的账户里各存一份；`mcp` 角色只查访问范围内的邮件。搜索没有运算符语法，这次也不加：`SearchQuery.MessageID` 是一个筛选条件，搜索词正好是一个带尖括号的 Message-ID（从邮件头粘贴来的）时，找的是这封邮件，而不是引用它的邮件。

## Considered Options

- **一个只给界面的方法，由后端转发**：后端只能通过事件调用界面，托盘已经在用「事件加上兜底启动」。再开一条通道就要多管一套生命周期。
- **没有界面连着时拒绝**，像审批的 `ErrNoUI` 那样：审批要等用户，所以不能在用户看不见时开始。打开窗口本身就是这个请求，通知点击也会启动界面，所以 `OpenDraft` 照做。
- **把 `mailto:` 链接生成的草稿也标成程序草稿**：在浏览器里点 `mailto:` 链接是用户自己的操作，和点邮件里的链接一样。`godwit://reply` 和 `godwit://compose` 支持预填正文、`all=1` 和指定账户，所以它们会标成 `FromProgram = true`；写草稿的脚本也应使用本机 API。
- **`msgid:` 搜索运算符**：Godwit 的搜索框没有运算符，加一个会让用户期待更多。筛选条件和「粘贴的 ID」规则已经够用。

## Consequences

- `godwit open TARGET` 为 TARGET 启动一个界面进程，它把目标交给正在运行的界面（`OnSecondInstance`），或者自己成为界面。只有默认数据目录保证只有一个界面；用 `--data-dir` 时，每次调用都会在同一个后端上再启动一个界面。
- 后端用一个参数 `--open=<target>` 启动界面：mygo 会把单独的、属于 Godwit scheme 的链接参数当作又一个要打开的链接。
- MSIX 的 `godwit` 协议声明（`msix.yml` 里的 `uap:Protocol`）没有加，商店版暂时打不开 `godwit:` 链接。
