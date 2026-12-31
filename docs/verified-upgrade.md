# 同一份升级器：隔离演练和受控切换

这是要验证的真实升级路径。**没有通过完整演练和另行审批，不得安装到正式机。** 它替代旧手工套件，不调用旧脚本、不接纳旧计划。`scripts/test-offline-rescue.sh` 只是小数据预跑，不是这条路径。故障注入只在单独的 `scripts/exercise-upgrade.sh` 中，升级器没有测试分支或任意命令字段。

## 固定身份

从获准的干净提交构建一次，不在两台机器分别编译。不要从含未提交内容的工作树编译：

```bash
CGO_ENABLED=0 go build -buildvcs=true -trimpath -tags nodynamic -ldflags '-s -w' -o /var/tmp/oryn-rescue ./cmd/oryn-rescue
go version -m /var/tmp/oryn-rescue
sha256sum /var/tmp/oryn-rescue
```

核对 `vcs.revision` 和 `vcs.modified=false`，把提交、程序和计划摘要保存在独立电脑，分别做演练和正式机器的配置审查。**同一份程序**先演练、后部署。配置不允许未知字段。路径不通过环境变量展开，不能填 shell 表达式；配置、冷备上级、清单、程序和临时目录需由管理员控制。每次失败换全新 `RunDir`、`Cold.Backup` 和本次审批，不把另一次操作的回执改名再用。

### 计划字段与逐项差异

JSON 中使用下表列名。这里不提供可直接执行的线上计划。主机账号、凭据、真实对象和业务端口不进仓库。

