# M36–M39 — 总纲：顺序、依赖、共享契约与共同验收

> 状态：已完成（M36–M39 全部合入，2026-12-04；M37 S1 的 sysbox 与 Firecracker 实跑待部署宿主）。四份子计划：`docs/plan-m36.md`（出口代理与 Profile）、`docs/plan-m37.md`（同 provider 快照热换）、`docs/plan-m38.md`（访问令牌与对外线程 API）、`docs/plan-m39.md`（工作区导出导入：闲置回收与跨 provider 热换）。
> 调研底稿：`agent://OrbSwapScout`、`agent://ThreadApiScout`、`agent://BrowserProfileScout`。
> 本文只管跨计划的事；子计划与本文冲突时以本文为准，并回头修子计划。

## 顺序与依赖

| 里程碑 | 依赖 | 理由 |
|---|---|---|
| M36 出口代理 + Profile | 无 | 只动 orbd 桌面、镜像策略、egress 与 Profile 表；不碰线程与 orb 绑定 |
| M37 同 provider 快照热换 | 无（技术验证 S1 先行） | 新增 `swap_op`、改绑 CAS、旧 orb 重连豁免；M39 复用 |
| M38 访问令牌 + 对外线程 API | 无 | 只动 auth、新路由、审计；建线程走 `threads.Create` |
| M39 导出导入 + 闲置回收 + 跨 provider 热换 | **M37 全部完成** | 复用 M37 的状态机、改绑 CAS、旧 orb 处理；跨 provider 热换是 M37 对话框的第二条路径 |

实施顺序：**M36 → M37 → M38 → M39**。M36、M37、M38 之间没有代码依赖，但它们都改同一批共享文件（见下一节），所以**串行实施**：同一时间只做一个里程碑，避免迁移号、生成物与策略计数互相冲突。

## 共享契约（各计划必须遵守）

1. **迁移编号**：上游 main 已有 `0089_thread_work_states.sql`，四个计划整体顺延一位：M36 用 `0090–0091`，M37 用 `0092–0093`，M38 用 `0094–0095`，M39 用 `0096–0097`。用不到可以少用，不能占别人的号。实施时若基线已有更新的迁移，继续整体顺延并在子计划「实施记录」写明。
   **最终编号（2026-12-04 合入上游 M40–M43 时再次顺延）**：上游已占 `0092–0097`（M40–M43），M37–M39 的迁移整体移到其后：`0098_swap_ops`、`0099_access_tokens`、`0100_untrusted_credentials`、`0101_workspace_archives`、`0102_orb_workspace_archive`。各子计划正文里的旧编号是实施当时的记录，以本条与 `internal/store/migrations` 为准。
2. **生成物**：改 `schema/openapi.yaml` 或 `internal/store/queries/*.sql` 的步骤，同一提交里带上 `make gen` 的产物（`internal/apigen`、`internal/store/db`、`web/src/api/schema.d.ts`）。
3. **助手策略表**：每个新 operationId 在 `internal/coord/apipolicy.go` 分级，并在同一提交里更新 `internal/coord/apipolicy_test.go:87` 的计数（M36 开工前是 `opRead: 143, opWrite: 89, opConfirm: 65, opDeny: 136`）。四个里程碑串行，后做的计划写的是**相对开工时基线的增量**；子计划里写死的绝对值只在该计划单独落在当前基线上时成立，实施时按增量重算。凭据类操作（建代理、建令牌）一律 `opDeny`。
4. **orbd 保留端口**：新端口（M36 的浏览器转发器）加进 `internal/orbdrt/runtime.go:1344` 的 `reservedPort`，并补 portal / box app 拒绝该端口的测试。
5. **运维参数**：新增的可调参数（M37 旧 orb 保留时长、M39 回收四项）沿用 `idle.stop_after_frozen` 的链路：`internal/config` 默认值与校验 → `opsconf` 运行时覆盖 → openapi 运维设置 → `web/src/.../ServerSettings.tsx`。**取值 0 表示不进行对应的回收或限制**，在校验、默认值说明与界面提示里统一写明。
6. **i18n**：新文案中英两份都补（`web/src/i18n/locales/{zh-CN,en}.json`）；mock 接口补在 `web/src/mock/server.ts`。
7. **安全底线**：
   - 代理凭据与访问令牌明文不进 orb、不进日志、不进模型上下文；令牌只存哈希。
   - 令牌主体默认拒绝，只放行对外线程接口。
   - 令牌建的线程强制无 Profile，且是 `Automation` + `Untrusted`。
   - 不可信 orb（令牌线程、webhook 运行及其子线程）默认拿不到任何主人凭据（`env` 密钥、项目环境变量、Git 主机令牌、`proxy` 模式密钥替换、`/mcp/`、`/memory/`），按项目显式允许；`Automation + Untrusted + 无 Profile` 本身不是凭据边界。
   - 换 orb、回收都是「先验证新环境，再改绑，最后才处理旧盘」；任何一步失败都保留原 orb。
