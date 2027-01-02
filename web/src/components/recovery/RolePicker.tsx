/**
 * 「换谁接着做」：能马上用的在上面，点了就换成它开工；现在用的、和它同一份额度的放在下面，变淡点不了。
 * 列表读站点设置，不问 agent：等额度时环境多半已经停了。电脑上是菜单，手机上是浮着的面板。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { isPhone } from "../../lib/landscape";
import { modelShortName } from "../../lib/model-picker";
import type { Recovery } from "../../lib/recovery";
import { useIndex } from "../../state/stores";
import { type RoleOption, useRoleOptions } from "../composer/RoleCapsule";
import { useModelQuota } from "../stats/quota/ReadoutFace";
import {
	ActionPanel,
	ActionSheet,
	type PanelAction,
	type PanelGroup,
} from "../ui/ActionPanel";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Menu } from "../ui/primitives";
import { blockedText } from "./view";

/** 这个角色的模型和停下的那个是不是同一份额度（同一个登录、同一个余额）。只限某些模型的窗口不连累别的模型。 */
export function sharesLimit(
	r: Pick<Recovery, "provider" | "model" | "window">,
	model: { provider: string; id: string },
): boolean {
	if (model.provider !== r.provider) return false;
	return !r.window?.scope || model.id === r.model;
}

export interface RoleGroups {
	free: RoleOption[];
	blocked: RoleOption[];
}

export function groupRoles(
	roles: readonly RoleOption[],
	r: Recovery,
	current: string | undefined,
	out: (model: { provider: string; id: string }) => boolean,
	shared: boolean,
): RoleGroups {
	const free: RoleOption[] = [];
	const blocked: RoleOption[] = [];
	for (const role of roles) {
		// 只是另一个角色的别名、平时也不轮换到的：不列
		if (role.alias || (!role.inCycle && role.role !== current)) continue;
		const { model } = role;
		if (
			role.role !== current &&
			model &&
			!(shared && sharesLimit(r, model)) &&
			!out(model)
		)
			free.push(role);
		else blocked.push(role);
	}
	// 现在用的排在点不了的那一组最前面
	blocked.sort(
		(a, b) => Number(b.role === current) - Number(a.role === current),
	);
	return { free, blocked };
}

function Panel({
	recovery,
	current,
	pick,
	close,
	menu,
}: {
	recovery: Recovery;
	current: string | undefined;
	pick: (role: string, name: string) => void;
	close: () => void;
	menu: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const roles = useRoleOptions();
	const { of } = useModelQuota();
	const why = blockedText(recovery, t);
	const { free, blocked } = groupRoles(
		roles,
		recovery,
		current,
		(m) => {
			const r = of(m.provider, m.id).readout;
			return (
				r?.kind === "expired" ||
				((r?.kind === "window" || r?.kind === "accounts") && r.level === "out")
			);
		},
		why !== undefined,
	);
	const row = (r: RoleOption, disabled: boolean): PanelAction => ({
		key: r.role,
		leading: (
			<span aria-hidden className="rc-pic">
				<IdentityAvatar
					identity={r.identity}
					of={r.of}
					glyph={r.glyph}
					size={menu ? 26 : 30}
					shape="circle"
				/>
			</span>
		),
		label: r.name,
		value: !r.model
			? t("roles.unconfigured")
			: r.role === current
				? t("recovery.current")
				: modelShortName(r.model),
		disabled,
		onSelect: () => pick(r.role, r.name),
	});
	const groups: PanelGroup[] = [
		free.map((r) => row(r, false)),
		{ label: why, items: blocked.map((r) => row(r, true)) },
	];
	return (
		<ActionPanel
			menu={menu}
			testId="recovery-role"
			close={close}
			groups={groups}
			lead={
				menu && (
					<h3 className="px-2.5 pt-2 pb-1.5 font-semibold text-fg text-sm">
						{t("recovery.pickRole")}
					</h3>
				)
			}
		/>
	);
}

/** 情况变了（到点接上、登录失效），开着的列表收掉：里面的话已经不对。 */
function CloseOn({ when, close }: { when: string; close: () => void }) {
	const first = useRef(when);
	const run = useRef(close);
	run.current = close;
	useEffect(() => {
		if (when !== first.current) run.current();
	}, [when]);
	return null;
}

export function RolePicker({
	threadId,
	recovery,
	situation,
	pick,
	ready,
	trigger,
}: {
	threadId: string;
	recovery: Recovery;
	/** 卡现在处在哪种情况；变了就收起 */
	situation: string;
	pick: (role: string, name: string) => void;
	/** 按钮刚换上来的一小会儿不接点击 */
	ready: () => boolean;
	trigger: (props: {
		onClick: () => void;
		"aria-expanded": boolean;
		"aria-haspopup": "menu" | "dialog";
	}) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const current = useIndex((s) => {
		const thread = s.threads[threadId];
		return thread?.modelRoleAlias ?? thread?.modelRole;
	});
	const [sheet, setSheet] = useState(false);
	const body = (close: () => void, menu: boolean) => (
		<>
			<CloseOn when={situation} close={close} />
			<Panel
				recovery={recovery}
				current={current}
				pick={pick}
				close={close}
				menu={menu}
			/>
		</>
	);
	return (
		<>
			<Menu
				panel={(close) => body(close, true)}
				trigger={(p) =>
					trigger(
						isPhone()
							? {
									"aria-expanded": sheet,
									"aria-haspopup": "dialog",
									onClick: () => ready() && setSheet(true),
								}
							: { ...p, onClick: () => ready() && p.onClick() },
					)
				}
			/>
			<ActionSheet
				open={sheet}
				onClose={() => setSheet(false)}
				title={t("recovery.pickRole")}
				testId="recovery-role-sheet"
			>
				{body(() => setSheet(false), false)}
			</ActionSheet>
		</>
	);
}
