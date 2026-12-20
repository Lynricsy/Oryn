/**
 * 事项的站内链接（M49）：Bot 在 `tell_owner` 里写的事项引用（`[#12 标题](oryn://item/12)`，早先是 `/items/12`）渲染成事项 chip，
 * chip、活动行与右栏的事项都指向同一处。
 * - 在 Bot 主线页里（`WorkItemHost` 包住的范围）：链接只改当前地址的 `?item=12`，主线页据此打开事项对话框，不换页面
 *   （换页会卸载主线、重拉转录）；站内打开的历史项带标记，关闭即后退，直达的原地去掉参数。
 * - 其余地方：链接到 `/items/12`，由路由解析出所属 Bot，跳到它的主线再打开对话框。
 */
import { createContext, type ReactNode, useCallback, useContext } from "react";
import { Link, type To, useLocation, useNavigate } from "react-router";

/**
 * 站内打开事项时写进历史项的标记：关闭对话框时有它就后退（回到打开前的那一项），没有（直达、刷新、`/items/:n` 跳转）就
 * 原地去掉参数。
 */
export const ITEM_OPENED_STATE = { workItemOpened: true } as const;

/** 当前历史项是否由站内打开事项而来。 */
export function openedInApp(state: unknown): boolean {
	return (
		typeof state === "object" &&
		state !== null &&
		"workItemOpened" in state &&
		state.workItemOpened === true
	);
}

/** 主线页打开事项对话框用的查询参数。 */
export const ITEM_PARAM = "item";

/** 事项的站内路径。 */
export function itemPath(n: number): string {
	return `/items/${n}`;
}

const ITEM_PATH_RE = /^\/items\/(\d+)\/?(?:[?#].*)?$/;

/** `/items/<n>`（可带同源前缀）→ 编号；不是事项链接时为 null。 */
export function parseItemHref(href: string | undefined): number | null {
	if (!href) return null;
	let path = href;
	const origin = globalThis.location?.origin;
	if (origin && path.startsWith(`${origin}/`)) path = path.slice(origin.length);
	const m = ITEM_PATH_RE.exec(path);
	if (!m) return null;
	const n = Number(m[1]);
	return Number.isSafeInteger(n) && n > 0 ? n : null;
}

const WorkItemHostContext = createContext(false);

/** 主线页：范围内的事项链接改成 `?item=N`（见文件头）。 */
export function WorkItemHost({ children }: { children: ReactNode }): ReactNode {
	return (
		<WorkItemHostContext.Provider value={true}>
			{children}
		</WorkItemHostContext.Provider>
	);
}

/** 当前地址的查询串改成打开第 n 个事项。 */
function withItem(search: string, n: number): string {
	const params = new URLSearchParams(search);
	params.set(ITEM_PARAM, String(n));
	return `?${params.toString()}`;
}

/** 事项 n 的链接目标与历史项标记（见文件头），给 `<Link {...}>` 展开用。 */
export function useWorkItemLink(n: number): {
	to: To;
	state: typeof ITEM_OPENED_STATE | undefined;
} {
	const host = useContext(WorkItemHostContext);
	const location = useLocation();
	return host
		? {
				to: {
					pathname: location.pathname,
					search: withItem(location.search, n),
				},
				state: ITEM_OPENED_STATE,
			}
		: { to: itemPath(n), state: undefined };
}

/** 打开事项 n（见文件头）。 */
export function useOpenWorkItem(): (n: number) => void {
	const host = useContext(WorkItemHostContext);
	const location = useLocation();
	const navigate = useNavigate();
	return useCallback(
		(n: number) =>
			host
				? navigate(
						{
							pathname: location.pathname,
							search: withItem(location.search, n),
						},
						{ state: ITEM_OPENED_STATE },
					)
				: navigate(itemPath(n)),
		[host, location.pathname, location.search, navigate],
	);
}

/** 指向事项的站内链接（Markdown 正文里的 `/items/N`）。 */
export function WorkItemLink({
	n,
	className,
	children,
}: {
	n: number;
	className?: string;
	children: ReactNode;
}): ReactNode {
	const link = useWorkItemLink(n);
	return (
		<Link {...link} className={className} data-work-item-link={n}>
			{children}
		</Link>
	);
}

/** 主线页的事项对话框开合：`?item=` 的值（没有为 null）与关闭（见文件头）。 */
export function useItemParam(): { item: string | null; close: () => void } {
	const location = useLocation();
	const navigate = useNavigate();
	const params = new URLSearchParams(location.search);
	const raw = params.get(ITEM_PARAM);
	// 只认编号与 `wit_` id，别的值当没有
	const item = raw && /^(?:\d+|wit_[0-9A-Za-z]+)$/.test(raw) ? raw : null;
	const close = () => {
		if (openedInApp(location.state)) {
			navigate(-1);
			return;
		}
		params.delete(ITEM_PARAM);
		const search = params.toString();
		navigate(
			{ pathname: location.pathname, search: search ? `?${search}` : "" },
			{ replace: true },
		);
	};
	return { item, close };
}
