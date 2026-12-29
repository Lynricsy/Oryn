# GitHub 内容的可信规则

一条线程能不能用主人的密钥，看**内容是谁写的**和**谁触发的**：两边都有写权限才可信。这张表的每一格都对着一个用例，改规则时两边一起改；没有用例的写「没测」。

表里是默认档位（`writers_and_author`）的结果。`writers` 档不放行没有写权限的作者；`anyone` 档谁都能触发，但线程一律不可信。三个档位的对照见 `TestTriggerTrustMatrix`。

## 几种人

| 称呼 | 怎么算 | 他写的内容标成 |
|---|---|---|
| 主人 | 「我的账号」 | `oryn_owner` |
| 有写权限 | 按仓库 id 现查到有 write / admin 权限；仓库 owner 也要查，不看名字 | `write_access` |
| 规则维护者 | 规则的「维护者」名单 | `rule_maintainer` |
| 评审机器人 | 规则的「评审机器人」名单 | `rule_reviewer_bot` |
| 只读成员 | 组织成员或协作者，但没有写权限 | 外部内容 |
| 外人 | 其他人，以及不在名单里的机器人 | 外部内容 |
| 查不到 | GitHub 临时出错，试了 3 次仍没结果；或「我的账号」未连接、授权失效、没有 push 权限、权限接口拒答。不当成「确认没有写权限」。限流另等额度恢复 | 外部内容 |

外部内容标成 `no_confirmed_write_access`；写的人就是 issue / PR 的作者时标成 `author_without_confirmed_write_access`。规则维护者与「有写权限」的结果相同，下面不另列。

## 仓库改名或转走

| 情况 | Oryn 怎么做 | 用例 |
|---|---|---|
| 首次绑定后改名、转走，旧名字被别人占用，或改名通知迟到 | 按原编号查现在的地址，项目、hook 和新线程跟随原仓库，不接受同名仓库的事件 | `TestBindProjectFollowsRename`、`TestBindRetakenName`、`TestWatchRetakenName` |
| 原仓库删除、无权查看 | 保留原编号和 hook 记录，重启仍暂停；两个仓库的事件都不能为这个项目开线程，也不能新建线程克隆它或把它作为关联仓库挂载 | `TestBindDeleted`、`TestBindUnavailable`、`TestCreatePausedRepository` |
| 组织限制或需 SSO 授权 | 按原因提示联系管理员或去 GitHub 授权。恢复访问后下一轮同步自动解除暂停，不必重新选仓库 | `TestBindProject`、`TestCreatePausedRepository` |
| 限流或上游暂时出错 | 保留上次状态，下轮仍按原编号重试，不提示换绑 | `TestBindRetryByID` |
| 主人修改地址、恢复权限或确认换仓 | 能读到原编号就自动恢复；在项目设置「概览」改地址可换仓，同名换仓要从 GitHub 重新选择并保存。只保存别的设置不算确认 | `TestBindProject`、`TestGitHubProjectRebind` |

## 开线程

**信**＝可信，能用密钥。**不信**＝不可信，拿不到密钥，只用 Agent 的 GitHub 账号。**—**＝不开线程。首条消息里标题正文标作者，触发的评论标触发的人，各按上表。

### issue 打开、PR 打开

打开的人就是作者。

| 怎么来的 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 | 用例 |
|---|---|---|---|---|---|---|---|
| issue 打开 | 信 | 信 | 不信 | 不信 | 信 | 不信 | `TestTrustTable/issue_打开` |
| PR 打开（评审规则） | 不信 | 不信 | 不信 | 不信 | — | 不信 | `TestTrustTable/PR_打开` |

主人在 Oryn 里手动分诊时，触发的人总是主人，列是 issue 的作者：

| 怎么来的 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 | 用例 |
|---|---|---|---|---|---|---|---|
| 手动分诊 | 信 | 信 | 不信 | 不信 | 信 | —，当场报错 | `TestTrustTableTriage` |

### 重新打开

用例：`TestTrustTable/重新打开`

| 内容是谁写的 ＼ 谁触发的 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 |
|---|---|---|---|---|---|---|
| 主人 | 信 | 信 | — | — | 信 | — |
| 有写权限 | 信 | 信 | — | — | 信 | — |
| 只读成员 | 不信 | 不信 | 不信 | — | 不信 | — |
| 外人 | 不信 | 不信 | — | 不信 | 不信 | — |
| 评审机器人 | 信 | 信 | — | — | 信 | — |
| 查不到 | 不信 | 不信 | — | — | 不信 | 不信 |

### 打标签

用例：`TestTrustTable/打标签`

