# 做完的活与 3 秒撤回：后端说明

给写后端的人。接口形状以本分支的 `schema/openapi.yaml` 为准，协议以 `docs/protocol.md` 末尾「做完的活」「暂存的回答」两节为准；这里写为什么、怎么做、各种情况的唯一结果。后端合入时删掉本文件，要长期留的已经在协议里。

本分支只有规格，没有跑 `make gen`：生成后 Go 要实现新方法才能编译。标「读码」的是读代码得出、没实跑过的，动手前先验证。

## 要做的

1. 迁移 `0207_done_work.sql`：两张表，见下。编号合入前再核对一次 `internal/store/latest_migration.txt`，被占了先问协调者。
2. 新接口五个：`listThreadResults`、`getThreadResult`、`listHeldAnswers`、`holdAnswer`、`undoHeldAnswer`。
3. 新 WS 事件两个：`thread_result.changed`、`held_answer.changed`。只发私有连接，分享的观众收不到。
4. `git/snapshot-diff` 加可选的 `from`，orbd 报 hello 特性 `snapshot-range`。
5. `PATCH threads/{id} {unread: false}` 顺带撤掉这条线程已发出的通知（同打开线程时的 `Seen`）。读码：现在只改未读，不撤。
6. `internal/coord/apipolicy.go`：五个接口都是 deny。前两个给出线程原文，后三个要主人本人。分类计数一并改。

不做：对话里作答的撤回；出错那一节的改动；给老线程补改动。

## 表

```sql
-- +goose Up
-- 每条线程最近一次做完的记录，一条线程一行。结论全文不存，按 from_seq..end_seq 从对话条目里取。
CREATE TABLE thread_results (
    thread_id     TEXT PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    outcome       TEXT    NOT NULL CHECK (outcome IN ('completed', 'stopped')),
    finished_at   INTEGER NOT NULL,
    -- 这次活动的条目：seq 大于 from_seq、不超过 end_seq
    from_seq      INTEGER NOT NULL,
    end_seq       INTEGER NOT NULL,
    -- 取改动用：第一轮与最后一轮首条用户消息的 entryId；认不出时为 NULL，不取改动
    from_turn     TEXT,
    to_turn       TEXT,
    excerpt       TEXT    NOT NULL,
    -- pending 还在取；ready 取到了；none 取不到，不再取
    changes_state TEXT    NOT NULL CHECK (changes_state IN ('pending', 'ready', 'none')),
    -- JSON {files, additions, deletions, atLeast?}
    changes       TEXT,
    -- JSON ThreadResultFile[]，最多 500 个
    files         TEXT,
    CHECK ((changes_state = 'ready') = (changes IS NOT NULL)),
    CHECK ((changes IS NULL) = (files IS NULL))
);

-- 存好、还没送出的回答，和最近的结局。body_enc 只在送出之前有，有了结局就清空。
CREATE TABLE held_answers (
    id              TEXT PRIMARY KEY,
    thread_id       TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    -- ui：线程里的请求；question：提问卡（request_id 是 oqs_…）
    kind            TEXT    NOT NULL CHECK (kind IN ('ui', 'question')),
    request_id      TEXT    NOT NULL,
    notification_id TEXT,
    key             TEXT    NOT NULL UNIQUE,
    state           TEXT    NOT NULL CHECK (state IN ('held', 'sending', 'sent', 'undone', 'failed')),
    reason          TEXT,
    body_enc        BLOB,
    held_at         INTEGER NOT NULL,
    send_at         INTEGER NOT NULL,
    settled_at      INTEGER,
    CHECK ((state IN ('held', 'sending')) = (body_enc IS NOT NULL)),
    CHECK ((state IN ('held', 'sending')) = (settled_at IS NULL)),
    CHECK ((state = 'failed') = (reason IS NOT NULL))
);
-- 删线程时外键要查它（fk_indexes_test.go 会检查）
CREATE INDEX held_answers_thread ON held_answers (thread_id);
-- 同一个提问同时只能有一条在等
CREATE UNIQUE INDEX held_answers_open ON held_answers (thread_id, request_id) WHERE state IN ('held', 'sending');

-- +goose Down
DROP TABLE held_answers;
DROP TABLE thread_results;
```

## 一、做完的活

### 什么算做完一次

一次活动 = 线程从离开 `idle` / `error` 到回到静止。中途插话、等主人回答后接着跑、换人查退回去重改，都还是同一次。

活动结束用 `StateEvent.Settled()` 判断，它已经排除了出错和 agent 自己的待答。

