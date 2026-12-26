# 备份

控制面数据目录、Hindsight 记忆服务与自建推送网关各要备份什么，丢失后会怎样，以及来源中给出的备份与恢复命令。

在线版（带截图）：https://docs.oryn.best/admin/operations/backup/

一套 Oryn 有三处需要备份的状态：控制面的数据目录 `data_dir`（缺省 `/var/lib/oryn`），启用记忆时的 Hindsight 数据库，以及自建推送网关时网关的数据目录。本页逐项列出要备份的内容和丢失后的后果，只写 Oryn 文档给出的命令与恢复步骤。

## 备份控制面数据目录

`data_dir` 里的以下内容由控制面生成，备份 `data_dir` 时都要包含：

| 路径（相对 `data_dir`） | 内容 | 说明 |
|---|---|---|
| `oryn.db` | 控制面的 SQLite 库 | 与 `repos/` 一起备份、一起恢复，见下文 |
| `repos/` | 外部仓库的裸镜像，以及 Oryn 托管仓库的正本 `<项目 id>.git`（目录里有标记文件 `oryn-hosted`） | 托管仓库的正本没有别的副本 |
| `master.key` | 加密密钥库的主密钥，首次启动生成；`models.yml` 里的字面 API key 导入后存进这个密钥库；浏览器 Profile 归档与工作区备份也用它加密 | 务必备份，异机保存 |
| `vapid.key` | Web Push 的 VAPID 私钥，首次启动生成 | 与 `master.key` 一起备份 |
| `push-gateway.key` | 启用推送网关时生成的主机签名密钥，网关凭它识别本实例 | 删掉它等于轮换：全部网关订阅失效，App 下次进入时自动重新授权 |
| `ssh-gateway.key` | SSH 网关的主机密钥，首次启动时生成 | 换掉之后，各执行环境（orb）与在线 Runner 在下一次下发时拿到新的 `known_hosts` 条目，不用手工处理 |
| `orb-tls/` | 开启 `orb_tls` 时生成的自签 CA 与服务端证书 | 删除后会生成新的 CA，之后要重建所有环境 |
| `workspace-archives/` | 闲置回收留下的工作区备份（每份一个 `wsa_<ULID>.oss`，由 `master.key` 加密），以及跨 provider 热换途中的中转备份 | 环境释放后，线程的工作区只在这里；与 `oryn.db`、`master.key` 取自同一时间点，见下文 |

