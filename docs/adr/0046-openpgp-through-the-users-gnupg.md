---
status: proposed
---

# OpenPGP 用用户自己的 GnuPG：Godwit 不保管密钥，gpg 不联网

用 OpenPGP 签名、加密邮件的人，密钥、信任记录（TOFU 或信任网）和熟悉的 pinentry 都已经在 GnuPG 里。自带 OpenPGP 库的客户端（Thunderbird 的 RNP）要用户把私钥导入第二个密钥环，再维护两份信任数据库。Godwit 现在没有 OpenPGP 代码，[0001](0001-pure-go-no-cgo.md) 又要求纯 Go 构建，所以可选的是：一个自带密钥环的 Go OpenPGP 库，或者运行用户的 `gpg`。

我们运行用户的 `gpg`：

- **Godwit 不保管任何密钥**（`internal/gpg`）。密钥、口令和信任都留在 GnuPG：口令由 gpg-agent 和它的 pinentry 询问，任何秘密都不经过 Godwit，也不出现在命令行上。数据从 stdin 给 gpg、从 stdout 读回；Godwit 只读 gpg 的机器可读状态行（`--status-fd`），不读会被翻译的提示文字。每次运行有超时：30 秒，gpg-agent 可能在等用户输入口令时 5 分钟。
- **`gpg` 是找到的，不随 Godwit 分发。** 先用用户在设置里选的路径（`SetGPGPath`，存在 `meta.gpg_path`），再找 `PATH` 里的 `gpg`，再找常见安装位置（Homebrew、MacPorts、GPG Suite、Gpg4win）。macOS 应用启动时 `PATH` 几乎是空的，所以这份列表在 macOS 上要紧。路径只能在 Godwit 自己的界面里设（`uiOnly`）：它指定的是 Godwit 要运行的程序。
- **gpg 从不联网。** 每次运行都带 `--disable-dirmngr --no-auto-key-retrieve --auto-key-locate clear,local`，不管用户的 `gpg.conf` 怎么写。显示一封签名邮件不能让密钥服务器知道它被读了，加密也不能通过 WKD 去查收件人的公钥。查找公钥以后作为用户明确发起的操作再做，到时按 egress 声明。
- **发信用 PGP/MIME（RFC 3156）。** `mail.Build` 照常生成邮件，再把 `Content-*` 字段和正文移进被签名的实体（`multipart/signed`，`micalg` 取 gpg 实际用的哈希），或者签名并加密成一条 OpenPGP 消息（`multipart/encrypted`，RFC 3156 6.2）。这个实体是 CRLF、7 位（文本用 quoted-printable，其余用 base64），没有以 `From ` 开头的行，所以中途的服务器改不了被签名的内容。发件箱存储、发送的是封好的字节，「已发送」里的副本就是发出去的那封签名或加密邮件。受保护的邮件头（加密主题）暂不写。
- **设置。** 账户有一把签名用的私钥（指纹）、「默认签名」和「能加密时加密」（`account_openpgp`）。草稿有「签名」和「加密」（`off`、`auto`、`on`）；草稿从没设过时（两列为 `NULL`）跟随账户，所以改账户的默认值也会改到它还开着的草稿。`auto` 在每个收件人都有有效公钥时加密，否则只签名；`on` 在每个收件人都有有效公钥之前拒绝发送（`OpenPGPKeysMissingError`），草稿留着。邮件同时加密给账户自己的公钥，「已发送」里的副本自己还能读；密送收件人用 `--hidden-recipient`。
- **「有效」以 gpg 的信任模型为准。** 收件人的公钥在 `--with-colons` 列表里、带这个地址的用户 ID 有效性至少为 marginal 时才用；签名在 gpg 报告有效、信任至少为 marginal，并且公钥上带发件人地址的那个用户 ID 有效性也至少为 marginal 时，才算「已验证」：谁都能给自己的公钥加一个任意地址的用户 ID。签名只覆盖邮件的一部分时（`Partial`），读信区不显示为「已验证」。Godwit 不重新实现 TOFU 或信任网，只读 gpg 的 `TRUST_*` 状态行，并显示信任模型的名字。
- **规则的转发从不签名或加密。** 它在无人值守时发出，没有人能回答 pinentry。
- **程序只能提高保护，不能降低。** `SetDraftOpenPGP` 对 `full` 和 `mcp` 开放。用户自己的程序（`full`）之外的程序（`mcp`、插件、Wit）可以打开或提高签名、加密，关掉或降低时得到 `ErrOpenPGPDowngrade`，所以经用户确认发出的邮件，保护不会比用户看到的草稿弱。`mcp` 调用照常受访问范围（[0045](0045-mcp-access-scope.md)）约束：范围外的草稿和不存在的一样。
- **收信时显示才解密，解密的内容不落盘。** `OpenPGPMessage`（`uiOnly`）下载原文（和「查看原文」一样），逐字节取出被签名的实体或加密部分，再运行 gpg。解密后的文本、HTML 和附件列表只交给读信区：不写进数据库、搜索索引、摘要或缓存文件，所以加密邮件不能按内容搜到。解密后的 HTML 和其他正文一样清洗，远程图片无论发件人是谁都拦下（EFAIL 的外传通道）。签名或加密部分不是整封邮件时（外面套了邮件列表的页脚）标为 `Partial`。正文里内嵌的 PGP（文本部分里的 armor）也能验证和解密。

