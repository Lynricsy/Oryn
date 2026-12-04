/** Bot 的显示名（M44）：侧栏、助手页页头与设置页共用。 */
import { useTranslation } from "react-i18next";
import { useBotIdentity } from "../../api/identity-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";

/** 某个 Bot 的显示名：主 Bot 没设名字时是「全局助手」，专职 Bot 没设名字时是「未命名 Bot」。 */
export function useBotName(botId: string, enabled = true): string {
	const { t } = useTranslation();
	const { name } = useBotIdentity(botId, enabled);
	if (name) return name;
	return botId === PRIMARY_BOT_ID ? t("tabBar.assistant") : t("bots.unnamed");
}
