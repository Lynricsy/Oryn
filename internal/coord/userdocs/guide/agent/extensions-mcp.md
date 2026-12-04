# 扩展、工具与 MCP

管理扩展模块、hook 与自定义工具，安排会话在空闲时重启，配置 MCP 服务器，开关生成式 UI，以及 Agent 崩溃后是否自动续跑。

在线版（带截图）：https://docs.oryn.best/guide/agent/extensions-mcp/

扩展模块、hook 和自定义工具是给 Agent 加能力的代码文件，MCP 服务器把外部工具接进来。前三者在「设置 → 助手与 Agent → 扩展与工具」管理，改动下发到执行环境（orb），不作用于全局助手；和技能、规则不同，它们要重启会话才生效。

## 管理扩展模块、hook 与自定义工具

「扩展与工具」页每类一组，可以新建、编辑源码、删除和启停：

| 组 | 放在哪里 |
|---|---|
| 「扩展模块」 | `extensions/` 下的 `.ts`、`.js` 文件，或带 `index.ts`、`package.json` 的子目录 |
| 「Hook」 | `hooks/pre` 与 `hooks/post` 下的文件；文件名去掉扩展名是要拦截的工具，`*` 表示所有工具 |
| 「自定义工具」 | `tools/` 下的 `.ts`、`.js`、`.sh`、`.bash`、`.py`、`.md`、`.json` 文件，或带 `index.ts` 的子目录 |

新建时：

- 扩展模块的文件名以 `.ts` 或 `.js` 结尾，如 `my-extension.ts`。
- Hook 先选「时机」：「pre：工具调用前」或「post：工具调用后」；文件名是工具名加扩展名，如 `bash.ts`，`*.ts` 拦截所有工具。
- 自定义工具的文件名以 `.ts`、`.js`、`.sh`、`.bash`、`.py`、`.md` 或 `.json` 结尾。

不会被加载的条目在列表里标出「不会加载」。启停写入 `config.yml` 的 `disabledExtensions`。

## 让改动生效

保存后，改动数秒内下发到所有运行中的环境，但扩展、hook 与自定义工具在会话重启后才生效。页面顶部列出需要重启的会话与原因：

1. 点「重启这些会话」。
2. 页面显示「已安排重启」：各会话空闲时重启，正在跑的回合不受影响。
3. 下次你在这些线程里发消息时，会话带着原会话自动拉起。

没下发成功的环境会在下次启动或恢复时拿到最新配置。

## 配置 MCP 服务器

MCP 服务器写在 omp 配置的 `mcp.json` 里，有两层：

- 全局：全局 omp 配置的 `mcp.json`。在「设置 → 助手与 Agent → 配置文件」里编辑，或在本机改好后用 `oryn config push` 上传，见[模型与密钥](skill://oryn-docs/guide/agent/models-and-keys.md)。
- 项目：项目 Agent 配置里的 `mcp.json`，只对本项目的环境生效，见[项目级 Agent 配置](skill://oryn-docs/guide/agent/project-config.md)。不要把令牌直接写进项目的 `mcp.json`：在「密钥」里建一个环境变量模式（`env`）的密钥，然后在 `mcp.json` 里写 `${变量名}`。

MCP 的改动在会话空闲时热重载，不需要重启会话。

## 开关生成式 UI

「扩展与工具」页的「生成式 UI」组有一个开关「在对话里给出视图」，缺省开启。开着时，Agent 可以用可交互的视图（表单、按钮、图表等）回答。

- 关闭后，新启动的 Agent 不注册视图工具，系统提示里也没有视图指引；已有的视图照常显示。
- 工作线程在下次 Agent 启动时生效，全局助手的对话在静止后重启生效。
- 两个视图工具的定义与指引约 4.7k token，每个请求都带（走提示缓存）。

视图本身见[视图：对话里的交互界面](skill://oryn-docs/guide/artifacts/views.md)。

## Agent 崩溃后自动续跑

「扩展与工具」页的「崩溃恢复」组有一个开关「agent 崩溃后自动续跑」，缺省开启。回合中途 Agent 进程崩溃、自动重启后，Oryn 接着把被打断的那一轮跑完；每轮至多续跑一次。

- 崩溃时还没拿到结果的工具调用会标为「结果丢失，可能已部分执行」，续跑的 Agent 会先核对再决定是否重来。
- 不想让有副作用的工具（部署、发消息、改外部数据等）在不确定状态下重来时，把它关掉。关掉后，被打断的线程停在错误状态并说明崩溃情况，由你决定下一步。
- 项目设置的「Agent」分组可以单独覆盖：继承全局、开或关，见[项目级 Agent 配置](skill://oryn-docs/guide/agent/project-config.md)。

## 相关

- [技能、规则与指令](skill://oryn-docs/guide/agent/instructions.md)
- [项目级 Agent 配置](skill://oryn-docs/guide/agent/project-config.md)
- [助手联网、MCP 与后台研究](skill://oryn-docs/admin/components/assistant-network.md)
