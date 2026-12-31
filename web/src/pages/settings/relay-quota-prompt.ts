/** 「让 agent 加上」复制的提示词：给反代写一个约定接口。字段说明与 docs/relay-quota.md 一致。 */
const zh = `给我的反代加一个只读接口，让 Oryn 能看到订阅还剩多少额度。

先看清这个反代怎么存账号、怎么知道每个账号的用量和重置时间（上游响应头，或它已经在查的用量接口），再动手。

接口：
- GET /v1/quotas，和其他 /v1 接口用同一套鉴权：Authorization: Bearer <调用密钥>。没带或不对返回 401。
- 返回 200 和 JSON：{"version": 1, "accounts": [账号]}。没有账号就返回空数组。
- 账号：name（必填，邮箱或备注），provider（哪家的订阅：claude、chatgpt、gemini、antigravity、stencil、grok、kimi、glm），plan（套餐名），seen（这份数是什么时候读到的），windows（额度窗口的数组）。
- 窗口：used（必填）。只写 used 时是已用的百分比，71.5 就是 71.5%，不是 0.715。知道上限就写 of，再用 unit 写单位：tokens、requests、usd。minutes 是一轮多少分钟（5 小时 300，一周 10080），resets_at 是重置时间（带时区的 ISO 时间，或 Unix 秒）。只算某个模型的写 model，比如 "Opus"。
- 读不到的账号照样列出来：登录过期写 "error": "login_expired"，其他原因写 "error": "unavailable"。手里有上次的数就一起给，seen 写上次的时间。
- 不知道的字段不要写，不要编数。

注意：
- 上游给的如果是「剩余」或 0–1 的比例，先换算成已用百分比。
- 结果至少缓存一分钟。这个接口被调用时，不要每次都去问上游，也不要为了查额度发模型请求。
- 只返回上面这些字段，不要带令牌、密钥或完整的账号资料。
- 不改其他接口的行为。

写完用真实账号的数据跑一遍，把返回里的每个数和上游的对一下。
最后告诉我改了哪些文件、怎么重启生效。
`;

const en = `Add a read-only endpoint to my proxy so Oryn can show how much of each subscription is used.

First find out how the proxy stores accounts and how it learns each account's usage and reset time (upstream response headers, or a usage endpoint it already calls). Then write it.

Endpoint:
- GET /v1/quotas, with the same auth as the other /v1 endpoints: Authorization: Bearer <API key>. Missing or wrong key returns 401.
- Returns 200 and JSON: {"version": 1, "accounts": [account]}. No accounts means an empty array.
- Account: name (required, an email or a note), provider (whose subscription: claude, chatgpt, gemini, antigravity, stencil, grok, kimi, glm), plan (plan name), seen (when these numbers were read), windows (array of quota windows).
- Window: used (required). On its own, used is the percentage already used: 71.5 means 71.5%, not 0.715. If the limit is known, add of, and unit for what it counts: tokens, requests, usd. minutes is the length of the window (300 for 5 hours, 10080 for a week). resets_at is the reset time (ISO with a time zone, or Unix seconds). For a limit that covers one model only, add model, such as "Opus".
- Still list accounts that can't be read: "error": "login_expired" when the login expired, "error": "unavailable" otherwise. If you have the last numbers, include them and set seen to when they were read.
- Leave out fields you don't know. Never make up numbers.

Notes:
- If upstream reports what is left, or a 0–1 ratio, convert it to the percentage used.
- Cache the result for at least a minute. Don't call upstream on every request, and never send a model request just to read a quota.
- Return only the fields above: no tokens, keys or full account records.
- Don't change how any other endpoint behaves.

When it's done, run it against real accounts and compare every number with upstream.
Then tell me which files changed and how to restart it.
`;

export const relayQuotaPrompt = (lang: string): string =>
	lang.startsWith("zh") ? zh : en;