## Considered Options

- **Go OpenPGP 库（ProtonMail 的 go-crypto）加 Godwit 自己的密钥环**：纯 Go，不依赖外部程序；但用户要把私钥从 GnuPG 导出、在 Godwit 里解锁，再维护第二份信任数据库。Godwit 还要负责私钥的存储和口令处理，而 gpg-agent 已经做得很好。
- **GPGME**：GnuPG 官方支持的 C 接口，但要 cgo（[0001](0001-pure-go-no-cgo.md)）。
- **把解密后的邮件存下来以便搜索（可选开启）**：能搜加密邮件有用，Thunderbird 也提供。但这会把发件人加密过的邮件明文放到磁盘上、紧挨着密文，需要单独的决定和设置，这里不做。
- **先签名再加密，分两层（RFC 3156 6.1）**：很老的客户端更认得，但现在的 OpenPGP 客户端都读合并的形式，而合并只运行一次 gpg、只弹一次 pinentry。

## Consequences

- 新增：`internal/gpg`（运行器、状态行和密钥列表解析，`gpgtest` 临时密钥环）、`core/mail/openpgp.go`（PGP/MIME 的生成和提取）、`core/openpgp.go` 和 `core/openpgp_read.go`，以及一次迁移：新表 `account_openpgp` 和 `drafts.openpgp_sign`、`openpgp_encrypt` 两列。
- 本机 API：`full` 新增 `OpenPGPStatus`、`OpenPGPKeys`、`AccountOpenPGP`、`SetAccountOpenPGP`、`SetDraftOpenPGP`、`OpenPGPRecipientKeys`；`ui` 新增 `SetGPGPath`、`OpenPGPMessage`；`mcp` 新增 `SetDraftOpenPGP`（工具 `set_draft_openpgp`）。这些方法都不发信，也不连接任何主机，不新增 egress。
- 签名在草稿进入发件箱时进行：pinentry 可能让入队最多等用户 5 分钟。
- 会改写 MIME 的发信后端（Microsoft Graph 和 EWS 把字节交给 Exchange，Exchange 可能重新编码）可能让签名失效；SMTP、JMAP 和 Gmail API 原样发出生成的字节。
- 暂不做：受保护的邮件头、保存解密邮件的附件、用户明确发起的公钥查找（WKD、密钥服务器）、Autocrypt、S/MIME、账户导出里的 OpenPGP 设置。
