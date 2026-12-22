/** 密钥条目的密文解不开时的提示：值用不了，要主人重新填写或删除。接口只给布尔标记，不带原因。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../ui/icons";

export function UnreadableNote({ show }: { show?: boolean }): ReactNode {
	const { t } = useTranslation();
	if (!show) return null;
	return (
		<span className="inline-flex items-center gap-1 text-err">
			<Icon name="alert" size={14} />
			{t("secrets.unreadable")}
		</span>
	);
}
