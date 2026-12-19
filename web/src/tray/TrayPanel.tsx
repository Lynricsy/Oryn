/**
 * 托盘面板（Windows / macOS 右键托盘图标）：连接状态、提问入口、待你处理 / 未读 / 进行中（都空时是最近）、底部操作。
 * 状态来自壳（`tray/bridge.ts`）；bridge < 19 的页面没给分组时用 `items` 拼出待处理与未读两组。
 * 面板窗口很小：「更多」在操作行上方内联展开，不用浮层（浮层会被窗口裁掉）。高度随内容报给壳。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { BrandMark } from "../components/ui/data";
import { Icon, type IconName } from "../components/ui/icons";
import { Kbd, Spinner } from "../components/ui/primitives";
import {
	applyFloatTheme,
	installFloatSurface,
	onFloatMargin,
} from "../lib/float-surface";
import { formatRelative } from "../lib/format";
import type { HostPanelThread } from "../lib/host";
import { act, fetchState, onState, type TrayState } from "./bridge";

type GroupKey = "awaiting" | "unread" | "working" | "recent";

interface Row {
	threadId: string;
	title: string;
	sub?: string;
}

interface Group {
	key: GroupKey;
	/** 标题后的计数（`recent` 不带）。 */
	count?: number;
	rows: Row[];
}

function subline(t: HostPanelThread, key: GroupKey): string | undefined {
	if (key === "working" && t.activity) return t.activity;
	const parts = [t.project, t.updatedAt ? formatRelative(t.updatedAt) : ""];
	return parts.filter(Boolean).join(" · ") || undefined;
}

/** 状态 → 分组；旧页面没给 `panel` 时按 `items` 的 kind 拼出前两组。 */
export function trayGroups(s: TrayState): Group[] {
	const p = s.panel;
	if (!p) {
		const of = (kind: "awaiting" | "unread", count: number): Group => ({
			key: kind,
			count,
			rows: s.items
				.filter((i) => i.kind === kind)
				.map((i) => ({ threadId: i.threadId, title: i.title })),
		});
		return [of("awaiting", s.awaiting), of("unread", s.unread)].filter(
			(g) => g.rows.length > 0,
		);
	}
	const rows = (list: HostPanelThread[], key: GroupKey) =>
		list.map((t) => ({
			threadId: t.threadId,
			title: t.title,
			sub: subline(t, key),
		}));
	const groups: Group[] = [
		{ key: "awaiting", count: s.awaiting, rows: rows(p.awaiting, "awaiting") },
		{ key: "unread", count: s.unread, rows: rows(p.unread, "unread") },
		{ key: "working", count: p.workingCount, rows: rows(p.working, "working") },
		{ key: "recent", rows: rows(p.recent, "recent") },
	];
	return groups.filter((g) => g.rows.length > 0);
}

/** 行首图形：与主界面同一套（待处理的消息图标、未读点、进行中的转圈、最近的勾）。 */
function RowMark({ group }: { group: GroupKey }): ReactNode {
	switch (group) {
		case "awaiting":
			return (
				<Icon name="message" size={14} weight="fill" className="text-accent" />
			);
		case "unread":
			return (
				<span className="m-[3.5px] h-[7px] w-[7px] rounded-full bg-accent ring-[3px] ring-accent/20" />
			);
		case "working":
			return <Spinner size={12} />;
		case "recent":
			return <Icon name="check" size={14} className="text-ghost" />;
	}
}

function FooterButton({
	icon,
	label,
	onClick,
	iconOnly = false,
	active = false,
}: {
	icon: IconName;
	label: string;
	onClick: () => void;
	iconOnly?: boolean;
	active?: boolean;
}): ReactNode {
	return (
		<button
			type="button"
			title={label}
			aria-label={iconOnly ? label : undefined}
			aria-expanded={active || undefined}
			onClick={onClick}
			className={`inline-flex h-7 items-center gap-1.5 rounded-md text-[12.5px] transition-colors duration-150 hover:bg-hover hover:text-fg ${active ? "bg-hover text-fg" : "text-muted"} ${iconOnly ? "w-7 justify-center" : "px-2"}`}
		>
			<Icon name={icon} size={15} />
			{!iconOnly && <span className="truncate">{label}</span>}
		</button>
	);
}

