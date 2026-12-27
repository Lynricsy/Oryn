/**
 * 输入框上方、「要你决定的」以下的几节：提示 → 进行中的事 → 排队消息，顺序固定，不越叠越高。
 *
 * - 提示一次只铺开最要紧的一条（按传入顺序），其余收成「另有 N 条」。
 * - `crowded`（有卡片等着回答，或手机上正在写）时，提示与排队都在就合成一行，点开才铺开。
 *
 * 各条提示自己决定出不出现，这里看实际画出来几条，不重复它们的条件。
 */
import {
	type ReactNode,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../ui/icons";

/** 出错的提示：启动失败、没送到的回答 */
const ERR = "[role=alert], [data-tone=err]";

interface Shown {
	notices: number;
	/** 提示里有出错的 */
	err: boolean;
	/** 收着的几条里有出错的 */
	moreErr: boolean;
	queue: boolean;
	/** 排队里有正在改的、没发出去的、改了没存上的：不能收起来 */
	keep: boolean;
}
const NONE: Shown = {
	notices: 0,
	err: false,
	moreErr: false,
	queue: false,
	keep: false,
};

function useShown(
	notices: RefObject<HTMLElement | null>,
	queue: RefObject<HTMLElement | null>,
): Shown {
	const [shown, setShown] = useState(NONE);
	useLayoutEffect(() => {
		const a = notices.current;
		const b = queue.current;
		if (!a || !b) return;
		const count = () => {
			const bad = [...a.children].map(
				(x) => x.matches(ERR) || x.querySelector(ERR) !== null,
			);
			const next: Shown = {
				notices: bad.length,
				err: bad.includes(true),
				moreErr: bad.includes(true, 1),
				queue: b.childElementCount > 0,
				keep: b.querySelector("[data-keep]") !== null,
			};
			setShown((prev) =>
				(Object.keys(next) as (keyof Shown)[]).every((k) => prev[k] === next[k])
					? prev
					: next,
			);
		};
		count();
		const mo = new MutationObserver(count);
		mo.observe(a, { childList: true, subtree: true });
		mo.observe(b, {
			childList: true,
			subtree: true,
			attributeFilter: ["data-keep"],
		});
		return () => mo.disconnect();
	}, [notices, queue]);
	return shown;
}

const LINE =
	"flex h-8 w-full items-center gap-2 px-4 text-left text-muted text-xs outline-offset-[-2px] transition-colors duration-150 hover:text-fg";

export function DockAside({
	notices,
	queue,
	queued,
	crowded,
	children,
}: {
	/** 各条提示，最要紧的在前 */
	notices: ReactNode;
	queue: ReactNode;
	/** 排队的条数 */
	queued: number;
	crowded: boolean;
	/** 提示与排队之间的各节 */
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const noticesRef = useRef<HTMLDivElement>(null);
	const queueRef = useRef<HTMLDivElement>(null);
	const shown = useShown(noticesRef, queueRef);
	const [allNotices, setAllNotices] = useState(false);
	const [spread, setSpread] = useState(false);
	const merged = crowded && shown.notices > 0 && shown.queue && !shown.keep;
	const folded = merged && !spread;
	const more = shown.notices - 1;
	const all = allNotices && more > 0;
	// 不再需要展开时忘掉这次展开，下回照旧先收着
	useEffect(() => {
		if (!merged) setSpread(false);
	}, [merged]);
	useEffect(() => {
		if (more <= 0) setAllNotices(false);
	}, [more]);
	return (
		<>
			{merged && (
				<button
					type="button"
					data-testid="dock-aside"
					aria-expanded={spread}
					className={LINE}
					onClick={() => setSpread((v) => !v)}
				>
					<span
						aria-hidden
						className={`h-2 w-2 shrink-0 rounded-full ${shown.err ? "bg-err" : "bg-warn"}`}
					/>
					<span className="min-w-0 truncate">
						{[
							t("dockPill.notes", { count: shown.notices }),
							...(shown.err ? [t("dockAside.failed")] : []),
							...(queued > 0 ? [t("dockAside.queued", { count: queued })] : []),
						].join(t("dockAside.separator"))}
					</span>
					<span className="flex-1" />
					<Icon
						name={spread ? "chevronDown" : "chevronUp"}
						size={12}
						aria-hidden
					/>
				</button>
			)}
			<div
				data-testid="dock-notices"
				data-dock-notes={shown.notices + (shown.queue ? 1 : 0)}
				data-dock-err={shown.err ? "" : undefined}
				// 上面还有卡片时，提示的底色不跟着托盘的圆角
				className={
					shown.notices === 0 || folded
						? "hidden"
						: "not-first:[&>.dock-notices>*]:rounded-none"
				}
			>
				<div
					ref={noticesRef}
					className={`dock-notices divide-y divide-[var(--glass-line)] ${all ? "max-h-[40dvh] overflow-y-auto overscroll-contain" : "[&>:nth-child(n+2)]:hidden"}`}
				>
					{notices}
				</div>
				{more > 0 && (
					<button
						type="button"
						aria-expanded={all}
						className={`${LINE} h-7 border-[var(--glass-line)] border-t`}
						onClick={() => setAllNotices((v) => !v)}
					>
						<Icon
							name={all ? "chevronDown" : "chevronRight"}
							size={12}
							aria-hidden
						/>
						{all ? t("dockAside.less") : t("dockAside.more", { count: more })}
						{!all && shown.moreErr && (
							<span className="text-err">{t("dockAside.failed")}</span>
						)}
					</button>
				)}
			</div>
			{children}
			<div
				ref={queueRef}
				data-dock-queue=""
				className={!shown.queue || folded ? "hidden" : undefined}
			>
				{queue}
			</div>
		</>
	);
}
