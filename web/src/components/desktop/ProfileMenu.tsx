/**
 * Desktop 工具条最左的 Profile 菜单（M8 4.3、M36）与「为 orb 选用 Profile」的流程钩子。
 * 触发钮是当前 Profile 的头像与名字。菜单顶部是头部卡片：有 Profile 时为头像、名字、「已登录约 N 个站点」（未知不显示）与「管理」
 * （打开 `ProfileManageDialog`）；没有时说明不使用 Profile 意味着什么。卡片下方一行是桌面 Chromium 的当前出口（还没生效时标「生效中」，
 * 出错时红点加原因）。
 * 菜单项：各 Profile（带小头像，当前的打勾；被别的 orb 持有的带「使用中」）、不使用 Profile、新建 Profile…
 * （`ProfileCreateDialog`，建好后对本 orb 发起切换）、出口（子菜单单选：跟随 Profile / 直连 / 各代理，另有「管理代理…」；
 * orb 镜像不支持时整项置灰）、立即保存（仅独占持有时）、管理 Profile…（设置页）。
 * 切换前用应用内确认（`confirmAction`）提示「当前浏览器会被关闭」。被占用（列表里有持有者，或 PUT 回 409 `profile_in_use`）时弹冲突对话框，
 * 由用户在「只读使用」与「接管」之间选择后重发。切换出口不关浏览器、不确认，成功后提示进行中的连接已断开。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ApiError, type Schemas } from "../../api/client";
import {
	useBrowserProfiles,
	useBrowserProxies,
	useSetOrbDesktopProfile,
	useSetOrbDesktopProxy,
} from "../../api/queries";
import { confirmAction } from "../../lib/confirm";
import { showToast } from "../../state/toasts";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, describeError, Menu, type MenuItem } from "../ui/primitives";
import { ProfileAvatar } from "./ProfileAvatar";
import {
	type ConflictChoice,
	ProfileConflictDialog,
} from "./ProfileConflictDialog";
import { ProfileCreateDialog } from "./ProfileCreateDialog";
import { ProfileManageDialog } from "./ProfileManageDialog";
import {
	type OrbDesktopProfile,
	type ProfileConflict,
	profileConflictOf,
} from "./profile-status";

type Mode = Schemas["BrowserProfileMode"];
type Profile = Schemas["BrowserProfile"];
type Egress = Schemas["OrbDesktopProxy"];

const EGRESS_ERRORS = [
	"proxy_unreachable",
	"proxy_auth_failed",
	"proxy_refused",
	"proxy_missing",
	"tunnel_limit",
	"link_down",
] as const;

/** 出口错误的文案：已知错误码走 i18n，其余用 orbd 上报的说明。 */
function egressErrorText(e: Schemas["OrbDesktopProxyError"], t: TFunction) {
	const known = EGRESS_ERRORS.find((c) => c === e.code);
	return known ? t(`deskPanel.egress.errors.${known}`) : e.message || e.code;
}

/** 当前有效出口的名字：代理名，或「直连」；代理已被删掉时（失败关闭）给「代理已不存在」。 */
function egressName(p: Egress, t: TFunction): string {
	if (p.effective.mode !== "proxy") return t("deskPanel.egress.direct");
	return p.effective.proxyName ?? t("deskPanel.egress.missing");
}