| 字段 | 两端约束 | 可不同的值 |
|---|---|---|
| `Commit`, `EngineSHA256` | 40 位干净升级器提交、64 位二进制散列 | 不得不同，不是业务程序提交号 |
| `OldVersion`, `NewVersion`, `NewSchema`, `Cold.Schema` | `/healthz` 返回的完整旧新版本、两份库号；迁移集必须随目标复核 | 不得不同；业务版本改变重演 |
| `Start`, `CloseBefore`, `StopBefore` | RFC3339 绝对时间，含时区；含起点、不含两项截止，最长一小时。前两项为可关入口窗口，最后一项为可发停止命令的截止 | 每次重新授权的日期和时间 |
| `BudgetSeconds`, `QuietSeconds`, `HealthSeconds`, `Gate.ScheduleGuardSeconds` | 停控制面后的开库前预算、连续空闲、单次健康等待、定时保护；最后一项不短于预算 | 实机演练用正式预算；改预算需重核 |
| `Gate.Startup`, `Gate.Reports` | 默认空对象。仅接受重新审批的线程 ID→原始帧 SHA-256 前 16 位、回报 gen→整行规范化摘要前 16 位。缺失、变动或新增都拒绝 | 演练用合成 ID 和合成数据摘要，正式值来自只读复核和单独批准 |
| `RunDir`, `Cold.Backup`, `Cold.Data`, `Cold.Files` | 前两项是不存在的新目录；后两项是已有数据根、程序及配置文件清单。完整包含配套密钥、附件、协调宿主、私有草稿及旧的 `tmp`、`library/out`。逐项核对是否有外置目录，不能靠软链接备份目标 | 实机绝对路径与独立空间位置；演练用合成文件和凭据 |
| `MinBackupBytes`, `Cold.ReserveBytes` | 两者都须为正；启动前预估、冷备时按实际树重新算。不能用预期 reflink 节省量蒙混过关 | 各机实测容量，详见下节 |
| `ControlUnit`, `ProviderUnits`, `Cold.Units`, `Cold.UpgradeUnit` | 控制面、供应端列表、前两者依次拼接、独立升级单元。每个必须是完整 `.service` 名。控制面和升级单元在操作期间都必须 `Restart=no` | 演练用 `oryn-drill-` 前缀专属单元；正式按核对的注册名 |
| `Ports`, `HealthPort`, `RescuePort` | 需要隔离的本机 TCP 端口列表，包括监听和供应端回连入口，127.0.0.1 健康口必须在其中。独立救援端口须排除。先查反代和直连没有其它入口 | 不同机实际监听与外部救援口。不能用本规则代替外部负载均衡、容器转发或其他主机的隔离 |
| `OldImage`, `NewImage`, `MemoryContainer` | 两个已加载 Docker 镜像的完整 `sha256:` ID、已有健康检查的记忆 API 容器名；**不是归档摘要或浮动标签**。核查新旧供应端配置逐一指向正确镜像 | 测试网的容器名、隔离重建的基底及配置可能不同。版本、工具和基线须重新核对并说明差异 |
| `Files` | 非空对象数组，每项 `Live,Next,OldSHA256,NewSHA256`。同文件系统上两个独立普通文件、相同权限和属主。每项 `Live` 直接列入 `Cold.Files`。配置用新旧各自的实际散列，不把机密写入 JSON | 预置路径、配置内容与配置散列。业务程序散列应一致，旧版只能重建时须标出差异 |
| `DiskList`, `DiskListSHA256` | [三盘预验清单](offline-rescue.md#3-三盘逐个预验)及其外部核准摘要。`New` 和 `Live` 同盘；`Saved` 为独立的旧盘副本。根盘不在普通 `Cold.Files` 中。硬链接先建好再完整读取 | 各自文件身份与根盘散列，差异需可追溯。不得从另一台机器复制复核记录 |

## 真实执行顺序与目录

1. 在窗口外单独取得可用的 PostgreSQL 备份并验证可恢复。确认没有在途部署，外部管理员能不经控制面接管，测试网有可丢弃的快照。核实 `nft`、`docker`、`systemctl`、`cp`、`/proc/pressure/io`、Landlock、Btrfs、网络、镜像、内核、供应端资源与配套配置。确认 `oryn_upgrade_gate` 表不存在。不要把无需升级的宿主机服务加入清单。
2. 仅在已获准的机器上配置本次独立 `Type=exec` 升级单元，`User=root`、`Restart=no`、`UMask=0077`、`KillMode=control-group`，不启用、不设定时、不依赖控制面。不准配置 `ExecStartPre` 或 `ExecStopPost` 覆盖数据。`ExecStart` 直接设为受信任的绝对路径 `oryn-rescue upgrade 计划绝对路径 计划SHA256 START-APPROVED`，不要经过 shell。确保 `systemctl show` 看到的控制面 `Restart=no`，避免自动重启掩盖失败；临时覆盖须单独审查并在验收后撤销。**安装不代表获准启动**。
3. `oryn-rescue upgrade-check 计划绝对路径 计划SHA256` 做只读预查。核对清单、镜像、端口、空间、压力、实际机上程序和配置、健康、401、库号、归档例外及活动任务。连续五分钟低压、整点任务结束、无新增错误等需操作人独立观察。升级单元不等忙碌会话结束，检查未过即退出。必须等所有会话自然空闲并获得当次明确批准，不能靠豁免升级线程自己发起。
4. 升级单元内再次核准自身 PID 和时间，空闲复查后加专用 nft 表，允许 `127.0.0.2` 健康探针，其余入站业务端口拒绝。停记忆 API，最后复核，再停控制面与供应端。**在停净后、程序和根盘尚未交换时，由同一二进制调用 #761 的 `coldBackup`**。只免除正在执行此步骤的升级单元自身，控制面、全部供应端和库占用照查。独立 `backup`、`check` 和 `restore` 仍要求升级单元也停净。完整数据树及文件逐项另存到 `Cold.Backup/item-000` 等，根盘绑定已验的独立旧盘副本。`manifest.json` 只在校验完成后生成，摘要输出到单元日志，记到独立电脑。未得到完成清单不能做整份恢复。
5. 用 `RunDir/trial/oryn.db` 的另一份副本经升级器所编入的 `store.Open` 试迁移、检查版本、`quick_check` 和外键，不启动副本网络或后台任务。此处验证的是数据库迁移，不等于获得独立的候选启动、协调宿主或环境烟测；**这些必须在窗口前的真实演练单独通过**。随后逐一原子交换程序与配置，再查三盘身份，最后交换根盘。切换后 `Next` 和 `New` 路径存放换下的旧件，不能清理。
6. 写入 `crossing` 后尝试新版。开库前失败尝试按相反顺序换回，开放入口前检查版本和 401。越界后失败不反向交换：停净，另存数据树到 `RunDir/hold`，写 `hold.json` 后只试一次新版。停净、保存或重试失败停在现场。重新开放后再启动供应端、记忆 API；服务未恢复报 `PARTIAL`，绝不自动退。随后人工核对租约、真实回复、附件、记忆读写和两类环境。

### 空间与时间

以完整数据和所有 `Cold.Files` 合计 D、数据库 B、空闲保留 R 计，不含独立 FC 盘：成功路径在原有数据之外至少留 `D+B+R`；越界失败另留 D。整份恢复还须为另存和交换分别留 D。若原件、冷备、试迁移、故障另存、恢复另存和暂存都在同盘，就需约 `5D+B+R` 总空间，另加镜像、程序材料和运行现场。示例 D=35 GiB、B=11 GiB、R=30 GiB 对应 216 GiB，另有约 40 GiB 镜像和工具时 256 GiB 同盘几乎没有余量；必须分卷或先安全归档上一轮试件。FC 盘按三盘、VM 可写盘、快照及余量另算。未完成及每次中断遗留目录必须另计。

15 分钟等预算只约束第一次开新库之前的步骤边界，不强杀大复制。完整复核会读写大量数据，未测前不可承诺恢复时长。计划中应留出各自的真实最坏情况。时间和每设备计量见[复验清单](offline-rescue.md#4-真环境重跑清单)。

## 外部注入与恢复（仅在一次性演练机）

每项恢复干净快照再重来，重新读三盘，套用同一 SHA-256 的升级器和本轮计划。引导测试机者把当次 boot ID 记入 `/run/oryn-disposable-guest`，所有单元必须是 `oryn-drill-*.service`。**正式机器不分发、不运行故障脚本**。脚本只改变外部条件，不会替代真实升级器或填写结果。示例调用：

```bash
bash scripts/exercise-upgrade.sh "$SCENARIO" "$PLAN" "$APPROVED_SHA" ISOLATED-DRILL
```

- `UPGRADED` 正常基线；`ROLLED_BACK` 让一个待交换目标成为挂载点，观察自动恢复旧版。
- `HOLD_STOPPED` 令控制面后续启动失败，核实隔离、留存和唯一一次新版重试；`PARTIAL` 令一个供应端启动失败，确认不触发自动覆盖。
- `HOLD_BLOCKED` 在另存完成、重试新版时，让另一进程持有数据库直到报告写出。要求末次停止后不能误报 `HOLD_STOPPED`，且入口仍隔离。错过注入时机或持有者提前退出不算通过。
- `ROLLBACK_BLOCKED` 在冷备成功、试迁移时由额外进程打开库；`ROLLBACK_INCOMPLETE` 阻止一个文件交换且让旧控制面启动失败。检查故障解除前拒绝恢复。
- `INTERRUPTED` 在冷备成功后中断真实升级单元，核对没有伪造的成功结果。错过时点、状态不匹配都算失败，不准把演练结果改成目标状态。

每个故障用本次 `Cold.Backup` 的独立摘要，先做[只读检查、另存和整份恢复](offline-rescue.md#2-备份契约和人工操作)，重新核验旧数据、原件另存、冷备不变和所有服务。再做一次恢复中断测试。**脚本故意不自动执行覆盖，不自动撤掉入口表，也不负责生成用户批准。**

## 单人接管卡（演练前草案，不是生产许可）

从已核实的外部独立管理终端检查 `uname -n`、`id -u`；对照事先留在电脑上的机器、单元名、路径和摘要。先只读：

```bash
systemctl show "$UPGRADE" "$CONTROL" -p Id -p ActiveState -p MainPID -p Result
journalctl -u "$UPGRADE" -n 40 --no-pager
ls -lt "$RUN" | head
if test -s "$RUN/result.json"; then jq '{Step,Time,Crossed}' "$RUN/result.json"; fi
nft list table inet oryn_upgrade_gate
curl --interface 127.0.0.2 -fsS -m 3 -H 'Accept: application/json' "http://127.0.0.1:$PORT/healthz"
```

- 单元正在执行：不要重启、重复启动或手动开门。看递增序号的阶段记录。`ROLLED_BACK` / `CANCELLED` 对照旧版健康；`UPGRADED` 对照新版。`PARTIAL` / `HOLD_RUNNING` 可能已有新写入，先核对服务和记录，不能直接回旧版。
- `HOLD_BLOCKED`：停止失败，或无法确认所有写入者都停了。即使已有 `hold.json`，也**不要启服务、开入口、换程序或覆盖库**。先核对控制面和各供应端的 PID、作业和占库进程。`HOLD_STOPPED` 只表示最后一次核查通过，不代表另存成功，也不保证服务此刻仍停着。
- 两种 `HOLD_` 停机状态、两个 `ROLLBACK_` 失败状态，或单元已停却没有结果：保持入口隔离，重新确认实际 PID、占库情况、当前程序、根盘方向、冷备清单和 `hold.json`。无结果不能推断未越界，尤其是已有 `crossing` 的情形。日志、数据库或原始配置只留本机。
- 查 `systemctl show "$UPGRADE" -p ExecMainStatus` 和 `jq '.Proof' "$RUN/result.json"`。退出码 **21** 是 `HOLD_BLOCKED`，**20** 是 `HOLD_STOPPED`，都不是成功。`Stage`、`At` 标出最后检查点及时间，`Confirmed`、`Unconfirmed` 分列已确认和未确认项，`Holders` 列出当时持有库或映射的 PID。状态查询失败、超时或看不全 `/proc` 仍然阻断；空列表不等于排除了未查到的进程。不要按历史 PID 直接结束进程。结果文件未落盘时，以单元日志和重新核查为准。
- `UPGRADED`、`ROLLED_BACK`、`CANCELLED`、`HOLD_RUNNING` 发布前复查专用拦截表已撤、已配置的服务和主进程在运行、记忆 API 健康、控制面版本、鉴权与库号。不满足则降为 `PARTIAL`。这不是对外网可达性或供应端租约的保证。
- **先别执行任何恢复性写入。** 只有获得独立批准、写入者停净、清单完整且明确接受冷备之后的新增退出在线视图，才使用整份 `restore`。它不改外部记忆库或虚拟机可写盘。若只恢复新版，不可把旧版程序直接指向新版库。任何开门操作必须在核实版本、健康、鉴权和入口规则归属后另行批准。
