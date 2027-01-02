/**
 * 「有新版本」：服务升级后旧网页的提示。侧栏里留一行，点了刷新；侧栏看不见时另出一张小卡，几秒后自己收走。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { dismissBuildCard, useWebBuild } from "../../state/web-build";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import "./new-version.css";

const reload = () => window.location.reload();

export function NewVersionRow({
	phone = false,
}: {
	phone?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (!useWebBuild((s) => s.stale)) return null;
	return (
		<button
			type="button"
			className="nv-row"
			data-phone={phone ? "" : undefined}
			data-testid="new-version"
			onClick={reload}
		>
			<span aria-hidden className="nv-mark">
				<Icon name="refresh" size={phone ? 17 : 13} weight="bold" />
			</span>
			<span className="nv-text">{t("newVersion.title")}</span>
			<span className="nv-go">{t("newVersion.reload")}</span>
		</button>
	);
}

export function NewVersionCard(): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="status"
			className="glass pop-in pointer-events-auto flex items-center gap-2.5 self-end rounded-lg py-1.5 pr-1.5 pl-2.5"
		>
			<span aria-hidden className="nv-mark">
				<Icon name="refresh" size={14} weight="bold" />
			</span>
			<span className="font-medium text-fg text-sm">
				{t("newVersion.title")}
			</span>
			<Button size="sm" className="ml-2" onClick={reload}>
				{t("newVersion.reload")}
			</Button>
			<IconButton
				icon="close"
				box="xs"
				label={t("common.close")}
				onClick={dismissBuildCard}
			/>
		</div>
	);
}
