/** Bot 的显示名（M44）：侧栏、助手页页头与设置页共用。 */
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { useBotIdentity } from "../../api/identity-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";

/** 没设名字时的显示名：主 Bot 是「全局助手」，专职 Bot 是「未命名 Bot」。 */
function fallbackName(botId: string, t: TFunction): string {
	return botId === PRIMARY_BOT_ID ? t("tabBar.assistant") : t("bots.unnamed");
}

/** 某个 Bot 的显示名：主 Bot 没设名字时是「全局助手」，专职 Bot 没设名字时是「未命名 Bot」。 */
export function useBotName(botId: string, enabled = true): string {
	const { t } = useTranslation();
	const { name } = useBotIdentity(botId, enabled);
	return name || fallbackName(botId, t);
}

/** Bot 列表里一项的显示名（回退同 `useBotName`）。 */
export function botLabel(
	bot: Pick<Schemas["Bot"], "id" | "name">,
	t: TFunction,
): string {
	return bot.name || fallbackName(bot.id, t);
}