/** ↑ / ↓ 在行之间移动焦点，Esc 收起面板。 */
function onPanelKey(e: KeyboardEvent<HTMLDivElement>): void {
	if (e.key === "Escape") {
		e.preventDefault();
		act({ kind: "dismiss" });
		return;
	}
	if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
	const rows = [
		...e.currentTarget.querySelectorAll<HTMLButtonElement>("[data-row]"),
	];
	if (rows.length === 0) return;
	e.preventDefault();
	const at = rows.indexOf(document.activeElement as HTMLButtonElement);
	const step = e.key === "ArrowDown" ? 1 : -1;
	const next =
		at < 0
			? step > 0
				? 0
				: rows.length - 1
			: (at + step + rows.length) % rows.length;
	rows[next]?.focus();
}

export function TrayPanel(): ReactNode {
	const { t, i18n } = useTranslation();
	const [state, setState] = useState<TrayState | null>(null);
	const [more, setMore] = useState(false);
	const rootRef = useRef<HTMLDivElement>(null);

	// 先订阅再取：取的过程中壳推来的更新不会被较旧的结果覆盖
	useEffect(() => {
		let pushed = false;
		const off = onState((s) => {
			pushed = true;
			setState(s);
		});
		fetchState().then(
			(s) => {
				if (!pushed) setState(s);
			},
			(e: unknown) => console.warn("[tray] tray_state failed", e),
		);
		return off;
	}, []);

	// 布局阶段就换外观：放在 useEffect 里，新状态会先按旧明暗画一帧
	useLayoutEffect(() => {
		if (!state) return;
		if (i18n.language !== state.lang) void i18n.changeLanguage(state.lang);
		installFloatSurface(state.surface);
		applyFloatTheme(state.surface, state.panel?.theme, state.panel?.accent);
	}, [state, i18n]);

	// 点在面板四周的阴影边上（Windows）：当作点了面板外面
	useEffect(() => onFloatMargin(() => act({ kind: "dismiss" })), []);

	// 面板收起后「更多」也收起（下次弹出是干净的）
	useEffect(() => {
		const onBlur = () => setMore(false);
		window.addEventListener("blur", onBlur);
		return () => window.removeEventListener("blur", onBlur);
	}, []);

	useLayoutEffect(() => {
		const el = rootRef.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		let last = 0;
		const ro = new ResizeObserver(() => {
			const h = Math.ceil(el.getBoundingClientRect().height);
			if (h === last || h === 0) return;
			last = h;
			act({ kind: "resize", height: h });
		});
		ro.observe(el);
		return () => ro.disconnect();
	}, []);

	const groups = state ? trayGroups(state) : [];
	const connected = state?.connected ?? false;

	return (
		<div
			ref={rootRef}
			role="dialog"
			aria-label="Oryn"
			className="float-surface flex max-h-[600px] flex-col text-[13px] text-fg"
			onKeyDown={onPanelKey}
		>
			<header className="flex h-11 shrink-0 items-center gap-2 px-3.5">
				<BrandMark size={18} />
				<span className="wordmark text-[15px] leading-none">Oryn</span>
				<span className="ml-auto flex min-w-0 items-center gap-1.5 text-[11.5px] text-muted">
					<span
						aria-hidden
						className={`h-1.5 w-1.5 shrink-0 rounded-full ${connected ? "bg-ok ring-[3px] ring-ok/15" : "bg-ghost"}`}
					/>
					<span className="shrink-0">
						{connected ? t("tray.connected") : t("tray.disconnected")}
					</span>
					{state?.server && (
						<span className="min-w-0 truncate text-faint">
							· {state.server}
						</span>
					)}
				</span>
			</header>

			{!state ? (
				<div className="grid h-24 place-items-center text-muted">
					<Spinner size={16} />
				</div>
			) : !connected ? (
				<div className="flex flex-col items-center gap-3 px-6 pt-4 pb-6">
					<button
						type="button"
						onClick={() => act({ kind: "openMain" })}
						className="inline-flex h-9 items-center gap-2 rounded-[10px] bg-accent px-4 font-medium text-accent-fg text-[13px] shadow-xs transition-[filter] duration-150 hover:brightness-110"
					>
						<Icon name="appWindow" size={15} />
						{t("tray.openOryn")}
					</button>
				</div>
			) : (
				<>
					<div className="px-2.5 pb-1">
						<button
							type="button"
							onClick={() => act({ kind: "quick" })}
							className="flex h-10 w-full items-center gap-2.5 rounded-[12px] border border-[var(--glass-line)] bg-raised px-3 text-left text-faint transition-colors duration-150 hover:border-border-strong hover:text-muted"
						>
							<Icon name="sparkle" size={15} className="text-accent" />
							<span className="min-w-0 flex-1 truncate">{t("tray.ask")}</span>
							{state.quickShortcut && <Kbd>{state.quickShortcut}</Kbd>}
						</button>
					</div>
					<div className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-1">
						{groups.length === 0 ? (
							<p className="px-3 py-5 text-center text-[12.5px] text-faint">
								{t("tray.empty")}
							</p>
						) : (
							groups.map((g) => (
								<section key={g.key} className="pt-2">
									<h2 className="flex items-center gap-1.5 px-2 pb-1 font-medium text-[11px] text-faint uppercase tracking-wide">
										{t(`tray.${g.key}`)}
										{g.count !== undefined && (
											<span className="tabular-nums text-ghost">{g.count}</span>
										)}
									</h2>
									<ul>
										{g.rows.map((r) => (
											<li key={r.threadId}>
												<button
													type="button"
													data-row=""
													onClick={() =>
														act({ kind: "openThread", threadId: r.threadId })
													}
													className="flex w-full items-center gap-2.5 rounded-lg px-2 py-1.5 text-left outline-none transition-colors duration-100 hover:bg-hover focus-visible:bg-hover"
												>
													<span className="flex h-4 w-4 shrink-0 items-center justify-center">
														<RowMark group={g.key} />
													</span>
													<span className="min-w-0 flex-1">
														<span className="block truncate text-fg leading-5">
															{r.title}
														</span>
														{r.sub && (
															<span className="block truncate text-[11.5px] text-faint leading-4">
																{r.sub}
															</span>
														)}
													</span>
												</button>
											</li>
										))}
									</ul>
								</section>
							))
						)}
					</div>
				</>
			)}

			<footer className="shrink-0 border-[var(--glass-line)] border-t px-2 py-1.5">
				{state?.update && (
					<button
						type="button"
						onClick={() => act({ kind: "update" })}
						className="mb-1.5 flex h-8 w-full items-center justify-center gap-1.5 rounded-lg bg-accent/12 font-medium text-[12.5px] text-accent transition-colors duration-150 hover:bg-accent/18"
					>
						<Icon name="restart" size={14} />
						{t("tray.restartToUpdate", { version: state.update })}
					</button>
				)}
				{more && (
					<div className="mb-1 flex flex-col">
						<FooterButton
							icon="refresh"
							label={t("tray.checkUpdate")}
							onClick={() => act({ kind: "update" })}
						/>
						<FooterButton
							icon="swap"
							label={t("tray.changeServer")}
							onClick={() => act({ kind: "changeServer" })}
						/>
					</div>
				)}
				<div className="flex items-center gap-0.5">
					{connected && (
						<FooterButton
							icon="plus"
							label={t("tray.newThread")}
							onClick={() => act({ kind: "newThread" })}
						/>
					)}
					<FooterButton
						icon="appWindow"
						label={t("tray.openMain")}
						onClick={() => act({ kind: "openMain" })}
					/>
					<span className="ml-auto" />
					<FooterButton
						icon="settings"
						label={t("tray.settings")}
						iconOnly
						onClick={() => act({ kind: "settings" })}
					/>
					<FooterButton
						icon="more"
						label={t("tray.more")}
						iconOnly
						active={more}
						onClick={() => setMore((v) => !v)}
					/>
					<FooterButton
						icon="signOut"
						label={t("tray.quit")}
						iconOnly
						onClick={() => act({ kind: "quit" })}
					/>
				</div>
			</footer>
		</div>
	);
}
