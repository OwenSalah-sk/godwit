---
status: proposed
---

# 纯文本草稿：草稿有自己的格式，以 format=flowed 发出

今天 Godwit 发出的每封邮件都是 `multipart/alternative`：HTML 加一份由它生成的文字版（`mail.Build`）。有些人只写纯文本：拒收 HTML 的邮件列表、用 OpenPGP 的人、从 Mutt、MailMate、Thunderbird 转过来的人。对他们来说 HTML 部分是噪音，文字版又会丢掉空行和缩进，回复也没有 `> ` 引用。Godwit 目前没有办法只发 `text/plain`。

## 决定

- **草稿有一个格式：`html` 或 `plain`**（`Draft.Format`，列 `drafts.format`，之前存的草稿为 `'html'`）。它决定草稿怎么发出、撰写窗口怎么编辑它。它是草稿的属性，不是发送选项：窗口里看到的就是发出去的。
- **新草稿取默认格式。** 先取 `Account.ComposeFormat`（`html`、`plain`，或 `""` 表示跟随设置），再取 `Settings.ComposeFormat`（默认 `html`）。开了 `Settings.ReplyInKind`（默认关）时，回复和全部回复跟随原邮件的格式：原邮件没有 HTML 就用纯文本，有就用 HTML。转发仍取默认。
- **纯文本草稿的正文仍存在同一个字段里。** 可编辑部分按一种固定形式存成撰写用的 HTML（`mail.PlainHTML`）：空行隔开的行是段落，段内换行是 `<br>`，多出来的每个空行再加一个 `<br>`。这种形式本身就是合法的撰写 HTML，所以读写 `Draft.HTML` 的地方都照常工作：签名和引用的标记（`SplitDraft`、`JoinDraft`）、Wit、插件、脱敏、链接引用、草稿文件夹。`SaveDraft` 不管是谁写的，都把纯文本草稿的可编辑部分转成这种形式（先 `mail.PlainText`，再 `mail.PlainHTML`），所以程序给纯文本草稿写 HTML，丢的是格式，不是文字。Wit 的修改提议也这样处理，提示词会告诉模型这是纯文本草稿。
- **切换格式会转换正文。** 存成纯文本时可编辑部分变成文字：粗体和字体去掉，链接变成「文字 (地址)」，列表项前加「- 」。存回 HTML 时段落和换行保持原样。引用块和签名块在两种格式下都仍是 HTML。
- **正文里的图片（#812）在纯文本草稿里变成附件。** 纯文本显示不了图片，所以草稿存成纯文本时，正文里的图片改为草稿的普通附件，随邮件作为附件发出，不会随 `<img>` 一起丢掉；往纯文本草稿里加图片（撰写窗口、`godwit mcp` 的 `add_draft_image`）也作为附件加入。签名里的图片不发送。
- **纯文本草稿以一个 `text/plain; charset=utf-8; format=flowed` 部分发出**（RFC 3676）。正文依次是可编辑的文字、签名、引用，按 `JoinDraft` 的顺序，之间隔一个空行（`mail.PlainBody`）。引用是署名行加原邮件，每一层多一个 `>`；纯文本回复引用原邮件自己的文字部分（如果有），而不是把它的 HTML 转成文字。签名跟随 `Settings.SignatureDelimiter`：开着时以 `-- ` 一行开头。超过 72 个字符的行在空格后断开，空格留在行尾（软换行）；行尾多余的空格去掉；以空格、`>` 或 `From ` 开头的行加一个空格（space-stuffing）。只有每行都是短 ASCII 且行尾没有空格时才用 `7bit`，否则用 `quoted-printable`，免得服务器删掉软换行。有附件时这个部分是 `multipart/mixed` 的第一部分。
- **撰写窗口把纯文本草稿当文字编辑。** 工具栏上一个按钮切换格式（`ComposePage.SetFormat`，先保存，再按版本号比对）。纯文本模式下正文是一个等宽字体的文本框，没有格式控件，引用带着 `>` 显示，签名显示为文字。纯文本模式不提供 ⌘K 改写，因为它的选区约定是富文本编辑器的；Wit 面板照常可用。
- **程序用同样的方式选择格式。** `SaveDraft` 接受 `Format`（`""` 对已有草稿表示不变，对新草稿表示取默认）。`godwit mcp` 的 `create_draft` 和 `update_draft` 多一个可选的 `format`；不给时新草稿取用户的默认，所以给设成纯文本的账户写的草稿仍是纯文本，正文按给定的文字保存。

## 备选方案

- **做成发送选项，而不是草稿属性**（发送菜单里的「以纯文本发送」）。窗口里显示的富文本就不是发出去的东西，Wit、规则和程序也说不清自己写的是哪种格式。
- **纯文本草稿另存一列文字。** 一个草稿两份正文，每个读写 `Draft.HTML` 的地方（Wit、插件、脱敏、草稿文件夹、批准视图）都要再走一条路径。
- **只有每封邮件的切换，没有默认。** 写纯文本的人每封都要这样写，常常还按账户区分（比如邮件列表地址）。我们考虑过 AGENTS.md 里「基本行为不加设置」的原则，但 HTML 默认保持不变，不选的人什么都不会变。
- **`text/plain` 但不用 format=flowed。** 硬换行在手机上很难读，不换行又违反 RFC 5322 每行 78 个字符的建议。flowed 两者都能兼顾。

## 后果

- 没有新的外发：同样的收件人收到同一封邮件，只是 MIME 结构不同。没有新的 `core.Service` 方法；`ComposePage.SetFormat` 是撰写页自己的绑定。
- 一次 schema 迁移加上 `drafts.format` 和 `accounts.compose_format`。
- Godwit 还不会把收到的 format=flowed 邮件重新拼行，仍按原样显示每一行。
