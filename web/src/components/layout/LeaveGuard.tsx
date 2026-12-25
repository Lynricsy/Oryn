/**
 * 整页表单（没有弹窗挡着，如 Bot 身份卡）有没保存的内容时，离开前先确认：侧栏与页内链接、按钮里的 `navigate()`
 * 都经路由的 navigator，在这里拦下；后退 / 返回手势用 `useBackGuard`。表单用 `useUnsaved` 登记，没有登记就一概不拦。
 * 已经问过的跳转（`leaveThen`、壳的跳转）不再问第二遍。只改查询参数的不算离开，除非没保存的内容跟着查询参数走（弹窗、标签里的表单）。
 */
import {
	type ReactNode,
	useContext,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	UNSAFE_NavigationContext as NavigationContext,
	parsePath,
	useLocation,
} from "react-router";
import { useBackGuard, useSkipStaleMark } from "../../lib/back-guard";
import { confirmDiscard } from "../../lib/dialog-draft";
import {
	confirmLeave,
	hasRegisteredUnsaved,
	hasUnsavedInAddress,
	leaveConfirmed,
	useHasRegisteredUnsaved,
	useHasUnsavedInAddress,
} from "../../lib/leave-page";

export function LeaveGuard({ children }: { children: ReactNode }): ReactNode {
	const { t } = useTranslation();
	const { pathname, search } = useLocation();
	const context = useContext(NavigationContext);
	useSkipStaleMark();
	const live = useRef({ t, pathname, search });
	live.current = { t, pathname, search };
	const ask = () =>
		confirmLeave(live.current.t, live.current.t("leaveGuard.leave"));
	const askRef = useRef(ask);
	askRef.current = ask;

	const guarded = useMemo(() => {
		const { navigator } = context;
		const move =
			(kind: "push" | "replace"): typeof navigator.push =>
			(to, ...rest) => {
				const next = typeof to === "string" ? parsePath(to) : to;
				const go = () => navigator[kind](to, ...rest);
				const stays =
					(next.pathname || live.current.pathname) === live.current.pathname &&
					(!hasUnsavedInAddress() ||
						(next.search ?? "") === live.current.search);
				if (!hasRegisteredUnsaved() || leaveConfirmed() || stays) {
					go();
					return;
				}
				void askRef.current().then((ok) => {
					if (ok) go();
				});
			};
		return {
			...context,
			// 其余成员沿用原对象（history 的 location 等是取值器，展开会定格）
			navigator: Object.assign(Object.create(navigator) as typeof navigator, {
				push: move("push"),
				replace: move("replace"),
			}),
		};
	}, [context]);

	// 改过就在这一页（跟着查询参数走的：这个地址）上一直拦着后退：改回原样时不撤标记，否则接着再改会和
	// 异步的 history.back() 抢先后
	const dirty = useHasRegisteredUnsaved();
	const inAddress = useHasUnsavedInAddress();
	const address = pathname + search;
	const [guardedAt, setGuardedAt] = useState<string | null>(null);
	useEffect(() => {
		// 取此刻的登记：换页那次提交里旧表单已经注销，渲染时读到的 `dirty`、`inAddress` 还是旧的
		if (dirty && hasRegisteredUnsaved())
			setGuardedAt(inAddress && hasUnsavedInAddress() ? address : pathname);
		else setGuardedAt((at) => (at === pathname || at === address ? at : null));
	}, [dirty, inAddress, pathname, address]);
	const leave = useBackGuard(
		guardedAt === pathname || guardedAt === address,
		() => {
			if (!hasRegisteredUnsaved()) leave();
			else
				void (hasUnsavedInAddress() ? confirmDiscard(t) : ask()).then((ok) => {
					if (ok) leave();
				});
		},
		guardedAt ?? "",
	);

	return (
		<NavigationContext.Provider value={guarded}>
			{children}
		</NavigationContext.Provider>
	);
}
