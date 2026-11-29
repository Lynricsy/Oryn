# 参考

命令行、配置文件、项目文件、界面、环境变量、术语与 API 的参考页索引。

在线版（带截图）：https://docs.oryn.best/reference/

参考页只列值：命令、键、字段、默认值与上限。要完成某件事，从[使用](skill://oryn-docs/start/what-is-oryn.md)或[部署与运维](skill://oryn-docs/admin/overview.md)的指南开始。

## 命令行

| 页面 | 内容 |
|---|---|
| [命令行总览](skill://oryn-docs/reference/cli/index.md) | `oryn` 的运行位置、凭据、退出码约定与全部命令的索引 |
| 各命令页，如 [`oryn thread`](skill://oryn-docs/reference/cli/thread.md) | 每个顶层命令一页，原样收录各级子命令的 `--help` 输出 |
| [orynd](skill://oryn-docs/reference/cli/orynd.md) | 控制面 `orynd` 的启动参数与管理子命令 |
| [orbd](skill://oryn-docs/reference/cli/orbd.md) | 执行环境（orb）里的守护进程 `orbd` 的参数，含在自己机器上接入 Runner 的 `--runner` 形态 |
| [oryn-push-gateway](skill://oryn-docs/reference/cli/oryn-push-gateway.md) | 自建推送网关的启动参数 |

## 配置文件

| 页面 | 内容 |
|---|---|
| [orynd.yaml](skill://oryn-docs/reference/config/orynd-yaml.md) | 控制面配置的全部键、类型、默认值与约束 |
| [provider.yaml](skill://oryn-docs/reference/config/provider-yaml.md) | Provider 配置，按 `docker`、`dispatch`、`firecracker` 驱动分节 |
| [推送网关 gateway.yaml](skill://oryn-docs/reference/config/push-gateway-yaml.md) | 自建推送网关配置的全部键、类型、默认值与约束 |

## 项目文件

放在仓库里、由 Oryn 读取的文件。

| 页面 | 内容 |
|---|---|
| [`.oryn/setup` 与 `.oryn/resume`](skill://oryn-docs/reference/project-files/setup-resume.md) | 环境生命周期脚本的查找顺序、运行时机、超时与日志 |
| [`.oryn/services.yaml`](skill://oryn-docs/reference/project-files/services-yaml.md) | 受管服务的字段、校验、注入的环境变量与重启策略 |
| [`.oryn/box.yaml`](skill://oryn-docs/reference/project-files/box-yaml.md) | box 应用的部署配置，以及部署目标文件 `.oryn/box-deploy.json` |
| [`.oryn/desktop/resume`](skill://oryn-docs/reference/project-files/desktop-resume.md) | 远程桌面就绪后执行的脚本 |

## 界面

| 页面 | 内容 |
|---|---|
| [键盘快捷键](skill://oryn-docs/reference/ui/shortcuts.md) | 应用级快捷键与输入框在两种发送键设置下的按键 |
| [斜杠命令与输入前缀](skill://oryn-docs/reference/ui/slash-commands.md) | 客户端处理的斜杠命令、别名、不可用的命令与输入前缀 |
| [设置页索引](skill://oryn-docs/reference/ui/settings.md) | 21 个设置分区与项目设置的 7 个分组 |

## 其它

| 页面 | 内容 |
|---|---|
| [环境变量](skill://oryn-docs/reference/env-vars.md) | `oryn` 与 `orbd` 读取的环境变量，以及环境内与应用进程里可以读到的变量 |
| [术语表](skill://oryn-docs/reference/glossary.md) | 本站术语的一句话定义与令牌、标识的前缀 |
| [API 使用约定](skill://oryn-docs/reference/api-guide.md) | REST 与 WebSocket 的地址、鉴权、数据格式与路径编码 |
| [API 端点](https://docs.oryn.best/reference/api/) | 由 OpenAPI 规格生成的全部端点 |
| [隐私政策](skill://oryn-docs/privacy/index.md)（[English](skill://oryn-docs/privacy/en.md)） | Oryn App、服务端软件与官方推送网关如何处理你的数据 |

本站源码与问题反馈在 [Lynricsy/OrynDocSite](https://github.com/Lynricsy/OrynDocSite)；页面内容对照的 Oryn 版本见页脚。