> **不要漏掉 repos/**
>
> `repos/` 不全是可再生的缓存。托管仓库的正本只在这里，备份 `data_dir` 时必须包含 `repos/`，并与 `oryn.db` 一起备份。删除项目时托管仓库随之删除，不可恢复。

## 恢复到旧备份后清理托管仓库

`oryn.db` 与 `repos/` 要一起恢复。把库恢复到旧备份后，找不到项目行的托管仓库不会被删除：`orynd` 启动时把它移到 `<data_dir>/repos/orphaned/<项目 id>.git-<Unix 秒>`，并在日志里记一条错误。镜像的任何清理逻辑都不会删带 `oryn-hosted` 标记的目录，`orphaned/` 也不自动清理；确认不再需要后，手工删除 `orphaned/` 下对应的目录。

## 工作区备份 workspace-archives/

长期不用的环境被[保存并释放](skill://oryn-docs/guide/environments/lifecycle.md#闲置回收保存工作区并释放环境)后，它的仓库、未提交的改动与会话只存在于 `<data_dir>/workspace-archives/` 的备份文件里。

> **警告**
>
> 备份文件用 `master.key` 加密。丢了 `master.key`，全部工作区备份都无法恢复，对应线程只能查看。

- **一起备份、一起恢复**：`workspace-archives/` 要与 `oryn.db`、`master.key` 取自同一时间点。库里记着每份备份的校验和，文件缺失或对不上时，恢复会失败（线程显示「工作区恢复失败：导入工作区失败」）。
- **不要拿旧库配新目录**：`orynd` 启动时会删掉库里没有对应记录的备份文件与全部写到一半的 `.tmp` 文件。把 `oryn.db` 恢复到旧备份、却保留较新的 `workspace-archives/`，较新的备份文件会被清掉。
- **容量**：备份不压缩，大小约等于仓库的 `.git`、未被忽略的文件、各线程会话与 `~/orb-backup/` 之和，与 `oryn.db`、`repos/` 共用数据盘。合计上限由 `workspace.archive_max_total_gb` 控制（默认 200 GB），「设置 → 回收与存储」的「备份用量」行显示当前用量。见 [`orynd.yaml` 参考](skill://oryn-docs/reference/config/orynd-yaml.md)。

## 备份 Hindsight 记忆

启用了 [Hindsight 记忆服务](skill://oryn-docs/admin/components/hindsight.md)时，记忆存在 Hindsight 自己的数据库里，不在 `data_dir` 中。

`hindsight-admin backup` 在一个 `REPEATABLE READ` 事务里导出整个库（bank、document、事实、实体、mental model），得到一个 zip。备份和恢复都只对 `public` schema 生效，这也是 Oryn 所用租户扩展的默认 schema。下面的 cron 条目每天 3:30 备份一次、保留 14 份，示例里 Oryn 源码目录是 `/opt/oryn`，备份目录是 `/var/backups/oryn/`：

```cron
30 3 * * * cd /opt/oryn && f=hindsight-$(date +\%F).zip && docker compose -f deploy/hindsight/compose.yaml exec -T api hindsight-admin backup /tmp/$f && docker compose -f deploy/hindsight/compose.yaml cp api:/tmp/$f /var/backups/oryn/ && docker compose -f deploy/hindsight/compose.yaml exec -T api rm -f /tmp/$f && find /var/backups/oryn -name 'hindsight-*.zip' -mtime +14 -delete
```

也可以直接对库做 `pg_dump`：

```bash
docker compose -f deploy/hindsight/compose.yaml exec -T db pg_dump -U hindsight_user -Fc hindsight_db > hindsight.dump
```

管理页的「导出」是一个只读的 bank 归档，用来在 Oryn 之外查看或迁移，不能代替备份。

## 恢复 Hindsight 记忆

> **警告**
>
> 恢复会清空目标库。

1. 用 `docker compose cp` 把备份的 zip 放进容器。
2. 执行 `hindsight-admin restore /tmp/<文件>.zip --yes`。
3. 再执行一次 `hindsight-admin repair-bank --all`。

换嵌入模型失败、需要退回旧模型时的恢复方式不同（保持 API 停止，在一次性容器里恢复），见 [Hindsight 记忆服务](skill://oryn-docs/admin/components/hindsight.md)。

## 备份自建推送网关

自建网关时，备份网关 `data_dir`（缺省 `/var/lib/oryn-push-gateway`）下的 `master.key` 与 `gateway.db`。两者缺一不可：没有 `master.key` 解不开库里的令牌。

在线备份：

```bash
sqlite3 gateway.db ".backup gateway.bak"
```

或者停掉网关服务后，把 `gateway.db` 连同 `-wal` 文件一起拷贝。

丢失这两个文件的后果有限：所有授权失效，`orynd` 下一次投递收到 410 后删除订阅，App 下次同步时重新授权。在此期间不发推送。

## 限制

| 项 | 值 |
|---|---|
| cron 示例保留的 Hindsight 备份份数 | 14 |
| Hindsight 备份与恢复覆盖的 schema | `public` |

## 相关

- [配置控制面](skill://oryn-docs/admin/install/control-plane.md)
- [仓库镜像与托管仓库入口](skill://oryn-docs/admin/components/repos.md)
- [Hindsight 记忆服务](skill://oryn-docs/admin/components/hindsight.md)
- [移动推送与自建推送网关](skill://oryn-docs/admin/components/push-gateway.md)
- [升级](skill://oryn-docs/admin/operations/upgrade.md)
- [环境如何随线程生灭](skill://oryn-docs/guide/environments/lifecycle.md)
