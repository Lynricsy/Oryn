/** 手机上的操作面板（打开时才挂载）：把一份菜单项按 `PanelSpec` 摆进浮起来的底座；子菜单在面板里翻页。返回键先退一页，再关面板。 */
import { type ReactNode, useState } from "react";
import { useBackClose } from "../../lib/back-guard";
import { ActionPanel, ActionSheet, type PanelAction } from "./ActionPanel";
import { Icon } from "./icons";
import { blocksOf, layoutPanel, type PanelSpec } from "./menu-panel";
import type { MenuItem } from "./primitives";

function actionOf(item: MenuItem, into: (key: string) => void): PanelAction {
	const nested = item.children !== undefined;
	return {
		key: item.key,
		icon: item.icon,
		leading: item.leading && (
			<span aria-hidden className="act-tile">
				{item.leading}
			</span>
		),
		label: item.label,
		card: item.card,
		attrs: { "data-menu-key": item.key, ...item.attrs },
		title: item.title,
		...(item.disabled &&
			(item.title ? { why: item.title } : { disabled: true })),
		...(item.danger && { danger: true }),
		...(item.on !== undefined && { on: item.on }),
		...(item.checked !== undefined && { picked: item.checked }),
		...(nested && { stay: true }),
		value:
			item.on === undefined && (item.hint || nested) ? (
				<>
					{item.hint && <span className="truncate">{item.hint}</span>}
					{nested && (
						<Icon
							name="chevronRight"
							size={14}
							className="shrink-0 text-faint"
						/>
					)}
				</>
			) : undefined,
		onSelect: nested ? () => into(item.key) : () => item.onSelect?.(),
	};
}

export function MenuSheet({
	onClose,
	items,
	spec,
	testId = "menu-sheet",
}: {
	onClose: () => void;
	items: readonly MenuItem[];
	spec: PanelSpec;
	testId?: string;
}): ReactNode {
	// 只存 key：翻进去以后这一页的内容仍跟着最新的菜单项走
	const [sub, setSub] = useState<string | null>(null);
	const page = items.find((i) => i.key === sub && i.children);
	useBackClose(() => {
		if (page) setSub(null);
		else onClose();
		return page !== undefined;
	});
	const act = (i: MenuItem) => actionOf(i, setSub);
	const { tiles, groups, tail } = layoutPanel(items, spec);
	return (
		<ActionSheet
			open
			onClose={onClose}
			title={page && typeof page.label === "string" ? page.label : spec.title}
			sub={page ? undefined : spec.sub}
			picture={spec.picture}
			page={page ? page.key : ""}
			depth={page ? 1 : 0}
			onBack={page && (() => setSub(null))}
			testId={testId}
		>
			{page ? (
				<ActionPanel
					testId={testId}
					close={onClose}
					lead={
						page.note !== undefined && (
							<div className="act-base act-note">{page.note}</div>
						)
					}
					groups={blocksOf(page.children ?? []).map((g) => ({
						label: g.label,
						items: g.items.map((i) => act(spec.row?.(page.key, i) ?? i)),
					}))}
				/>
			) : (
				<ActionPanel
					testId={testId}
					close={onClose}
					tiles={tiles.map(act)}
					groups={groups.map((g) => ({
						label: g.label,
						items: g.items.map(act),
					}))}
					tail={tail && act(tail)}
				/>
			)}
		</ActionSheet>
	);
}