| 内容是谁写的 ＼ 谁触发的 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 |
|---|---|---|---|---|---|---|
| 主人 | 信 | 信 | — | — | — | — |
| 有写权限 | 信 | 信 | — | — | — | — |
| 只读成员 | 不信 | 不信 | — | — | — | — |
| 外人 | 不信 | 不信 | — | — | — | — |
| 评审机器人 | 信 | 信 | — | — | — | — |
| 查不到 | 不信 | 不信 | — | — | — | — |

### @ 提到

用例：`TestTrustTable/@_提到`

| 内容是谁写的 ＼ 谁触发的 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 |
|---|---|---|---|---|---|---|
| 主人 | 信 | 信 | 不信 | — | 信 | 不信 |
| 有写权限 | 信 | 信 | 不信 | — | 信 | 不信 |
| 只读成员 | 不信 | 不信 | 不信 | — | 不信 | 不信 |
| 外人 | 不信 | 不信 | 不信 | 不信 | 不信 | 不信 |
| 评审机器人 | 信 | 信 | 不信 | — | 信 | 不信 |
| 查不到 | 不信 | 不信 | 不信 | — | 不信 | 不信 |

触发的人一直查不到权限而没开线程时，通知主人：`TestUnverifiedTriggerTellsOwner`。Agent 账号不可用时不开线程并通知主人：`TestAgentRequiredNotice`。

## 送进已有线程

格子里是内容标成谁写的；**不送**＝不进线程。线程的可信级别不因评论改变。

| 送进哪里 | 主人 | 有写权限 | 只读成员 | 外人 | 评审机器人 | 查不到 | 用例 |
|---|---|---|---|---|---|---|---|
| 外人 issue 的线程（不可信），评论 | 主人 | 有写权限 | 外部 | 外部 | 评审机器人 | 外部 | `TestTrustTableReplies/外人的_issue，线程不可信` |
| 自己人 issue 的线程（可信），评论 | 主人 | 有写权限 | 外部 | 不送 | 评审机器人 | 外部 | `TestTrustTableReplies/自己人的_issue，线程可信` |
| 手动关联的 PR，评论 | 主人 | 有写权限 | 外部 | 不送 | 不送 | 外部 | `TestTrustTableReplies/手动关联的_PR，评论` |
| 手动关联的 PR，评审 | 主人 | 有写权限 | 外部 | 不送 | 不送 | 外部 | `TestTrustTableReplies/手动关联的_PR，评审` |
| 手动关联的 PR，行内评论 | 主人 | 有写权限 | 外部 | 不送 | 不送 | 外部 | `TestTrustTableReplies/手动关联的_PR，行内评论` |

- 只读成员与查不到的两列，用例里 GitHub 都标着「组织成员」。没有这个标记的，在可信线程和手动关联的线程里不送；一直查不到时通知主人。
- 不在规则名单里的机器人一律不送：`TestCanDrive`。名单只认 GitHub 标为 Bot 的账号，同名的普通账号不算：`TestCanDriveMatrix`。
- **CI 回流**没有作者：检查名、链接只放进数据块，不标成任何人写的。`TestCIFailureDelivered`、`TestEventShortFieldsCannotEscape`。

### 评论或评审还没入队

- GitHub 限流时，等到 GitHub 给出的恢复时间再查，不占普通重试次数，也不按外部处理。重启后继续等。同一个 issue / PR 后来的事件（包括主人写的）按收到的顺序排队，别的仓库和编号照常处理。触发规则也等，查清之前不开线程。见 `TestIntakeQuota`。
- 限流时每个 issue / PR 最多排 20 条（含队首），与该关联一小时能接收的条数相同。满了不再收新事件。**24 小时只限制正在等额度的队首**，从收到这条事件时算起。队首超时后，后排照常处理；例如等了 25 小时的主人评论仍可送达。排满、超时分别提醒一次。见 `TestIntakeQuotaBounds`、`TestIntakeOnlyQuotaHeadExpires`。
- 读账号或项目暂时出错，隔 30 秒、60 秒再试，共试 3 次。恢复后只送一次；仍读不到，通知里写仓库、编号、作者和开头几个字。没有绑定或关联的照旧忽略。见 `TestIntakeStore`。
- 没有组织成员等标记、也不符合其他放行条件的人，「我的账号」查不了他的写权限时不送。每个线程提醒一次；信任他就把他加进规则的「维护者」。查明只有读权限的仍不送，不报查询失败。见 `TestIntakeCannotCheck`。
- 同一原因持续期间不重复提醒，恢复后再出问题可以再提醒；提醒记录在内存里，重启后重新计。
- webhook 和轮询都收到同一条评论时，自动回流只送一次。主人手动重放是一次新请求，按现在的关联、规则和权限处理；原来已送达、已放弃，或原线程归档后改关联了新线程，都可以重新送。见 `TestIntakeDuplicate`、`TestReplayComment`、`TestReplayFirstSuccessfulDelivery`、`TestReplayReviewWaitsForQuota`。