8. **线程的桌面出口状态随 orb 迁移**：M36 引入的「线程出口临时覆盖」与 Profile 绑定都挂在 orb 上。M37 热换与 M39 恢复建新 orb 时，必须把这两项原样带到新 orb（Profile 先由旧 orb 关闭式保存、释放租约，再由新 orb 取得），并在两份计划的验收里各加一条断言。若 M36 晚于 M37 落地，由 M36 负责补这条迁移逻辑。
9. **端口**：M36 的浏览器转发器用 orbd 端口 `7824`（7811 egress、7822 CDP 前门、7823 SSH 网关已占用）。
10. **不可信标记随 orb 迁移**：M38 引入 `orbs.untrusted`（不可信 orb 默认拿不到主人凭据）。M37 热换、M39 恢复与跨 provider 热换建出的新 orb 必须沿用来源 orb 的 `untrusted`、`automation`、`github_identity`，两份计划的验收各加一条断言。若 M38 晚于 M37 落地，由 M38 负责给 M37 的建 orb 路径补上沿用逻辑。
11. **不可信 orb 不碰可信磁盘**：不可信 orb 不认领预热池、不选用项目快照、不发布项目快照、不转成池 orb（M38 第 3a 节）。M37 热换与 M39 恢复给不可信 orb 建新 orb 时同样遵守：热换只能用这台 orb 自己的快照，恢复只能从基础镜像起再导入归档，不得走项目快照或预热池。

## 共同验收（每个里程碑收尾都要过）

| 检查 | 命令 | 通过标准 |
|---|---|---|
| 生成物一致 | `make check-gen` | 无 diff |
| 规格校验 | `make lint-spec` | 无错误 |
| Go 静态检查 | `go vet ./...` | 无输出 |
| 受影响包的测试 | `go test ./internal/<改动包>/... -count=1` | 全部通过；已知与本计划无关的失败见下文 |
| 助手策略计数 | `go test ./internal/coord/ -run TestAPIPolicy -count=1`（匹配 `TestAPIPolicyComplete`） | 通过（计数已同步） |
| 前端 | `cd web && bun run check && bun run test` | 通过 |
| 文档 | 人工核对 | `docs/features.md`、`docs/protocol.md`、`internal/coord/userdocs/` 相关页、README 已更新 |
| 界面 | 浏览器打开实际页面截图 | 新入口与状态按子计划的验收描述出现 |

**已知的既有失败**：在 orb 里跑 `go test ./internal/orbdrt/` 时，`TestComputerStartReturnsDefs`、`TestSetupGhConfig`、`TestRunnerWhoamiRejected` 会失败。原因是测试读到了 orb 自己的环境变量（`GH_CONFIG_DIR`、`DISPLAY` 等）；在基线上撤掉改动重跑同样失败。验收时把它们与本计划的改动分开看待，不在 M36–M39 里修。

## 可以停下的位置

- 每个里程碑独立可发布：M36、M38 做完即可停；M37 做完，热换可用、回收不可用。
- M39 内部：导出导入与验收通道（不删任何盘）可以先合入；回收开关默认值在 M39 最后一步才设为 7 天，在那之前回收不会发生。
- 回滚：迁移只加表和列，可以向前兼容地停用功能（把回收天数设为 0、关闭热换入口），不需要回退迁移。