|情况|怎么记|
|---|---|
|正常结束|记，`completed`|
|被停下（主人、协调者或接口停的）|记，`stopped`。看最后一条助手消息的 `stopReason` 是不是 `aborted`。一句没说就停，`excerpt` 为空串|
|出错（状态 `error`）|不记，并删掉旧的。收件箱里它在「出错」那一节|
|静默结束（`StateEvent.Quiet`）|不记，旧的原样留着：前面说完的结论主人可能还没看|
|主人正开着这条线程|照记。之后可能点「放回去」|
|做完后又被接着问|跑的时候旧的留着，但列表只列空闲的，所以看不到；这次结束时换成新的|
|开着换人查，做完等着查|第一次做完就记，查的时候线程是空闲的。退回去重改算同一次：改完重记，`from_seq`、`from_turn` 沿用上一行|
|顾问补充（`AdvisorsSettled`）|重算 `excerpt`、`end_seq`，`finished_at` 不变|
|只剩控制面确认卡（`CardsOnly`）|记。卡处理完线程回到空闲，不再记第二次，这时才进列表|
|子 agent（omp 在线程里开的）|不是线程，不单独记；它改的文件算在所在线程里|
|`oryn thread new` 开的子线程|是线程，自己记自己的|
|定时每次新开一条线程|各记各的|
|定时在同一条线程里跑|每次换掉上一次的|
|Space、Bot、另一条线程派出的|照记，规则相同|
|Bot 专属线程（`bot_only`）|照记，但不进 `listThreadResults`：它们不进收件箱|
|主线、Space 协调对话、研究员、备用（`hidden`）、检查用的对话|不记|

线程的处境变化：

|事情|记录|
|---|---|
|标为已读、放回去（`unread` 改真假）|不动。列表按未读筛，所以消失和回来都不用改它|
|归档、取消归档|不动。归档的不在列表里，取消归档后若仍未读就回来|
|稍后提醒|不动。列表照给，网页按到期时间藏|
|回退或切换分支（`switchLeafLocked` 的 `moved`、转录重写后换了叶子）|删掉。记的那段已经不在当前分支上|
|删除线程|外键级联|

### 什么时候写

1. **作废旧的**：非静默地离开 `working` 时（含出错），在 `saveState` 那个事务里 `DELETE FROM thread_results WHERE thread_id = ?`。这样任何时刻都读不到上一次的结论。换人查退回重改的，先把旧行的 `from_seq`、`from_turn` 带给第 2 步再删。
2. **记结论**：实现 `threads.Observer`，在回调里只排队（回调持有线程锁，不能读库），由 worker 立刻做：从当前分支取这次活动的条目，算出 `excerpt`，插入一行，`changes_state = 'pending'`，广播。
3. **取改动**：见下节，取完更新同一行，再广播。

`from_seq` 是上次静止时线程的 `last_seq`。在 `thread` 里加一个内存字段，回到静止时记，经 `StateEvent` 带出来；不能用时间比，条目时间是环境里的钟。控制面在线程跑着时重启，这个值就丢了：此时 `from_seq` 取最后一轮首条用户消息之前，`from_turn` 为 NULL，不取改动。

`from_turn`、`to_turn` 的切法必须和 `internal/orbdrt/assets/oryn-orb.ts` 的 `snapshotTurn` 一样：连续的 user 共用第一条的 entryId；中途插话会切出新的一轮，所以一次活动可能有好几轮。遇到 `reset_boundary` 或 `skill-prompt` 截断而认不出的，为 NULL。

第 2 步前进程没了：启动时扫「空闲、未读、24 小时内结束、没有记录」的工作线程，只补结论，`changes_state = 'none'`。

`excerpt` 用最后一段非补充的答复，经 `internal/notify` 的 `plainSummary` 变成纯文本，最多 400 字符，按字符截。

### 取改动

在记结论之后异步做，和完成通知互不等待。通知照旧 3 秒后发，不带改动。

1. 环境必须已经可用：`EnsureUsable(ctx, orbID, "git", false, 0)`，`wake` 恒为 false，也不算主人在用。不可用就记 `none`，以后也不再补。
2. 依次取主仓库和每个就绪的关联仓库（同 `stats.sampleLinked` 的列法）：`GET /git/snapshot-diff?turn=<to_turn>&from=<from_turn>`，不带 `path`。两轮相同时不带 `from`。
3. 收拍可能还没确认：`reason = incomplete` 时隔 1、2、4 秒再试，共 3 次。
4. 全部取完，核对这一行的 `finished_at` 没变，再在一条 UPDATE 里写 `changes`、`files` 和状态。变了就整份丢掉。

|情况|结果|
|---|---|
|没改文件|`ready`，三项都是 0|
|主仓库 `missing`（没有 git）|跳过它；没有别的仓库可看就是 `none`|
|关联仓库 `missing`（做到一半才挂上）|整份 `none`：少算的数会误导|
|任何仓库 `timeout`、`too_many_files`、`misaligned`、`git_error`，或重试完仍 `incomplete`|整份 `none`|
|环境中途睡了、断了，单次请求 10 秒或合计 30 秒超时|整份 `none`|
|线程又开始跑|停下，不写。这次结束时会换成新的|
|有好几轮，而 orbd 没有 `snapshot-range`|`none`，不拿最后一轮的数充总数。只有一轮的不受影响|
|改了很多文件|合计按全部算，`files` 存前 500 个。`truncated` 为真（orbd 上限 5000）时带 `atLeast`|
|二进制、过大的文件|算一个文件，不算行数|