### 评论还没送进去，写的人权限变了

入队时有写权限（或在规则名单里），送进线程之前再查一次。一行是一种线程，前两列的用例是 `TestPermissionLostWhileQueued`，每种都另测了重启后再投；第三列的用例写在格子里：

| 线程 | GitHub 明确答了没有权限 | 没查到（重试到上限，或授权失效、没有 push 权限） | 后来才有权限 |
|---|---|---|---|
| 不可信 | 标成外部送 | 标成外部送 | 仍标外部：`TestRecheckAuthorsBeforeDelivery` |
| 可信，写的人是 issue 作者 | 不送，通知主人 | 不送，通知主人 | 入队时就不送：`TestAuthorPermissionChanges` |
| 可信，写的人是别人 | 不送，通知主人 | 标成外部送 | 仍标外部：`TestPermissionGainedWhileQueuedStaysExternal` |
| 升级前由外人触发、当时按可信开的 | 不送，通知主人 | 不送，通知主人 | 入队时就不送：`TestOldTrustedThreadOpenedByOutsider` |

- 授权失效、没有 push 权限、权限接口回 404：`TestCannotCheckIsNotLost`。
- 投递前碰上额度用尽时等到恢复再查，不算进重试次数：`TestFlushWaitsForQuotaReset`。
- 已入队、投递前复核时读不出账号表，整批保留，隔 30 秒、60 秒再试。第 3 次失败时提醒一次，之后继续重试，间隔翻倍到最多 8 分钟。读库失败不算权限查询失败，恢复后按复核结果送达。见 `TestFlushIdentityReadFailure`。
- 同一批里别人的照常按先后送，不送的那几条不再重试。
- 通知写明不送的是谁的、开头几个字。确认没有写权限的，每个人在一个线程里只说一次。暂时出错的可能是自己人的话，逐条说，一条通知写两条：`TestWithheldNotices`。
- 通知不会刷屏：「我的账号」一直查不了时（授权失效、没有 push 权限）每个线程只说一次，写明怎么办，恢复后再失效再说；暂时出错的每个线程每小时至多 4 条通知，超出的合成一条写总数和是谁：`TestHeldNoticesDoNotFlood`。
- 升级前入队、没有作者关系的行按外部算：旧的外人线程不送，其余标成外部送。
- 排队期间仓库改名或转给别人：权限一律按仓库 id 查，不看名字，旧 owner 不再算有权限；旧名字被别人拿去另建仓库也不会查到那一个。没收到改名通知、没有项目记着这个仓库时同样：`TestRepoMovedWhileQueued`。读不出现在的名字时先不送：`TestRepoNameUnreadableBeforeDelivery`。
- 迟到的事件带着旧名字、旧名字又被占用：按事件里的仓库 id 查，不算有写权限，线程不可信：`TestLateEventAfterTransferIsUntrusted`。
- 打标签触发规则、用 accepted 标签或 go ahead 评论授权实现：仓库主人身份按仓库编号现查，不凭迟到事件里的旧名字或 `OWNER` 标记。我的账号和规则维护者仍可授权；线程是否可信仍单独判断：`TestLateOwnerActions`、`TestCanLabel`、`TestTaskImplAuth`。
- 入队时就确认没有写权限的，后来被拦时通知照样写「没有写权限」，只说一次；升级前入队的行没有这一项，算没查到：`TestHeldNoticeKeepsQueuedVerdict`。
- 旧线程由谁触发暂时查不到时先不送，稍后再查；一直查不到按外人触发算：`TestOldThreadOpenerUnverifiedBeforeDelivery`。

## 线程开出来之后

| 之后发生什么 | 不可信线程的结果 | 用例 |
|---|---|---|
| 维护者来评论 | 照他的要求做，仍拿不到密钥 | `TestMaintainerDirectsUntrustedThread` |
| 分叉 | 仍不可信 | `TestForkKeepsUntrusted` |
| 子线程 | 不可信 | `TestOrbThreadCreateFromUntrustedParent`、`TestCreateUntrustedInheritedByChild` |
| 换环境：原地更换 | 新环境仍不可信 | `TestSwapHappyPath` |
| 换环境：搬到别的机器 | 新环境仍不可信 | `TestSwapTransferDesktopState/d_untrusted` |
| 换环境：保存后恢复 | 新环境仍不可信 | `TestRestoreDesktopState/d_untrusted` |
| 启动失败后重试 | 唤醒原来的环境，仍不可信 | `TestExplicitWakeRetriesFailures/不可信线程` |
| 归档后重新触发 | 按现在的权限重新判 | `TestAuthorPermissionChanges` |
| 给自己设定时 | 只能设自己这条线程的，不能新开线程；仍不可信 | `TestUntrustedThreadSchedulesOnlyItself` |
| 结果交给 Bot | 只进受限的一轮：只能读、告诉主人 | `TestUntrustedStaysUntrusted`、`TestRestrictedDeliversOnlyToRestrictedAgent` |
| 协调者读它的回报 | 包成外部内容 | `TestUntrustedBoundaries` |
| 协调者读过之后另开线程 | 新线程可信；协调者读到的是包好的外部内容，由它判断 | 没有正式用例，复查时跑临时用例确认过 |
| 换人查 | 不支持，直接拒绝 | `TestStartRejectsWhatCannotBeChecked` |

