/** 首次使用的指引：缺机器、缺模型时各说一句并给出去处；接好了就不再出现。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useNeedsMachine, useNeedsModel } from "../api/setup-needs";
import { Icon, type IconName } from "./ui/icons";

export const MACHINE_SETTINGS = "/settings/compute";
export const MODEL_SETTINGS = "/settings/provider-logins";

const GO =
	"inline-flex h-8 shrink-0 items-center rounded-md border border-border bg-panel px-3 font-medium text-fg text-sm shadow-xs transition-colors hover:bg-hover pointer-coarse:h-10";

function Step({
	icon,
	title,
	body,
	to,
	action,
}: {
	icon: IconName;
	title: string;
	body: string;
	to: string;
	action: string;
}): ReactNode {
	return (
		<li className="flex items-center gap-3 px-4 py-3">
			<Icon name={icon} size={18} aria-hidden className="shrink-0 text-muted" />
			<div className="min-w-0 flex-1">
				<p className="font-medium text-fg text-sm">{title}</p>
				<p className="text-pretty text-muted text-xs leading-5">{body}</p>
			</div>
			<Link to={to} className={GO}>
				{action}
			</Link>
		</li>
	);
}

/** 首页输入框下方：还差的步骤，先机器后模型。 */
export function SetupGuide(): ReactNode {
	const { t } = useTranslation();
	const machine = useNeedsMachine();
	const model = useNeedsModel();
	if (!machine && !model) return null;
	return (
		<section
			aria-label={t("setup.title")}
			className="mt-3 rounded-2xl border border-border bg-panel shadow-xs"
		>
			<h2 className="px-4 pt-3 font-medium text-muted text-xs">
				{t("setup.title")}
			</h2>
			<ol className="divide-y divide-border">
				{machine && (
					<Step
						icon="box"
						title={t("setup.machineTitle")}
						body={t("setup.machineBody")}
						to={MACHINE_SETTINGS}
						action={t("setup.machineAction")}
					/>
				)}
				{model && (
					<Step
						icon="cpu"
						title={t("setup.modelTitle")}
						body={t("setup.modelBody")}
						to={MODEL_SETTINGS}
						action={t("setup.modelAction")}
					/>
				)}
			</ol>
		</section>
	);
}

/** 对话输入框上方：没有模型时发不出去。 */
export function NoModelBar(): ReactNode {
	const { t } = useTranslation();
	if (!useNeedsModel()) return null;
	return (
		<p
			role="status"
			data-testid="composer-no-model"
			className="flex items-center gap-1.5 px-5 pt-3 text-muted text-xs"
		>
			<Icon name="cpu" size={13} aria-hidden className="shrink-0" />
			<span className="min-w-0 flex-1">{t("setup.noModel")}</span>
			<Link
				to={MODEL_SETTINGS}
				className="shrink-0 font-medium text-accent-ink underline-offset-2 hover:underline"
			>
				{t("setup.modelAction")}
			</Link>
		</p>
	);
}