/** 头部卡片下的出口行：不支持 / 当前出口（来源、是否已生效）/ 最近的错误。 */
function EgressLine({ proxy }: { proxy: Egress }): ReactNode {
	const { t } = useTranslation();
	if (!proxy.supported)
		return (
			<p
				data-testid="egress-status"
				className="flex items-start gap-1.5 px-2 pb-1.5 text-faint text-xs leading-normal"
			>
				<Icon name="globe" size={12} className="mt-[3px] shrink-0" />
				{/* 菜单宽度按内容（w-max）定、上限 max-w-72：文字包一层 min-w-0 才会在上限处折行 */}
				<span className="min-w-0">{t("deskPanel.egress.unsupported")}</span>
			</p>
		);
	return (
		<div
			data-testid="egress-status"
			className="flex flex-col gap-0.5 px-2 pb-1.5 text-xs leading-normal"
		>
			<span className="flex min-w-0 items-center gap-1.5 text-muted">
				<Icon name="globe" size={12} className="shrink-0" />
				<span className="truncate">
					{t(`deskPanel.egress.current.${proxy.effective.source}`, {
						name: egressName(proxy, t),
					})}
				</span>
				{!proxy.applied && (
					<span className="shrink-0 text-faint">
						{t("deskPanel.egress.applying")}
					</span>
				)}
			</span>
			{proxy.error && (
				<span
					role="alert"
					className="flex min-w-0 items-start gap-1.5 text-err"
				>
					<span
						aria-hidden
						className="mt-[5px] h-1.5 w-1.5 shrink-0 rounded-full bg-err"
					/>
					<span className="min-w-0">
						{t("deskPanel.egress.failed", {
							reason: egressErrorText(proxy.error, t),
						})}
					</span>
				</span>
			)}
		</div>
	);
}

/** `useOrbProfileChoice` 的返回值。 */
export interface OrbProfileChoice {
	/** 发 PUT（`profileId` 空串 = 解除）；409 `profile_in_use` 时打开冲突对话框 */
	apply(profileId: string, mode?: Mode): Promise<void>;
	/** 已知持有者时直接打开冲突对话框 */
	open(conflict: ProfileConflict): void;
	/** 冲突对话框（调用方渲染） */
	dialog: ReactNode;
	/** 非冲突的失败 */
	error: unknown;
	clearError(): void;
	pending: boolean;
}

/**
 * 为 orb 选用 Profile：`apply(id, mode?)` 发 PUT，409 `profile_in_use` 时打开冲突对话框；`open(c)` 直接打开对话框
 * （已知持有者时）。`dialog` 由调用方渲染；`error` 是非冲突的失败。
 * `readonlyProfileId`：这台 orb 正以只读方式使用的 Profile。只有冲突目标正是它（想恢复写回）时不再给「只读使用」；
 * 换到另一个被占用的 Profile 时照常给两个选项。`screen`（M45）：作用于这台 orb 的哪块屏，缺省 main。
 */
export function useOrbProfileChoice(
	orbId: string,
	readonlyProfileId?: string,
	screen?: string,
): OrbProfileChoice {
	const set = useSetOrbDesktopProfile(orbId, screen);
	const [conflict, setConflict] = useState<ProfileConflict | null>(null);
	const [busy, setBusy] = useState<ConflictChoice | null>(null);
	const [dialogError, setDialogError] = useState<unknown>(null);
	const [error, setError] = useState<unknown>(null);
	const open = (c: ProfileConflict) => {
		setDialogError(null);
		setConflict(c);
	};
	const apply = async (profileId: string, mode?: Mode) => {
		setError(null);
		try {
			await set.mutateAsync({
				profileId,
				...(mode ? { profileMode: mode } : {}),
			});
		} catch (e) {
			const c = profileConflictOf(e);
			if (c) open(c);
			else setError(e);
		}
	};
	const choose = async (choice: ConflictChoice) => {
		if (!conflict) return;
		setBusy(choice);
		setDialogError(null);
		try {
			await set.mutateAsync({
				profileId: conflict.profileId,
				profileMode: choice,
			});
			setConflict(null);
		} catch (e) {
			setDialogError(e);
		} finally {
			setBusy(null);
		}
	};
	const dialog = (
		<ProfileConflictDialog
			conflict={conflict}
			busy={busy}
			error={dialogError}
			allowReadonly={conflict?.profileId !== readonlyProfileId}
			onChoose={(c) => void choose(c)}
			onClose={() => {
				if (!busy) setConflict(null);
			}}
		/>
	);
	return {
		apply,
		open,
		dialog,
		error,
		clearError: () => setError(null),
		pending: set.isPending,
	};
}