同时最多取 2 条线程，复用 `internal/stats` 那样的去抖与 worker，不要给每条线程开协程。排队超过 60 秒的不取了，记 `none`。

Runner：读码看起来能用。`turnsnap.go` 的 `snapshotRepos` 处理了 Runner 授权的目录，快照对比也没有拦它；只有「撤回一轮」和「交付一轮」不支持。**先在真 Runner 上跑一轮确认**，不行就记 `none`，不用另做一套。

### orbd：`from`

`snapshotRange(ctx, top, turn)` 给 `turn` 时比较 `turn` 的起拍树和收拍树。加 `from` 后比较 `from` 的起拍树和 `turn` 的收拍树：

- 两端各自按现有规则校验引用，任一端不可用就返回它的 `reason`。
- `from` 在索引里排在 `turn` 之后 → 400。
- 带 `path` 时一样生效，网页看某个文件用得上。
- `byAgent` 取两端之间各轮的并集。
- hello 特性名 `snapshot-range`，Runner 也报。没有它的 orbd 会忽略不认识的参数，所以控制面必须先看特性再带 `from`，代理接口没有特性时回 409 `orb_too_old`。

环境里的 orbd 不随控制面升级，旧环境会长期没有这个特性。

### 读

- `listThreadResults` 一条 SQL：`threads` 连 `thread_results`，条件 `kind = 'work' AND hidden = 0 AND bot_only = 0 AND archived_at IS NULL AND state = 'idle' AND unread = 1`，按 `finished_at` 倒序，500 条封顶。只读 `excerpt` 和 `changes`，不读 `files`，不碰条目表和环境。走只读连接池。
- 项目、Space、派它的 Bot、PR 和换人查的结果都在已有的 `Thread` 里，这里不重复。
- `getThreadResult` 按 `from_seq`、`end_seq` 从当前分支取答复，全文返回。没有记录、线程空闲时用 `store.LastAnswers`。

### 清理

和通知的清理一起每天跑：已读或已归档、`finished_at` 早于 30 天前的删掉。未读的不删。一条线程最多一行，表不会比线程数多。删掉以后 `getThreadResult` 走「没有记录」那条路，结论还在。

## 二、暂存的回答

### 流程

`held` → 到点 → `sending` → `sent` 或 `failed`；`held` → 撤回 → `undone`。

- **存好**：插入那条 SQL 提交成功就算存好，此后才回 200。
- **3 秒**：从 `held_at`（提交事务时服务端的时间）起算，`send_at = held_at + 3000`。客户端按收到的 `remainingMs` 倒数，只会比服务端早到头、不会晚，所以界面说能撤回时通常真能撤回；网络慢而错过的由撤回的应答说了算。
- **到点**：一个协程按最早的 `send_at` 定时，用 `UPDATE … SET state='sending' WHERE id=? AND state='held' AND send_at<=?` 抢到才送。
- **送出**：`ui` 走 `UIResponseKeyed`，沿用 `held_answers.key`。`question` 走 `settleQuestion`，把 `held_answers` 改成 `sent` 放进同一个事务，不会送两次。
- **结局**：写 `state`、`settled_at`，同一条 UPDATE 里把 `body_enc` 置 NULL，再广播。

暂存期间对 agent 来说就是还没答：线程状态、提问卡状态都不变，协调者和 Bot 看不出来。

### 哪些不暂存

回 422 `not_undoable`，什么都不存，客户端改走原来的直接作答：

- 审批、确认、计划、守门人卡、换环境配置。用 `internal/uiprompt` 现有的提问判断，认不出的当审批。
- 带对话密钥引用（`@s:`）或密码项的回答。
- 加密不可用（主密钥没加载）。

当场送出，返回时已是结局：

- 请求帧带 `timeout` 的。控制面不知道它从哪一刻起算，不冒险。
- 提问卡离 `expires_at` 不到 5 秒。

### 同时发生时的唯一结果

数据库只有一个写连接，下面的先后都由状态条件决定，不靠内存锁。

