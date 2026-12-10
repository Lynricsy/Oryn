/**
 * 发出去的占位的显示信息：发送时记下提及 URL → 输入框里的标签、一次性密钥 id → 草稿里的编号，转录与排队条认回原子
 * （`lib/user-tokens.ts`）时用。Core 的 `richText` 没带这些（发送中的气泡、排队条、Core 给不出标签的提及）时，
 * 发出后仍显示与输入框里一样的 `会话标题`、`GitHub`、`#1`，而不是 URL 里的 id。
 * 只在内存里，各按最近使用最多记 `MAX` 条。
 */
import { type TokenTable, tokenLabel } from "./composer-tokens";

const MAX = 500;
const mentions = new Map<string, string>();
const secrets = new Map<string, number>();

function put<V>(map: Map<string, V>, key: string, value: V): void {
	map.delete(key);
	map.set(key, value);
	if (map.size > MAX) {
		const oldest = map.keys().next().value;
		if (oldest !== undefined) map.delete(oldest);
	}
}

/** 记下一份发出的草稿里的提及标签与密钥编号。 */
export function rememberSentTokens(tokens: TokenTable): void {
	for (const t of tokens) {
		if (t.kind === "mention" && t.value.includes("://"))
			put(mentions, t.value, tokenLabel(t.display));
		else if (t.kind === "secret" && t.n !== undefined) put(secrets, t.id, t.n);
	}
}

/** 发出时这个提及 URL 在输入框里的标签。 */
export function sentMentionLabel(url: string): string | undefined {
	return mentions.get(url);
}

/** 发出时这个一次性密钥在草稿里的编号。 */
export function sentSecretNumber(id: string): number | undefined {
	return secrets.get(id);
}
