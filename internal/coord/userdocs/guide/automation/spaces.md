# Space：并行协调多条线程

为一个阶段目标建 Space，让协调者拆解目标、并发派出工作线程，并在需要你决策时汇总提醒。

在线版（带截图）：https://docs.oryn.best/guide/automation/spaces/

> **需要先启用**：本页的功能依赖下列组件，需由管理员先启用：[协调宿主](skill://oryn-docs/admin/components/coordinator.md)。

Space 由三部分组成：一个目标、一条与协调者对话的协调聊天，以及关联的项目。协调者负责拆解阶段目标、并发创建与检视工作线程，需要人工决策时汇总提醒你。适合一个目标要拆成几条线程并行推进的场合，例如一次发布前的多项收尾工作。

［截图：Space 的协调聊天：协调者调用 list_threads 与 read_thread 汇报三条工作线程的进展；右栏列出近 30 天的交付统计、定时、需要你与进行中的线程］

## 新建 Space

在侧栏「空间」分组标题行点「新建空间」，填写：

| 字段 | 作用 |
|---|---|
| 「名称」 | Space 的名称，不能与已有的 Space 重名 |
| 「目标」 | 协调者据此规划工作；之后随时可改 |
| 「默认项目」 | 空间里新建的线程默认用这个项目 |

新建 Space 会同时建出它的协调聊天线程。在协调聊天里说明要做的事，协调者开始派线程。

等价命令：

```bash
# 打印 Space id
oryn space create <名称> --goal "<一句话目标>" --project <项目名称或 id>
# 列出 Space（--archived 含已归档）
oryn space ls
# 显示一个 Space
oryn space show <名称或 id>
```

已有的线程可以用「加入线程」加进 Space；线程的操作菜单里有「移出空间」。

## 让协调者派出工作线程

协调者派出的是独立的工作线程，不是嵌套的子 Agent。每条工作线程用什么配置启动，由协调者按下面的规则决定：

- **角色（role）**：未指定角色与模型时，落到 `default`。也可以指定一个可用的子 Agent 角色，包括内置子 Agent 与 `agents/*.md` 里定义的子 Agent；轮换顺序（`cycleOrder`）里的角色和被禁用的子 Agent 不能用。指定后，工作线程以该子 Agent 的提示词、工具白名单与默认模型 / 思考档位启动。
- **模型**：可以显式覆盖 `model`。协调者用 `list_models` 查询可用模型。
- **思考档位**：可以显式覆盖 `thinkingLevel`。

要让某条工作线程用特定的模型或思考档位，在协调聊天里向协调者说明。子 Agent 的启停与模型覆盖在[子 Agent](skill://oryn-docs/guide/agent/subagents.md) 页配置。

## 回答协调者的提问

协调者需要你拿主意时，会在协调聊天的输入框上方挂一张提问卡：单选、多选或填空，可能标出它推荐的一项。它不会停下来等，线程回报照常处理。

- 选好选项、或写下自己的回答，点「回答」。不想回答就点「不用答了」。每张卡只结一次，所有打开的页面同步更新。
- 在输入框里打字不会结掉卡片，即使只有一张。协调者会读到你说的话；如果问题因此不用再问，它会自己撤回那张卡。
- 回答只针对这一个问题，不等于批准别的操作。
- 卡片 7 天后过期，归档 Space 的聊天也会关掉它，两种情况都不会替你选。同时最多挂 5 张。

侧栏的 Space 一行显示待答数，收件箱里也有「Space 协调者的提问」一节。

## 了解协调者的限制

协调者跑在控制面宿主的严格沙箱里：独立系统账号、Landlock LSM、seccomp-bpf 与 Linux 命名空间，沙箱里唯一能连的是回环上通往控制面的出站代理端口。由此带来以下限制：

- 不能打开协调宿主上的文件。你附在消息里的文本与图片（PNG、JPEG、GIF、WebP）它能直接读；PDF、Office 等其它格式和很大的文件，它会转交给工作线程处理。
- 内置工具只有 `todo`，记协调者眼前几步，操作显示在对话里；还有未完成项时它也会停下来等线程回报。
- 能看工作线程的产出（改动、目录、文本文件），但只读，且只限线程的工作目录与关联仓库；认得出的密钥会遮住。线程的执行环境已冻结或停机时会被唤醒，每个 Space 每小时最多 30 次。用旧版镜像建的执行环境看不了单个文件的 diff（提示 `orbd_outdated`），改动列表和读文件不受影响；控制面与执行环境的镜像都升级后，新开的线程没有这个限制。
- 不能联网，没有 MCP。
- 不能读写或操控 Runner 线程。

沙箱的细节见[协调沙箱与不可信输入](skill://oryn-docs/security/sandbox-untrusted.md)。

## 删除 Space

在 Space 的操作菜单里选「删除空间」。协调聊天一并删除，其中的工作线程保留并移出空间。

等价命令：

```bash
oryn space rm <名称或 id>
```

不想删除时，可以「归档空间」。

## 相关

- [定时任务](skill://oryn-docs/guide/automation/schedules.md)：`oryn schedule add --space` 让每次运行建出的线程加入指定 Space。
- [认识全局助手](skill://oryn-docs/guide/assistant/overview.md)
- [协调宿主：启用全局助手与 Space](skill://oryn-docs/admin/components/coordinator.md)
- [`oryn space` 命令参考](skill://oryn-docs/reference/cli/space.md)