|情况|结果|
|---|---|
|同一个 `key` 再次提交|返回原来那条，不重新计时，不比内容。已有结局的也照样返回|
|两台设备先后提交（`key` 不同）|先到的成，后到的 409 `answer_held`。先到的撤回后，后到的可以用新 `key` 再交|
|撤回和到点同时|两条都是带 `state='held'` 条件的 UPDATE，先写的成。撤回晚了返回 200，`state` 是 `sending` 或 `sent`|
|重复撤回|返回 200，`undone`|
|暂存期间，旧客户端、对话页、通知按钮或 Telegram 直接答同一个提问|先等暂存有结果（最多 3 秒加送达时间）：送到了 → 按「别处答过了」回它；撤回了，或没送到而提问还在 → 接着办它的。不先回「答过了」：撤回后那就是假话|
|暂存期间在别处点「不答」「忽略」|同上，等有结果再办|
|主人在那条对话里发消息、插话|先把暂存的当场送出，等有结果再发这条消息。没送到也照发|
|主人停下那条线程、归档它|先把暂存的改成 `failed` / `stopped`，再停|
|协调者、Bot 撤回了提问|它成功；暂存的到点变成 `failed` / `withdrawn`|
|提问在这 3 秒里过期|`failed` / `expired`|
|删线程|外键级联，不再送|

拦在哪里：`UIResponseKeyed`、`answerNotification`、Telegram 回调、`answerOwnerQuestion`、`dismissOwnerQuestion` 进门时都等同一个 `awaitHeld(threadID, requestID)`；暂存的送出自己走内部入口，别等到自己。

### 重启

启动时读出 `held` 和 `sending`，都等线程的待答请求重放完再定，用 `uideliver.go` 现有的核对办法：

|库里的状态|核对结果|处理|
|---|---|---|
|`held`，还没到点|任意|照常等到点|
|`held`，早过点了|提问还在等|马上送，不管停了多久|
|`held`，早过点了|提问没了|`failed` / `expired`，不送，不当成新消息发|
|`sending`|`thread_sends` 里有这个键|`sent`|
|`sending`|没有这个键，提问还在|用同一个键再送|
|`sending`|没有这个键，提问也没了|`failed` / `unconfirmed`|
|`question` 的 `held`、`sending`|看 `owner_questions.state`|还是 `pending` 就送，已有终态的按它给 `reason`|

环境睡着或停着：沿用现有作答的做法，会唤醒。主人确实答了，这和「取改动不唤醒」不矛盾。

### 「N 件等你」怎么减

服务端不算这个数，也不加字段。网页的规则：清单里有 `held` 或 `sending` 的那一件不显示、不计数，所有设备同时减一件；`undone`，或 `failed` 而提问还在，就加回来。一个提问里有几题也只算一件。

旧客户端不认识暂存，这 3 秒里数字不变，送出后照旧减。

### 加密与留存

- `body_enc = Box.Seal("held_answer/" + id + "/" + request_id, JSON)`，同 `gate_secret.go` 的用法。明文是归一后的回答：`ui` 是完整应答帧，`question` 是 `{selected, text}`。按通知作答的在存之前就换成 `ui`。
- 日志只写 id、线程 id、状态、缘由。错误信息不带内容，SQL 参数不进日志。两个接口的请求体加进现有的不记录名单（有的话）。
- 对话导出、分享、助手的数据读取都不含这张表。
- 送到、撤回、没送出去，密文都在写结局的同一条 UPDATE 里清掉。`failed` 也清：主人写的还在他那台设备的草稿里。
- 没有内容的结局留 24 小时，给迟到的重试和重连的设备看，之后每小时清一次。

送出以后，提问卡的答案在 `owner_questions` 里、线程的回答在对话条目里，都照现在的样子存，不归这里管。

### 旧客户端

`ui.response`、`answerNotification`、`answerOwnerQuestion`、`dismissOwnerQuestion` 的请求、应答和错误码都不变，没有暂存时行为也不变。新客户端连旧服务端得到 404，退回直接作答，界面不出现撤回。

## 要有的用例

做完的活：

- 上面「什么算做完一次」每行一条；静默结束不盖旧的、出错会删旧的、退回重改沿用起点。
- 一次活动里插一句话：改动是两轮合计，不是最后一轮。
- 取改动时环境没就绪：没有唤醒，没有推进用户交互时间。
- 取到一半线程又开始跑、第二个仓库失败：都不留半份。
- 完成通知的时刻不受取改动快慢影响（把取改动卡住，通知照发）。
- 40 条未读的列表只有一条查询；归档、已读、跑着、`bot_only` 的都不在。
- 标已读会撤通知；放回去不会再发一次通知。
- 真 `omp` 跑一轮，再在真 Runner 上跑一轮。

暂存的回答：

- 上面两张表每行一条。撤回与到点同时发生要并发跑，结局恰好一个，agent 收到的次数是 0 或 1。
- 存好、正在送、刚送到三个时刻杀掉控制面再起来，agent 都不会收到两次。
- 库里搜不到明文；有了结局后 `body_enc` 是 NULL；日志里搜不到答案。
- 直接作答碰上暂存：撤回后那一次能成。
- 迁移从 0206 升上来、再降回去。
