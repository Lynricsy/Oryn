/**
 * 整页表单（没有弹窗挡着，如 Bot 身份卡）有没保存的内容时，离开前先确认：侧栏与页内链接、按钮里的 `navigate()`
 * 都经路由的 navigator，在这里拦下；后退 / 返回手势用 `useBackGuard`。表单用 `useUnsaved` 登记，没有登记就一概不拦。
 * 已经问过的跳转（`leaveThen`、壳的跳转）不再问第二遍。只改查询参数的不算离开。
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
import { useBackGuard } from "../../lib/back-guard";
import {
	confirmLeave,
	hasRegisteredUnsaved,
	leaveConfirmed,
	useHasRegisteredUnsaved,
} from "../../lib/leave-page";

export function LeaveGuard({ children }: { children: ReactNode }): ReactNode {
	const { t } = useTranslation();
	const { pathname } = useLocation();
	const context = useContext(NavigationContext);
	const live = useRef({ t, pathname });
	live.current = { t, pathname };
	const ask = () =>
		confirmLeave(live.current.t, live.current.t("leaveGuard.leave"));
	const askRef = useRef(ask);
	askRef.current = ask;

	const guarded = useMemo(() => {
		const { navigator } = context;
		const move =
			(kind: "push" | "replace"): typeof navigator.push =>
			(to, ...rest) => {
				const path = (typeof to === "string" ? parsePath(to) : to).pathname;
				const go = () => navigator[kind](to, ...rest);
				if (
					!hasRegisteredUnsaved() ||
					leaveConfirmed() ||
					!path ||
					path === live.current.pathname
				) {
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

	// 改过就在这一页上一直拦着后退：改回原样时不撤标记，否则接着再改会和异步的 history.back() 抢先后
	const dirty = useHasRegisteredUnsaved();
	const [guardedAt, setGuardedAt] = useState<string | null>(null);
	useEffect(() => {
		// 取此刻的登记：换页那次提交里旧表单已经注销，渲染时读到的 `dirty` 还是旧的
		if (dirty && hasRegisteredUnsaved()) setGuardedAt(pathname);
		else setGuardedAt((at) => (at === pathname ? at : null));
	}, [dirty, pathname]);
	const leave = useBackGuard(guardedAt === pathname, () => {
		if (!hasRegisteredUnsaved()) leave();
		else
			void ask().then((ok) => {
				if (ok) leave();
			});
	});

	return (
		<NavigationContext.Provider value={guarded}>
			{children}
		</NavigationContext.Provider>
	);
}
