# 助手的电脑

全局助手专用的一台执行环境：它在里面做什么、在哪里查看与操作、怎样选规格和重置。

在线版（带截图）：https://docs.oryn.best/guide/assistant/computer/

助手的电脑是一台属于全局助手的普通执行环境（orb）。全库只有一台，主线与所有助手对话共用。助手需要跑命令、处理文件、操作桌面时用它，这是助手的[三层能力](skill://oryn-docs/guide/assistant/overview.md)里的第二层。

这台环境第一次用到时创建，空闲时照常冻结，助手调用前由控制面自动唤醒，等待就绪最多 90 秒。它不进预热池、不参与项目快照，线程不能挂到它上面。它的网络、出站策略与密钥下发和不属于任何项目的普通环境相同。

## 了解助手怎样使用它

助手本身仍在协调宿主的沙箱里，经一组 `computer_*` 工具遥控电脑里一个不调模型的工具执行器：

- `computer_bash`、`computer_read`、`computer_write`、`computer_edit`、`computer_grep`、`computer_glob`、`computer_find`、`computer_ast_grep`、`computer_ast_edit`、`computer_eval`、`computer_lsp`、`computer_wait`：由电脑里的工具执行器执行，转录里的卡片与对应的普通工具相同。
- `computer_upload`、`computer_download`：在电脑与[文件库](skill://oryn-docs/guide/assistant/library.md)之间搬文件。
- `computer_record`：录制电脑桌面，停止后存入文件库。

输出流式回传，图片原样到达，取消会传到电脑里。录屏的大小上限同 `computer_download`，超过时留在电脑的 `$HOME/recordings/` 下；桌面控制的联动见[远程桌面与人机接管](skill://oryn-docs/guide/workbench/desktop.md)。

工具执行器连续 30 分钟没有调用就退出，下次调用再拉起。

## 打开「助手的电脑」页面

页面地址是 `/assistant/computer`。页头一行装下状态、页签与电源钮：就绪时可以「暂停」，冻结或停机时可以「唤醒」。三个页签铺满页头以下的空间，上次停留的页签会记住：

| 页签 | 内容 |
|---|---|
| 「概览」 | 规格、CPU 与内存曲线、最近 24 小时的状态时间线、电脑工具是否就绪、助手与你最近使用的时间、镜像与版本 |
| 「桌面」 | 通过共用任务栏查看、操作或接管远程桌面 |
| 「文件」 | 浏览电脑里的文件 |

页头的更多菜单里可以「复制 orb ID」或「重置」。

［截图：「助手的电脑」概览页签：左侧是就绪状态、Provider 与规格、CPU 与内存曲线和最近 24 小时的状态时间线，右侧详情列出电脑工具、最近使用时间、创建时间、镜像、版本与 orb ID］

## 选择 Provider 与类型

在「设置 → Bot → 通用设置」的「助手的电脑」里选 Provider 与类型，留空按默认解析。选择在电脑创建时使用；已有的电脑要换规格，先重置它，下次用到时按新的选择重建。

## 重置电脑

在「助手的电脑」页面的更多菜单里点「重置」。重置删除这台环境，下次助手用到时重建一台空白的电脑。

> **警告**
>
> 重置会删除电脑里的全部文件。需要保留的文件先让助手用 `computer_download` 存进文件库。

## 控制它能产生的影响

助手在电脑上的操作不写审计，只在对话转录里留下工具卡。电脑里能执行任意命令、能联网，助手读到的不可信内容可以经它产生外部副作用。不希望这样时，在[网络隔离](skill://oryn-docs/admin/install/network-isolation.md)上收紧这台环境，或不要让助手用电脑处理不可信内容。

## 限制

| 项 | 值 |
|---|---|
| 每个实例的助手电脑 | 1 台 |
| 唤醒后等待就绪 | 最多 90 秒 |
| 工具执行器空闲退出 | 30 分钟 |

## 相关

- [认识全局助手](skill://oryn-docs/guide/assistant/overview.md)
- [文件库](skill://oryn-docs/guide/assistant/library.md)
- [环境如何随线程生灭](skill://oryn-docs/guide/environments/lifecycle.md)
- [助手联网、MCP 与后台研究](skill://oryn-docs/admin/components/assistant-network.md)
