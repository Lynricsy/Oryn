/**
 * 「交给哪个 Bot」（M44）：定时与 GitHub 触发规则的「交给助手」选 Bot，以及列表里标出所属的专职 Bot。
 * - `useBotOptions` 只列未归档的 Bot，另加当前值（它可能已归档，标注「已归档」，免得下拉显示空白）；
 *   只有主 Bot 可选时为 null，调用方不显示选择（保持 M44 之前的样子）。
 * - `BotTag` 是列表行 meta 里的小标签（头像 + 名字），主 Bot 不显示。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useBots } from "../../api/bot-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import type { SelectOption } from "../ui/primitives";
import { useBotName } from "./bot-name";

/** 可选的 Bot（含已归档的当前值）；只有主 Bot 可选时为 null。 */
export function useBotOptions(value: string): SelectOption<string>[] | null {
	const { t } = useTranslation();
	const bots = useBots(true).data?.bots ?? [];
	const options = bots
		.filter((b) => !b.archivedAt || b.id === value)
		.map((b) => {
			const name =
				b.name ?? (b.isPrimary ? t("tabBar.assistant") : t("bots.unnamed"));
			const hint = b.archivedAt
				? t("bots.archivedBadge")
				: b.isPrimary
					? t("bots.primary")
					: b.title;
			return { value: b.id, label: name, ...(hint ? { hint } : {}) };
		});
	if (options.length <= 1 && value === PRIMARY_BOT_ID) return null;
	return options;
}

/** 列表里所属 Bot 的标签：主 Bot 不显示。 */
export function BotTag({ botId }: { botId: string | undefined }): ReactNode {
	const { t } = useTranslation();
	const id = botId ?? PRIMARY_BOT_ID;
	const name = useBotName(id, id !== PRIMARY_BOT_ID);
	if (id === PRIMARY_BOT_ID) return null;
	return (
		<span
			data-testid="bot-tag"
			title={t("bots.handedTo", { name })}
			className="inline-flex min-w-0 items-center gap-1"
		>
			<AssistantAvatar botId={id} size={14} shape="circle" />
			<span className="truncate">{name}</span>
		</span>
	);
}
