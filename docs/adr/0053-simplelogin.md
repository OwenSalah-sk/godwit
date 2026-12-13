---
status: proposed
---

# SimpleLogin 别名：转发来的邮件、回复和用别名写新邮件

[SimpleLogin](https://simplelogin.io)（也可自建）给用户很多**别名**。发到别名的邮件被转发到用户的一个或多个真实地址，即它的**邮箱**（mailbox），From 换成一个**反向别名**：SimpleLogin 自己的一个地址（如 `do-not-reply_at_shop_example_abcdwxyz@simplelogin.co`），代表这个别名下的那位发件人。邮箱发给反向别名的邮件，由 SimpleLogin 以别名为 From 转给真正的通信方。别名多的用户想看出一封邮件经过哪个别名、真正的发件人是谁，想用别名回复，也想用别名写新邮件。

邮箱通常就是某个 Godwit 账户自己的地址，所以别名既不是一种新账户，也不是**发件身份**（ADR 0047）：身份只改直接发给收件人的邮件的 From，而用别名发的邮件必须以反向别名为收件人发给 SimpleLogin。我们加一个可选的 **SimpleLogin 集成**，把别名当成经某个账户发信的一种方式。

## 决定

**用户给出 API key 之前，集成是关的。** 它的设置（开关、实例的 base URL：`https://app.simplelogin.io` 或自建的地址）是单独的一行设置（`settings` 的 `simplelogin` 键）；key 和其他凭据一样存在钥匙串里（`<install>/simplelogin`），从不返回，日志和错误里会被脱去。打开时先用 key 读一次邮箱和别名：SimpleLogin 拒绝的 key 什么都不保存。

**外发：只到 base URL 的主机，只在打开时。** 请求走用户的代理（`proxyClient`），key 放在 `Authentication` 头里，从不跟随跳转（Go 会把这个头带到任意主机）。打开期间，Godwit 在启动两分钟后自己刷新一次邮箱和别名的缓存，之后每小时一次；关上时谁也不问，缓存也被丢掉。会出去的内容：key（每次请求）；别名前缀、名称、备注、邮箱和可选的网站主机名（创建别名时）；某位通信方的名字和地址（建反向别名时，即用户用别名写新邮件发出时，或通过 `ReverseAliasFor`）。这些通信方 SimpleLogin 本来就会知道：邮件经过它。每个会访问 SimpleLogin 的本机 API 调用在请求前写一行带主机名的审计记录（ADR 0003）；写不进去就不发请求。这个开关是用户给出 key 时自己要的连接，不是 Godwit 自己发起的。

**转发来的邮件按头识别，按缓存采信。** SimpleLogin 给它转发的邮件加 `X-SimpleLogin-Type: Forward` 和 `X-SimpleLogin-Envelope-To: <alias>`（用户要求时还有 `X-SimpleLogin-Original-From`）。同步时和其他头一起取这三个字段，只对这类邮件写一行 `simplelogin_mail`：别名、SimpleLogin 声称的发件人（取自 Original-From，SimpleLogin 会删掉发件人自己写的这个头再写自己的；没有时只从反向别名的显示名取名字，`Name - local at domain` 取 Name，地址不取：用户选「仅名字」格式时，这个显示名就是发件人自己写的，里面的地址只是对方的说法，阅读器仍显示反向别名）和反向别名。每封转发邮件多一条语句，其他邮件不多任何开销，集成关着也照样记录，任何列表查询都不变。谁都能写这些头，所以只有别名在缓存的别名里、反向别名在用户的 SimpleLogin 转发所用的域名下（API 给出的反向别名的域名：别名最近的活动、Godwit 建的联系人）时，并且接收方的认证没有判这封信的 From 失败（同步时按 Authentication-Results 记在 `simplelogin_mail.auth_failed`，不看用户能改的安全判定：From 在 SimpleLogin 的域名下却不是它发的，头都是发件人自己写的）时，这一行才被采信（`Trusted`）。不要求认证通过：有的收信服务器不写 Authentication-Results。只有被采信的行才按「经别名转发」处理，或算作已知的反向别名。拿到这些头之前同步的邮件，在缓存知道别名和域名后补标一次：从全文索引里找 From 在这些域名下、收件人或抄送是某个别名的邮件。只有别名或域名变化时才再跑。

**用别名的草稿给用户看用户的视角，发件箱发 SimpleLogin 要的样子。** `simplelogin_drafts` 把草稿绑到一个别名上（`SetDraftSimpleLoginAlias`，或下文的回复）。写信窗口从另一个账户选别名时用 `SetDraftFromSimpleLoginAlias`：换到别名所走的账户和绑定别名在同一次写入里完成，要么都成功要么都不变，草稿不会停在新账户的真实地址上（#1080）；`Draft.SimpleLoginAlias` 给出它，`Draft.From` 显示别名，所以写信窗口、MCP 发送确认和发送检查看到的都是 From 别名、To 真实的人。草稿进入发件箱时：

1. 在发送拿锁之前，每个还没有已知反向别名的收件人先得到一个：SimpleLogin 建联系人（`POST /api/aliases/:id/contacts`），Godwit 缓存它。SimpleLogin 拒绝的收件人（套餐限制、无效地址）以 `ErrSimpleLoginRecipient` 和 SimpleLogin 给的原因停止发送。
2. 生成的邮件 From 是账户自己的地址，每个收件人、抄送和密送换成它的反向别名，别名本身去掉（它就是用户）。信封发件人和所有邮件一样是账户地址。这时仍没有反向别名的收件人是 `ErrSimpleLoginRecipient`，什么都不入队：原样发出，对方会收到来自邮箱真实地址的邮件。Reply-To 去掉，SimpleLogin 转发时本来也会去掉它。
3. SimpleLogin 把 From 换成别名，把收件人和抄送里的反向别名换回真实地址。

在发送时转换，草稿保持可读，用户可以随意改收件人；发件箱条目保存的是转换后的邮件，所以重试和至多发送一次（ADR 0006）都不变。已知的反向别名是缓存的联系人，以及对一封被采信的转发邮件，它的 From、Reply-To、收件人和抄送里所有在反向别名域名下的地址：SimpleLogin 把这些地址（别名除外）都改写成这个别名的反向别名，所以回复全部不需要任何请求。

**宁可拒绝，也不泄露。** 集成关着（`ErrSimpleLoginOff`）、别名不在缓存里（`ErrSimpleLoginAliasNotFound`）、账户地址不是别名的邮箱之一（`ErrSimpleLoginMailbox`：SimpleLogin 会丢掉这封邮件，只发邮件告诉用户）时，用别名的草稿被拒绝。

**回复自动跟着别名。** 回复、回复全部或转发一封被采信的转发邮件时，草稿创建时就绑到它的别名，别名从收件人里去掉；收件人恰好是同一个别名的反向别名的回复（继续用别名发过的邮件）也一样。收件人已经是反向别名。在写信窗口里换一个 From（`SetDraftFrom`、`SetDraftAccount`）就解除绑定。

**本机 API。** `full` 得到 `SimpleLogin`、`SetSimpleLogin`、`RefreshSimpleLogin`、`ListSimpleLoginAliases`、`SimpleLoginAliasOptions`、`CreateSimpleLoginAlias`、`ToggleSimpleLoginAlias`、`ReverseAliasFor`、`GetSimpleLoginForward`、`SetDraftSimpleLoginAlias`、`SetDraftFromSimpleLoginAlias`、`SetSimpleLoginMailbox` 和 `SimpleLoginMailboxes`。`mcp` 得到 `ListSimpleLoginAliases`（读缓存：不发请求）和 `SetDraftSimpleLoginAlias`（写草稿，像 `SetDraftFrom` 一样审计；之后的发送仍受 `RequestMCPSend` 和用户的「通过 MCP 发送」设置约束）。`mcp` 方法里只有 `RequestMCPSend`（用户把 MCP 发送设为直接发送时）会访问 SimpleLogin：用别名发信时为新收件人建反向别名。这和 `full` 的 `Send` 一样，请求前写一行 `SimpleLoginContacts` 审计记录（目标是草稿，目的地是主机名），写不进去就不发请求。`events.SimpleLoginChanged` 通知界面重新加载。

**转发来的邮件是它所在账户的一个邮箱（ADR 0052 的机制）。** `SimpleLoginView(account, alias)`（`View{Unified: "simplelogin:<account>[:<alias>]"}`）列出账户收件箱里属于某个被采信转发的会话，一个别名的或全部的。它的模式是集成的一个设置（`SetSimpleLoginMailbox`：默认 `also`；`only`；`off`），含义同 ADR 0052：`only` 把这些会话移出账户的收件箱视图，它们的未读从 `Unread` 挪到 `Folder.MailboxUnread`，全部收件箱和它的计数仍包含它们；`only` 身份和 SimpleLogin 邮箱在这里共用一个条件（`inboxHidden`），所以邮件不会被数两次。`SimpleLoginMailboxes` 给侧栏每个有这类邮件的账户一行、每个有邮件的别名一行，各带它们会话的未读数，来自 ADR 0052 对账户收件箱未读邮件的同一遍读取（`mailboxCounts`，顺便读出每封邮件被采信的别名）。和身份邮箱一样，视图从一次读出的集合列出会话（`slThreads`，由只含转发邮件的 `simplelogin_mail` 驱动），收件箱的 `only` 排除只测试每个候选自己的会话（`slThreadOf`）。侧栏把整体那一行放在账户收件箱下、身份邮箱旁边，打开它或某个别名时再显示别名的行；它的菜单设置模式。

**反向别名显示成那个人。** 列表、会话和邮件（`fillFromNames`，所以每个读 `MessageSummary` 的地方）对被采信的转发给出 `Via`（别名、真实发件人），`FromName` 变成真实发件人的名字；`From` 仍是反向别名，所以回复、屏蔽、头像和所有「是不是用户自己的」判断看到的仍是反向别名，转发来的邮件也从不算用户的，即使真实发件人是用户自己的地址。`To` 和 `Cc` 里的反向别名（用别名发出的邮件，在已发送和会话里）变成那个人的 `Name <address>`，来自缓存的联系人和被采信的转发；会话的参与者和视图的「发给了谁」也一样。集成关着时什么都不变。

**界面。** 设置 › 隐私与安全 › SimpleLogin 放 key、实例、开关、邮箱模式、各邮箱和对应的账户，以及各别名和它们的开关。阅读器把转发邮件标成「经 <alias>」，并显示真实发件人的地址。写信窗口的 From 菜单把 SimpleLogin 放在最后，保持简短：先是账户和身份，然后在「SimpleLogin」标题下是草稿的别名、最近用过的四个别名、「其他别名…」（一个随输入按地址、名称和备注过滤全部别名的对话框）和「新建 SimpleLogin 别名…」（随机的，或一个前缀加 SimpleLogin 的某个后缀，转发到这个账户）。别名「用过」指 Godwit 用它发过邮件（`simplelogin_sent`，刷新时保留），或 SimpleLogin 报告它最近的活动是一次回复（`simplelogin_aliases.last_reply_at`）：有几十个别名的用户只看到常用的几个，从没用别名写过信的用户只看到最后两项。MCP 的 `list_accounts` 按最近使用列出每个账户能用的别名，`create_draft` 的 `from` 可以取其中一个。

## Considered Options

- **把别名当成身份**（ADR 0047）：身份的 From 会是别名，SimpleLogin 却收不到任何东西：邮件直接发给收件人，发信服务器未必有权以别名的域名发信，对方的回复也不再经过 SimpleLogin。
- **把反向别名写进草稿**（收件人栏显示 `bob_at_example_org_x@simplelogin.co`）：如实反映发出的内容，但用户要读和改一串看不懂的地址，每输入一个地址就得建联系人（每次停顿一个请求），粘贴的真实地址仍得在发送时再转换一次，否则就原样发出。
- **只信头**：任何发件人都能写 `X-SimpleLogin-Original-From: PayPal <service@paypal.com>`；把它显示成发件人的阅读器会帮助钓鱼，把伪造的「反向别名」当成已知的，会用别名、从邮箱的地址直接把邮件发给伪造者。
- **发送时在 SimpleLogin 的联系人列表里查反向别名**：列表分页（每页 20 个），不能按地址查找，通信方多的别名每次发送要很多请求。邮件本身就带着其中各人的反向别名。
- **在 `messages` 上加一列**：所有邮件的插入路径和它的列清单都会变，而只有转发邮件需要这个标记。按邮件 id 建的表对其他邮件没有开销，随邮件一起删除（`ON DELETE CASCADE`）。

## Consequences

- 表结构（一条普通的迁移）：`simplelogin_mailboxes`、`simplelogin_aliases`（缓存，SimpleLogin 的 id）、`simplelogin_contacts`（Godwit 建的或查到的反向别名）、`simplelogin_mail`（按邮件 id 记录的转发邮件，别名和反向别名上有索引）、`simplelogin_drafts`（草稿 → 别名）和 `simplelogin_sent`；邮箱模式在集成的设置行里。
- 同步每封邮件多取三个头字段；解析它们只是查一次头。
- 用别名发出的邮件按发出时的样子存进已发送：From 是账户，收件人是反向别名；显示时换成那些人（见上）。
- 回复的引用部分带着反向别名的显示名，那是 SimpleLogin 写的；签名里含账户地址时仍显示这个地址（只有用户打开了 SimpleLogin 的「替换反向别名」，它才替换正文里的邮箱地址）。
- 自建实例只有在本机（回环地址）上才允许用明文 http，作为测试环境。