可信线程里，作者后来失去写权限：不再收他的新内容，通知主人一次，别人的照常（`TestAuthorPermissionChanges`）。已经排在队列里的同样不送，见上面「写的人权限变了」。

升级前开的可信线程：触发的人或作者现在没有写权限的，不再收没有写权限的人的新内容，结果只交给受限的主线（`TestOldTrustedThreadOpenedByOutsider`、`TestOldTrustedThreadWithOutsiderContent`）。它已经拿到的密钥收不回来。

不可信线程的环境拿不到密钥、MCP 与记忆，由 `TestPlanUntrustedCredentials` 与 `internal/egress/untrusted_test.go` 覆盖。

## 人工核对看这几处

按重要程度排。

1. **`internal/github/triggers.go` 的 `fire`**：决定线程可不可信。
   - 正常：`untrusted` 那一行把「任何人」档、PR 打开、触发的人是外部、作者是外部四种情况用「或」连起来；之后建线程时原样传 `Untrusted: untrusted`。
   - 有问题：少了其中一种；中间有别的地方把 `untrusted` 改回假；上面查权限出错时没有直接返回，而是接着往下开线程。
2. **`internal/github/content.go` 的 `relationOf`**：判定一个人是谁。
   - 正常：先假定是外部，只有是主人、在规则名单里，或现查到有写权限，才返回别的；仓库 owner 没有捷径，同样现查。查询出错时返回外部加一个错误；没查到的 `why` 写明原因，只有 GitHub 明确答了没有才是 `doubtNone`。
   - 有问题：拿 GitHub 事件里自带的 `author_association` 当依据；登录名和仓库名的前半段相同就算有权限；出错时返回了「有写权限」；没查到时 `why` 是 `doubtNone`，被当成「确认没有」；机器人只比名字、不看它是不是机器人账号。
3. **`internal/github/gate.go` 的 `isWriter` 与 `cachedPerm`**：真正去 GitHub 查权限。
   - 正常：`fresh` 为真时，缓存里的「有权限」不算数，要重新查；限流先于 403 判断，当成出错，不缓存。
   - 有问题：`relationOf` 在开线程（`fire`）或投递前（`recheckAuthors`）传了 `fresh = false`；限流被当成「没有权限」存进缓存。
4. **`internal/github/listen.go` 的 `recheckAuthors` 与 `flushKey`**：评论送进线程前再查一次。
   - 正常：先按仓库 id 取现在的名字，再查权限，再拼消息，再交给线程；入队时是外部的永远保持外部；查不到就整批先不送。每条都再过一次 `barred`（和入队的 `listen` 用的是同一个），被拦的从要送的行里去掉、结清、通知主人。
   - 有问题：拼好消息之后才查；有把外部改成别的身份的路径；出错后照样送出去；`listen` 与 `recheckAuthors` 有一处没有调用 `barred`，或被拦的行仍在拼消息的 `msg` 里；查权限按仓库名、而不是仓库 id；读不出现在的名字时照样送了。
5. **`internal/github/message.go` 的 `composeEvent` 与 `content.go` 的 `dataBlock`**：把别人写的字和 Oryn 的话分开。
   - 正常：标题、正文、文件名、检查名、作者名都只进 `dataBlock` 的一行 JSON；块外只有固定句子、仓库名、编号、地址和条目序号。
   - 有问题：在块外拼了标题、正文或检查名；自己拼 JSON 而没有用 `json.Marshal`。
6. **`internal/threads/threads.go` 的 `restrictUntrusted` 与 `Fork`**：不可信的标记不能丢。
   - 正常：父线程或它的环境不可信，子线程就不可信；分叉照抄来源的标记；不可信线程必须全自动、只能用新环境、不带浏览器登录态。
   - 有问题：只看父线程、没看它的环境；读父线程出错时当成可信继续；新加的建线程入口绕过了 `restrictUntrusted`。