/** 菜单头部卡片：有 Profile 时头像、名字、站点数与「管理」；没有时一句说明。 */
function ProfileCard({
	current,
	profile,
	onManage,
}: {
	current: OrbDesktopProfile | undefined;
	/** 列表里的当前 Profile（带头像色与站点数）；列表还没到时缺省 */
	profile: Profile | undefined;
	onManage: () => void;
}): ReactNode {
	const { t } = useTranslation();
	if (!current)
		return (
			<div
				data-testid="profile-card"
				className="flex items-start gap-2.5 px-2 py-2"
			>
				<span
					aria-hidden
					className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-inset text-muted"
				>
					<Icon name="minusCircle" size={16} />
				</span>
				<div className="flex min-w-0 flex-col gap-0.5">
					<span className="font-medium text-fg text-sm">
						{t("deskPanel.menu.none")}
					</span>
					<span className="text-faint text-xs leading-normal">
						{t("deskPanel.card.noneHint")}
					</span>
				</div>
			</div>
		);
	const sites = profile?.siteCount;
	return (
		<div
			data-testid="profile-card"
			className="flex items-center gap-2.5 px-2 py-2"
		>
			<ProfileAvatar profile={profile ?? current} size={32} />
			<div className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="flex min-w-0 items-center gap-1.5 font-medium text-fg text-sm">
					<span className="truncate">{current.name}</span>
					{current.mode === "readonly" && (
						<Badge>{t("deskPanel.profile.readonlyShort")}</Badge>
					)}
				</span>
				{sites !== undefined && (
					<span
						data-testid="profile-card-sites"
						className="text-muted text-xs tabular-nums"
						title={t("deskPanel.card.sitesHint")}
					>
						{sites === 0
							? t("deskPanel.card.noSites")
							: t("deskPanel.card.sites", { count: sites })}
					</span>
				)}
			</div>
			{profile && (
				<Button size="sm" variant="secondary" onClick={onManage}>
					{t("deskPanel.card.manage")}
				</Button>
			)}
		</div>
	);
}

