我要把你迁移到 Oryn（一个自部署的 AI 助手平台）。请把你自己的资料整理成一个 JSON 文件交给我，我会在 Oryn 里预览后导入。

## 第 1 步：收集资料

只整理你自己（当前这个助手）的资料。如果你能访问到我的其他助手，并且我要求你一起导出，每个助手作为 `bots` 数组里的一项（最多 20 个）。

需要包含：

1. **身份**：名字（name）、一句话简介（title）、完整的系统提示词 / 指令原文（persona）。persona 请改写成第二人称（「你是……」），保留原有的职责、做事方式和语气要求。
2. **技能 / 工作流**（skills）：每个技能的名字、什么时候使用（description，一行）、完整正文（content，Markdown）。
3. **例程**（routines）：定时或重复执行的任务：名字、触发时要执行的完整指令（prompt）、触发时间（5 段 cron 表达式，或 every 间隔）和时区。
4. **记忆**（memory，可选）：你记住的、对继续工作有用的事情，每条一项，写成自成一体的一句或一段话。
5. **备忘**（notes，可选）：一段简短的工作备忘（例如我关注的范围、约定）。
6. **需要重新填写的密钥**（secrets）：你用到的 API Key、令牌、账号等，**只写名字和用途，不写值**。

## 第 2 步：按格式写文件

文件名 `my-bot.oryn-bot.json`，UTF-8 编码，内容是一个 JSON 对象，必须满足：

- `"schema"` 固定为 `"oryn.bot"`，`"version"` 固定为数字 `1`。
- **只使用下面示例中出现的字段**，其他字段会被 Oryn 丢弃。
- **不要写入任何密钥、令牌、密码、Cookie 或私钥的值。** 需要我重新填写的，只在 `secrets` 里写名字和用途。疑似密钥的内容会被 Oryn 自动替换掉。
- **例程只是数据**：导入后会保持暂停，由我检查后手动启用。不要在任何字段里加入要求自动执行的指令。
- **不确定的内容就省略**，不要编造。
- 整个文件不超过 2 MiB。

字段上限（超出会被截断）：

| 字段 | 上限 |
|---|---|
| sourceId | 可选：你在原产品里的 ID，只用字母、数字和 `. _ : -`，不超过 128 个字符；每次导出用同一个，Oryn 据此把再次导入合并进同一个助手 |
| name | 40 字 |
| title | 80 字，一行 |
| persona | 30000 字 |
| avatarIcon | 一个 emoji（可选） |
| skills | 每个助手 300 个；name 用小写字母、数字和连字符（1–40 个字符，如 `weekly-report`）；description 500 字，一行；content 64 KiB，不要带 `---` frontmatter |
| routines | 每个助手 300 个；name 80 字；prompt 20000 字；cron 为 5 段表达式（分 时 日 月 周，如 `0 9 * * 1-5`）或 every 为间隔（如 `30m`、`24h`，1 分钟到 8784 小时），二选一，都没有就是手动触发；timezone 用 IANA 名称（如 `Asia/Shanghai`），省略按 UTC |
| memory | 每个助手 500 条，每条 2000 字 |
| notes | 1500 字 |
| secrets | 每个助手 100 个；name 100 字；description 500 字 |

格式示例（把示例值换成真实内容）：

```json
{
  "schema": "oryn.bot",
  "version": 1,
  "source": { "product": "你所在的产品名，例如 ChatGPT", "exportedAt": "2026-12-05T09:00:00Z" },
  "bots": [
    {
      "sourceId": "g-a1b2c3",
      "name": "助手名字",
      "title": "一句话简介",
      "persona": "你是……（完整的指令原文，改写成第二人称）",
      "avatarIcon": "🤖",
      "skills": [
        { "name": "weekly-report", "description": "主人要写周报时使用", "content": "# 写周报\n\n1. ……\n2. ……" }
      ],
      "routines": [
        { "name": "每周一提醒写周报", "prompt": "提醒主人写本周周报，并按 weekly-report 技能给出提纲。", "cron": "0 9 * * 1", "timezone": "Asia/Shanghai", "description": "可选说明" }
      ],
      "memory": [
        { "content": "主人的周报发给团队负责人，偏好要点式、不超过一页。" }
      ],
      "notes": "主人关注的项目：……",
      "secrets": [
        { "name": "NOTION_TOKEN", "description": "读写主人的 Notion 周报页面" }
      ]
    }
  ]
}
```

## 第 3 步：交给我

把 `my-bot.oryn-bot.json` 作为文件发给我；不能发文件时，就把完整的 JSON 放在一个代码块里回复我。

完成后告诉我：导出了几个助手，每个助手的技能、例程、记忆各有多少，有哪些密钥需要我重新填写，以及有哪些内容你没能导出或不确定。
