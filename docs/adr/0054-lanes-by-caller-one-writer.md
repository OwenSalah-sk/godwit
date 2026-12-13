---
status: proposed
---

# 按调用方分道：一个写连接，几个只读连接

`store.Open` 只开一个 SQLite 连接，所有调用方共用它：界面、同步、安全扫描、标签器、规则、`godwit mcp`。mygo 的 `sqlite.DB` 一次只跑一个操作，所以每条语句都要等排在它前面的所有语句。一个大邮箱在同步时，这个连接几乎一直忙：打开一封邮件要排在角标重算、视图、星标列表扫描和同步自己的列举后面，等上几百毫秒到几秒。数据库是 WAL 模式，而 WAL 模式下写连接旁边的只读连接可以读到每个已提交的状态，不用等写连接。

## 决定

- **五个连接，都归 `store.DB` 所有。**
  - W：`Open` 一直有的读写连接。它做迁移，跑每个 `Execute`、`Transaction`、`Durable*`、PRAGMA、`WITH`、`RETURNING`，以及调用 `last_insert_rowid()`、`changes()`、`total_changes()` 的语句。
  - I0、I1：只读，跑用户正在等的调用里的普通 SELECT。
  - U：只读，跑界面其他调用的普通 SELECT（角标、计数、头像、视图）。
  - B：只读，跑后端自己的普通 SELECT。

  只读连接在迁移完成后、第一次分流读取时才打开。误分到只读连接的写语句会以 `SQLITE_READONLY` 失败，store 随后在 W 上重跑它并记一条日志。
- **道由调用方决定，不由语句决定。** context 带一个道（`store.WithLane`）：`Interactive`、`UIBackground` 或 `Background`。没有标记的 context 就是 `Background`：同步、规则、标签器、扫描、`Reclaim`，以及 core 启动的每个 goroutine。Local API 每个调用设一次道：`rpc.ServerOptions.CallContext` 包住每个调用自己的 context；`rpcbind` 把方法在 `interactiveMethods` 里的 `ui` 调用标为 `Interactive`（固定在 `rpcbind/testdata/interactive_methods.txt`，每个名字都必须是 `ui` 角色能调用的方法），其他 `ui` 调用标为 `UIBackground`，`full` 和 `mcp` 调用标为 `Background`。请求可以带一个道的提示（`rpc.WithLaneHint`，请求里的 `lane` 成员），服务端只用它降低优先级，从不提高。窗口里发起的 Wit 运行（`runCaller`）是 `Background`。标记里存着调用 context 的 `Done`：用 `context.WithoutCancel` 分离出去的工作在调用期间保持原来的道，调用结束后变成 `Background`。
- **在 mygo 的闸门前面做自己的准入。** 每个连接一次只交给一个调用方，所以 mygo 自己从不排队。交互语句先拿空闲的 I，再拿空闲的 U 或 B，否则排队等任意一个（交互语句之间先来先得）。`UIBackground` 语句拿 U，B 空闲时也可以拿 B。`Background` 语句只等 B。所以几秒的角标扫描不会挡住同步的读取，同步的列举不会挡住角标，两者都不会挡住点击。每个连接按道服务排队者：`Interactive`、`UIBackground`、`Background`，同一道内先来先得。context 结束的排队者离开队列；正在跑的语句由 mygo 中断。
- **后台让路，但有上限。** `Background` 语句在 B 或 W 上开始前，如果有交互调用正在向数据库要东西（它的某条语句在等连接，或在最近 50 ms 内要过连接），就等，最多 50 ms。没有交互调用时完全不等，所以不会饿死同步。一个在别处忙（取图片）或在跑一条长扫描的交互调用也不会拖慢同步。
- **检查点协调器让 WAL 保持小。** W 保留 `wal_autocheckpoint = 1000`，加上 `journal_size_limit = 32 MiB`。提交之后，最多每秒一次，以 `Background` 优先级在 W 上跑 `wal_checkpoint(PASSIVE)`。
  - PASSIVE 没能拷完所有帧、WAL 又超过 16 MB 时，协调器从队首拿下 B 和 U（最多等 2 s，等各自正在跑的那一条语句），趁交互连接的短语句结束时重试几次 PASSIVE，然后交还。
  - 不停顿的写入会让每个读连接的快照都稍稍落后于 WAL 末尾，所以只靠 PASSIVE，读连接循环读取时检查点永远完成不了。超过 48 MB 时，协调器改为拿下 W（最多等 100 ms 让正在跑的语句结束），最多 250 ms 内重试 `RESTART`：没有新提交时，正在跑的语句结束，新开始的语句读到最后一帧，下一次写入就从 WAL 开头写起。某个读连接的语句已经跑了 100 ms 以上，或者 5 s 内有过一次失败的 RESTART 时，跳过这一步；有交互语句在等连接时立刻放开 W。
  - 所以 WAL 的大小仍然取决于最长的读语句乘以写入速度。上一次检查点没能拷完时，后台写入放慢：WAL 超过 48 MB 时每次写入等 50 ms，超过 80 MB 时等到 WAL 能拷完为止，每次最多 1 s。点击和界面自己的写入从不等。
  - 超过 256 MB 时同样 RESTART，最多 2 s，并记一条警告。这是安全网，正常不该触发。
  - 30 s 没有语句后，以及 `Close` 时，`TRUNCATE` 清空 WAL 文件。空闲时只拿空闲的连接，从不让调用方等。`Close` 先停协调器，再关只读连接，做检查点，最后关 W。
  - 有提交时协调器每秒一次；某一次没有发现新提交，它就睡下，等下一次提交唤醒（检查点仍在其后的那一次 tick），空闲的 `TRUNCATE` 做完之后不再有计时器在跑。