export function ProfileMenu({
	orbId,
	current,
	proxy,
	browserRunning,
	choice,
	onSave,
	saving,
	iconOnly = false,
	card = false,
}: {
	orbId: string;
	current: OrbDesktopProfile | undefined;
	/** 桌面 Chromium 的出口（`OrbDesktop.proxy`）；控制面不支持时缺省，不显示出口一项 */
	proxy: Egress | undefined;
	browserRunning: boolean;
	choice: OrbProfileChoice;
	onSave: () => void;
	saving: boolean;
	/** 触发钮只有头像，名字在悬停提示里 */
	iconOnly?: boolean;
	/** 触发钮是一整张卡（手机「更多」面板里） */
	card?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const profiles = useBrowserProfiles();
	const proxies = useBrowserProxies();
	const setProxy = useSetOrbDesktopProxy(orbId);
	const [dialog, setDialog] = useState<"create" | "manage" | null>(null);
	const list = profiles.data?.profiles ?? [];
	const listed = current ? list.find((p) => p.id === current.id) : undefined;
	// 菜单里放不下整块的失败提示：没读到清单时占一行，点它重新读取
	const retryItem = (query: typeof profiles | typeof proxies): MenuItem[] =>
		query.error && !query.data
			? [
					{
						key: "retry",
						label: t("loadState.failed"),
						hint: t("loadState.retry"),
						icon: "refresh",
						onSelect: () => void query.refetch(),
					},
				]
			: [];
	// 切换出口：不关浏览器、不确认；已选中的再选不发请求
	const pickEgress = (body: Schemas["OrbDesktopProxyPut"]) => {
		if (
			proxy?.choice === body.choice &&
			(body.choice !== "proxy" || proxy.proxyId === body.proxyId)
		)
			return;
		setProxy.mutate(body, {
			onSuccess: () => showToast({ text: t("deskPanel.egress.switched") }),
			onError: (e) =>
				showToast({
					// 502 `orbd_unreachable`：新值已入库，orb 下次连上时生效
					text:
						e instanceof ApiError && e.code === "orbd_unreachable"
							? t("deskPanel.egress.savedPending")
							: t("deskPanel.egress.switchFailed", {
									reason: describeError(e, t),
								}),
					tone: "err",
				}),
		});
	};
	// 浏览器在跑、或本地装着某个 Profile 时，切换会关闭当前浏览器：确认后再执行
	const switchTo = async (title: string, run: () => void) => {
		if (
			(browserRunning || current) &&
			!(await confirmAction({
				title,
				body: t("deskPanel.menu.switchConfirm"),
				action: t("deskPanel.menu.switchAction"),
			}))
		)
			return;
		run();
	};
	// 出口：子菜单单选。不支持的 orb 整项置灰（桌面 Chromium 实际直连）；出错时标签带红点，悬停给原因
	const egress: MenuItem | null = proxy
		? {
				key: "egress",
				icon: "globe",
				label: (
					<span className="inline-flex items-center gap-1.5">
						{t("deskPanel.egress.title")}
						{proxy.supported && proxy.error && (
							<span
								data-testid="egress-error-dot"
								aria-hidden
								className="h-1.5 w-1.5 rounded-full bg-err"
							/>
						)}
					</span>
				),
				attrs: { "data-egress": proxy.supported ? "on" : "unsupported" },
				hint: proxy.supported
					? egressName(proxy, t)
					: t("deskPanel.egress.unsupportedShort"),
				disabled: !proxy.supported || setProxy.isPending,
				title: !proxy.supported
					? t("deskPanel.egress.unsupported")
					: proxy.error
						? t("deskPanel.egress.failed", {
								reason: egressErrorText(proxy.error, t),
							})
						: undefined,
				children: [
					{
						key: "follow",
						label: t("deskPanel.egress.follow", {
							name: listed?.proxyName ?? t("deskPanel.egress.direct"),
						}),
						checked: proxy.choice === "follow",
						onSelect: () => pickEgress({ choice: "follow" }),
					},
					{
						key: "direct",
						label: t("deskPanel.egress.direct"),
						checked: proxy.choice === "direct",
						onSelect: () => pickEgress({ choice: "direct" }),
					},
					...(proxies.data?.proxies ?? []).map(
						(px): MenuItem => ({
							key: `proxy:${px.id}`,
							label: px.name,
							checked: proxy.choice === "proxy" && proxy.proxyId === px.id,
							onSelect: () => pickEgress({ choice: "proxy", proxyId: px.id }),
						}),
					),
					...retryItem(proxies),
					{
						key: "manageProxies",
						label: t("deskPanel.egress.manage"),
						icon: "settings",
						onSelect: () => navigate("/settings/web-logins"),
					},
				],
			}
		: null;
	const items: MenuItem[] = [
		...retryItem(profiles),
		...list.map((p): MenuItem => {
			const other = p.holder && p.holder.orbId !== orbId ? p.holder : null;
			return {
				key: p.id,
				label: p.name,
				leading: <ProfileAvatar profile={p} size={14} />,
				checked: current?.id === p.id,
				hint: other ? t("deskPanel.menu.inUse") : undefined,
				onSelect: () => {
					if (current?.id === p.id) return;
					void switchTo(
						t("deskPanel.menu.switchTitle", { name: p.name }),
						() => {
							if (other)
								choice.open({
									profileId: p.id,
									profileName: p.name,
									holder: other,
								});
							else void choice.apply(p.id);
						},
					);
				},
			};
		}),
		{
			key: "none",
			label: t("deskPanel.menu.none"),
			icon: "minusCircle",
			checked: !current,
			onSelect: () => {
				if (!current) return;
				void switchTo(
					t("deskPanel.menu.switchNoneTitle", { name: current.name }),
					() => void choice.apply(""),
				);
			},
		},
		{
			key: "new",
			label: t("deskPanel.menu.new"),
			icon: "plus",
			onSelect: () => setDialog("create"),
		},
		...(egress ? [egress] : []),
		...(current?.status === "attached"
			? [
					{
						key: "save",
						label: t("deskPanel.menu.save"),
						icon: "upload" as const,
						disabled: saving,
						onSelect: onSave,
					},
				]
			: []),
		{
			key: "manage",
			label: t("deskPanel.menu.manage"),
			icon: "settings",
			onSelect: () => navigate("/settings/web-logins"),
		},
	];
	const label = current?.name ?? t("deskPanel.menu.noProfile");
	return (
		<>
			<Menu
				align={card ? "right" : "left"}
				className={card ? "h-full" : "min-w-0 shrink"}
				items={items}
				header={
					<>
						<ProfileCard
							current={current}
							profile={listed}
							onManage={() => setDialog("manage")}
						/>
						{proxy && <EgressLine proxy={proxy} />}
					</>
				}
				trigger={(p) =>
					card ? (
						<button
							type="button"
							data-testid="desktop-sheet-profile"
							disabled={choice.pending}
							className="act-hero-btn disabled:opacity-50"
							{...p}
						>
							{current ? (
								<ProfileAvatar profile={listed ?? current} size={40} />
							) : (
								<span className="grid size-10 shrink-0 place-items-center rounded-full bg-[var(--act-tile)] text-muted">
									<Icon name="browser" size={20} aria-hidden />
								</span>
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
									<span className="truncate">{label}</span>
									{current?.mode === "readonly" && (
										<Badge>{t("deskPanel.profile.readonlyShort")}</Badge>
									)}
								</span>
							</span>
							<span className="grid size-7 shrink-0 place-items-center rounded-full bg-[var(--act-tile)] text-muted">
								<Icon name="chevronDown" size={13} aria-hidden />
							</span>
						</button>
					) : (
						<button
							type="button"
							data-testid="desktop-profile-menu"
							aria-label={t("deskPanel.menu.label", { name: label })}
							title={t("deskPanel.menu.label", { name: label })}
							disabled={choice.pending}
							className={`inline-flex h-7 min-w-0 max-w-full items-center rounded-md text-xs ${iconOnly ? "relative w-7 shrink-0 justify-center" : "gap-1.5 px-2"} transition-colors duration-150 hover:bg-hover hover:text-fg disabled:opacity-50 ${p["aria-expanded"] ? "bg-active text-fg" : "text-muted"}`}
							{...p}
						>
							{current ? (
								<ProfileAvatar profile={listed ?? current} size={16} />
							) : (
								<Icon name="browser" size={14} className="shrink-0" />
							)}
							{!iconOnly && <span className="min-w-0 truncate">{label}</span>}
							{proxy?.supported && proxy.error && (
								<span
									data-testid="desktop-egress-error"
									title={t("deskPanel.egress.failed", {
										reason: egressErrorText(proxy.error, t),
									})}
									className={`h-1.5 w-1.5 shrink-0 rounded-full bg-err ${iconOnly ? "absolute top-1 right-1" : ""}`}
								/>
							)}
							{current?.mode === "readonly" && !iconOnly && (
								<Badge>{t("deskPanel.profile.readonlyShort")}</Badge>
							)}
							{!iconOnly && (
								<Icon
									name="chevronDown"
									size={11}
									className="shrink-0 text-faint"
								/>
							)}
						</button>
					)
				}
			/>
			{dialog === "create" && (
				<ProfileCreateDialog
					onClose={() => setDialog(null)}
					// 新建的 Profile 没人持有：照常走切换确认后直接选用
					onCreated={(p) =>
						void switchTo(
							t("deskPanel.menu.switchTitle", { name: p.name }),
							() => void choice.apply(p.id),
						)
					}
				/>
			)}
			{dialog === "manage" && listed && (
				<ProfileManageDialog profile={listed} onClose={() => setDialog(null)} />
			)}
		</>
	);
}
