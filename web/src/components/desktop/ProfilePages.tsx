/**
 * 手机「更多」面板里的 Profile：面板上的那张卡（{@link ProfileHero}），点开翻到 Profile 一页，再往里是出口。
 * 各项操作与电脑菜单同一份（`useProfileActions`）。当前用着的只在顶上那张卡里（带勾），下面只列能换过去的；
 * 选了之后留在这一页，那一行转圈，换好了它上到卡里，原来那个回到清单里。
 */
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { motionAllowed } from "../../lib/motion";
import { ActionPanel, type PanelAction } from "../ui/ActionPanel";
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

/** 换好了：卡里的内容淡入，清单里各行从原来的位置挪过去，新回来的那一行淡入。 */
function useSwap(id: string) {
	const card = useRef<HTMLButtonElement>(null);
	const seen = useRef<{ id: string; tops: Map<string, number> } | null>(null);
	useLayoutEffect(() => {
		const panel = card.current?.closest(".act");
		if (!panel || !card.current) {
			seen.current = null;
			return;
		}
		const rows = [
			...panel.querySelectorAll<HTMLElement>('[data-act="row"][data-testid]'),
		];
		const tops = new Map(
			rows.map((el) => [el.dataset.testid ?? "", el.offsetTop]),
		);
		const was = seen.current;
		seen.current = { id, tops };
		if (!was || was.id === id) return;
		// 点的那一行上到卡里去了，焦点跟过去
		if (!panel.closest("[role=dialog]")?.contains(document.activeElement))
			card.current.focus({ preventScroll: true });
		if (!motionAllowed() || typeof card.current.animate !== "function") return;
		const timing = { duration: 240, easing: "cubic-bezier(0.22, 0.9, 0.3, 1)" };
		for (const el of card.current.children)
			el.animate(
				[
					{ opacity: 0.4, transform: "translateY(6px)" },
					{ opacity: 1, transform: "none" },
				],
				timing,
			);
		for (const el of rows) {
			const from = was.tops.get(el.dataset.testid ?? "");
			if (from === undefined) el.animate([{ opacity: 0.4 }, {}], timing);
			else if (from !== el.offsetTop)
				el.animate(
					[
						{ transform: `translateY(${from - el.offsetTop}px)` },
						{ transform: "none" },
					],
					timing,
				);
		}
	});
	return card;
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
	/** 没用 Profile 时点卡片，在卡里展开一句登录态留在哪；换了 Profile 就收 */
	const [noted, setNoted] = useState(false);
	if (noted && current) setNoted(false);
	const card = useSwap(current?.id ?? "");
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
						ref={card}
						type="button"
						data-testid="desktop-sheet-current"
						aria-current="true"
						aria-expanded={current ? undefined : noted}
						className="act-hero-btn"
						title={current ? t("deskPanel.card.sitesHint") : undefined}
						onClick={() => (current ? manage?.() : setNoted(!noted))}
					>
						<span className="relative shrink-0">
							{current ? (
								<ProfileAvatar profile={listed ?? current} size={52} />
							) : (
								<NoFace size={52} />
							)}
							<span className="act-check">
								<Icon name="check" size={11} weight="bold" aria-hidden />
							</span>
						</span>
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
							{noted && (
								<span className="act-told mt-0.5 block text-muted text-xs leading-normal">
									{t("deskPanel.card.noneHint")}
								</span>
							)}
						</span>
						{manage && (
							<span className="shrink-0 text-muted text-sm">
								{t("deskPanel.card.edit")}
							</span>
						)}
						{!current && (
							<Icon
								name="info"
								size={16}
								className="shrink-0 text-faint"
								aria-hidden
							/>
						)}
					</button>
				}
				groups={[
					profileItems
						.filter((m) => !m.checked)
						.map((m) => {
							const p = list.find((x) => x.id === m.key);
							return toAction(m, {
								busy: choice.pending && picking === m.key,
								...(p
									? { leading: <ProfileAvatar profile={p} size={32} /> }
									: {}),
								picked: undefined,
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
			{dialogs}
		</>
	);
}