- **读连接用小缓存，不用 mmap。** I0、I1 用 `cache_size = -1024`，主要做扫描的 U 和 B 用 `-512`，都设 `mmap_size = 0`。别的连接每次提交后，SQLite 都会丢掉读连接的页缓存，而同步每几毫秒就提交一次，所以更大的缓存没有用，只会增加内存。
- **忙等由 store 自己做。** 每个连接打开时都不用 SQLite 的忙等；store 按 SQLite 自己的间隔重试 `SQLITE_BUSY`，最多 5 s（I 上 2 s），context 结束就停，每个连接分别计数（`DB.Stats`）。遇到 `SQLITE_BUSY` 的语句什么都没改（事务会回滚），所以重跑是安全的。读连接超时后仍然忙，就在 W 上跑一次。
- **回退。** 读连接打不开，或者数据库不是 WAL 模式时，所有读取都留在 W 上。`Open` 之后执行 `PRAGMA journal_mode = …` 会先关掉读连接，之后的读取都留在 W 上，开发用的数据库副本（`core/devsync.go`）需要这样。
- **慢的交互语句记日志。** 跑了 250 ms 以上的交互语句，按语句文本各记一次（从不记参数），带上调用它的方法。这份清单就是加索引、改查询的工作清单；不会因为它慢就把它挪到 B，因为用户反正在等它。

## 读到自己的写入

mygo 没有交互式事务：`Transaction` 是在 `BEGIN IMMEDIATE` 下跑的一批语句，`Query` 拒绝 `BEGIN`。所以每次写入在调用返回时都已提交，之后在任何连接上开始的语句都会读到最新的 WAL 索引并看到它。点击之后的读取（先 `SetFlags`，再 `GetThread`）读在提交之后。事件在提交后发布，所以它们触发的刷新看到的是新状态。同一个调用的两次读取可能看到不同的提交；这以前就会发生，因为别的调用方的语句会在一个连接上插在它们中间。

## 考虑过的方案

- **按语句耗时分道**：不采用。一条用户在等的语句一旦慢过一次，就被挪进慢道，之后排在扫描后面，变得更慢；而且需要在 core 里到处加标记。
- **只给界面一个读连接，后台读取留在写连接上**：同步的长列举仍然挡住界面的写入，角标仍然等同步。
- **每个调用一个读连接，或者一大池读连接**：每个读连接都要加上自己的页缓存和 schema 副本，快照越多检查点越难完成。界面的角标和后端的读取共用一个连接时，一次几秒的星标计数扫描会挡住它后面所有角标，所以有了第四个读连接 U。
- **改 mygo**（语句缓存、游标、闸门里的优先级）：不需要；几次 `sqlite.Open` 加上自己的准入就够了。

## 后果

- 没有 schema 改动，没有新的 `core.Service` 方法。Local API 请求多一个可选成员 `lane`，不认识它的服务端会忽略它。
- 每个后端最多多四个 SQLite 连接，每个带 1 MiB 以内的页缓存和自己的 schema 副本。
- 分道去掉的是等待，不是工作：单独跑也慢的语句（冷的大行、没有索引的扫描）在它自己的读连接上还是慢，要靠索引和查询改动去解决。
- 新的 `ui` 方法默认是 `UIBackground`；用户会等它时，要把它加进 `interactiveMethods` 和 `testdata/interactive_methods.txt`。
