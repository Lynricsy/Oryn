/**
 * 手机「更多」面板里的 Profile：面板上的那张卡（{@link ProfileHero}），点开翻到 Profile 一页，再往里是出口。
 * 各项操作与电脑菜单同一份（`useProfileActions`）；选了之后留在这一页，那一行转圈，换好了勾移过去。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { ActionPanel, type PanelAction, useHint } from "../ui/ActionPanel";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import type { MenuItem } from "../ui/primitives";
import { ProfileAvatar } from "./ProfileAvatar";
import {
	egressErrorText,
	type ProfileMenuProps,
	useProfileActions,
} from "./ProfileMenu";

const toAction = (
	m: MenuItem,
	over: Partial<PanelAction> = {},
): PanelAction => ({
	key: m.key,
	icon: m.icon,
	label: m.label,
	title: m.title,
	disabled: m.disabled ?? false,
	stay: true,
	...(m.checked === undefined ? {} : { picked: m.checked }),
	...(m.onSelect ? { onSelect: m.onSelect } : {}),
	...(m.hint ? { value: m.hint } : {}),
	...over,
});

const NoFace = ({ size }: { size: number }) => (
	<span
		className="grid shrink-0 place-items-center rounded-full bg-[var(--act-tile)] text-muted"
		style={{ width: size, height: size }}
	>
		<Icon name="browser" size={size / 2} aria-hidden />
	</span>
);

/** 面板第一页上「当前用着哪个」的卡 */
export function ProfileHero({
	current,
	listed,
	proxy,
	busy,
	onOpen,
}: {
	current: ProfileMenuProps["current"];
	/** 清单里的当前 Profile（带头像色）；清单还没到时缺省 */
	listed: Schemas["BrowserProfile"] | undefined;
	proxy: ProfileMenuProps["proxy"];
	busy: boolean;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			data-testid="desktop-sheet-profile"
			disabled={busy}
			className="act-hero-btn disabled:opacity-50"
			onClick={onOpen}
		>
			{current ? (
				<ProfileAvatar profile={listed ?? current} size={40} />
			) : (
				<NoFace size={40} />
			)}
			<span className="min-w-0 flex-1">
				<span className="flex min-w-0 items-center gap-1.5 text-muted text-xs">
					{t("deskPanel.profile.title")}
					{proxy?.supported && proxy.error && (
						<span
							data-testid="desktop-egress-error"
							title={t("deskPanel.egress.failed", {
								reason: egressErrorText(proxy.error, t),
							})}
							className="h-1.5 w-1.5 shrink-0 rounded-full bg-err"
						/>
					)}
				</span>
				<span className="flex min-w-0 items-center gap-1.5 font-semibold text-fg text-sm">
					<span className="truncate">
						{current?.name ?? t("deskPanel.menu.noProfile")}
					</span>
					{current?.mode === "readonly" && (
						<Badge>{t("deskPanel.profile.readonlyShort")}</Badge>
					)}
				</span>
			</span>
			<Icon
				name="chevronRight"
				size={14}
				className="shrink-0 text-faint"
				aria-hidden
			/>
		</button>
	);
}

/** 翻开的一页：Profile 清单与操作，或出口 */
export function ProfilePage({
	page,
	onEgress,
	close,
	...props
}: ProfileMenuProps & {
	page: "profile" | "egress";
	onEgress: () => void;
	/** 关掉整个面板 */
	close: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { current, proxy, choice } = props;
	const { list, listed, profileItems, opItems, manage, dialogs } =
		useProfileActions(props);
	const [picking, setPicking] = useState("");
	const [hint, showHint] = useHint();
	const base = { testId: "desktop-sheet", close };
	const egress = opItems.find((m) => m.key === "egress");
	if (page === "egress") {
		const rows = egress?.children ?? [];
		return (
			<ActionPanel
				{...base}
				lead={
					proxy?.error && (
						<p
							role="alert"
							className="act-base px-4 py-3 text-err text-sm leading-normal"
						>
							{t("deskPanel.egress.failed", {
								reason: egressErrorText(proxy.error, t),
							})}
						</p>
					)
				}
				groups={[
					rows
						.filter((m) => m.key !== "manageProxies")
						.map((m) =>
							toAction(m, m.key === "retry" ? {} : { icon: "globe" }),
						),
					rows
						.filter((m) => m.key === "manageProxies")
						.map((m) => toAction(m, { stay: false })),
				]}
			/>
		);
	}
	const sites = listed?.siteCount;
	return (
		<>
			<ActionPanel
				{...base}
				hero={
					<button
						type="button"
						data-testid="desktop-sheet-current"
						className="act-hero-btn"
						title={
							current
								? t("deskPanel.card.sitesHint")
								: t("deskPanel.card.noneHint")
						}
						onClick={(e) => {
							if (!current)
								showHint(e.currentTarget, t("deskPanel.card.noneHint"));
							else manage?.();
						}}
					>
						{current ? (
							<ProfileAvatar profile={listed ?? current} size={52} />
						) : (
							<NoFace size={52} />
						)}
						<span className="min-w-0 flex-1">
							<span className="flex min-w-0 items-center gap-1.5 font-semibold text-base text-fg">
								<span className="truncate">
									{current?.name ?? t("deskPanel.menu.none")}
								</span>
								{current?.mode === "readonly" && (
									<Badge>{t("deskPanel.profile.readonlyShort")}</Badge>
								)}
							</span>
							{sites !== undefined && (
								<span className="mt-0.5 block text-muted text-xs tabular-nums">
									{sites === 0
										? t("deskPanel.card.noSites")
										: t("deskPanel.card.sites", { count: sites })}
								</span>
							)}
						</span>
						{manage && (
							<span className="shrink-0 text-muted text-sm">
								{t("deskPanel.card.manage")}
							</span>
						)}
					</button>
				}
				groups={[
					profileItems.map((m) => {
						const p = list.find((x) => x.id === m.key);
						return toAction(m, {
							busy: choice.pending && picking === m.key,
							...(p
								? { leading: <ProfileAvatar profile={p} size={32} /> }
								: {}),
							...(m.key === "none"
								? { title: t("deskPanel.card.noneHint") }
								: {}),
							onSelect: () => {
								setPicking(m.key);
								m.onSelect?.();
							},
						});
					}),
					opItems.map((m) =>
						toAction(
							m,
							m === egress
								? {
										onSelect: onEgress,
										...(m.disabled
											? {}
											: {
													value: (
														<>
															<span className="truncate">{m.hint}</span>
															<Icon
																name="chevronRight"
																size={13}
																className="shrink-0"
															/>
														</>
													),
												}),
									}
								: // 保存的结果写在画面旁边，管理去设置页：都先收起面板
									{ stay: m.key === "new" },
						),
					),
				]}
			/>
			{hint}
			{dialogs}
		</>
	);
}
