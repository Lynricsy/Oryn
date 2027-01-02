/**
 * 「Oryn 已更新」：服务升级后旧网页的提示（`state/web-build.ts`）。侧栏里留一行，点了刷新；侧栏看不见时另出一张小卡，
 * 几秒后自己收走。
 *
 * 那一行会把下面的列表往下推：鼠标停在侧栏上、手指按着、正在滚时不出，离开后再出；刚出来的一会儿它和下面的列表不接点击。
 */
import {
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { reloadPage } from "../../lib/reload-page";
import { dismissBuildCard, useWebBuild } from "../../state/web-build";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { SETTLE_MS } from "../ui/twice";
import "./new-version.css";

const SLOT = "[data-nv-slot]";
/** 手指抬起、滚动停下后再等这么久，才算离开 */
const QUIET_MS = 400;
const CARD_MS = 8_000;

const inView = (el: Element): boolean => {
	if (el.closest("[inert], [hidden]")) return false;
	const box = (el.parentElement ?? el).getBoundingClientRect();
	return (
		box.width > 0 &&
		box.right > 1 &&
		box.left < window.innerWidth - 1 &&
		box.bottom > 0
	);
};

/** 侧栏里那一行的位置此刻看得见（侧栏开着、没滑到屏幕外）。 */
export const rowInView = (): boolean =>
	[...document.querySelectorAll(SLOT)].some(inView);

/** 手指或鼠标此刻按在哪里。提示可能在按着的时候到，所以一直记着。 */
let pressed: EventTarget | null = null;
for (const type of ["pointerdown", "touchstart"])
	window.addEventListener(
		type,
		(e) => {
			pressed = e.target;
		},
		{ capture: true, passive: true },
	);
// 开始滚动时浏览器会取消 pointer 事件，手指还在：触屏只认 touch 的抬起
for (const type of ["pointerup", "pointercancel", "touchend", "touchcancel"])
	window.addEventListener(
		type,
		(e) => {
			const touch = e instanceof PointerEvent && e.pointerType === "touch";
			if (!touch) pressed = null;
		},
		{ capture: true, passive: true },
	);

const RELEASES = ["pointerup", "touchend", "touchcancel"];

/** 主人没在碰 `area` 时执行一次；看不见就立即执行。返回取消函数。 */
function whenQuiet(slot: Element, area: Element, go: () => void): () => void {
	const hovers = window.matchMedia("(hover: hover)").matches;
	let timer: ReturnType<typeof setTimeout> | undefined;
	const arm = (ms = QUIET_MS) => {
		clearTimeout(timer);
		timer = setTimeout(() => {
			if (!inView(slot)) return go();
			if (pressed instanceof Node && area.contains(pressed)) return;
			if (hovers && area.matches(":hover")) return;
			go();
		}, ms);
	};
	const rearm = () => arm();
	area.addEventListener("pointerleave", rearm);
	area.addEventListener("scroll", rearm, true);
	for (const type of RELEASES) window.addEventListener(type, rearm, true);
	arm(inView(slot) ? QUIET_MS : 0);
	return () => {
		clearTimeout(timer);
		area.removeEventListener("pointerleave", rearm);
		area.removeEventListener("scroll", rearm, true);
		for (const type of RELEASES) window.removeEventListener(type, rearm, true);
	};
}

export function NewVersionRow({
	phone = false,
}: {
	phone?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const due = useWebBuild((s) => s.served !== null);
	const slot = useRef<HTMLDivElement>(null);
	const [shown, setShown] = useState(due);
	const [moved, setMoved] = useState(0);
	useEffect(() => {
		const area = slot.current?.parentElement;
		if (due === shown || !slot.current || !area) return;
		return whenQuiet(slot.current, area, () => {
			setShown(due);
			setMoved((n) => n + 1);
		});
	}, [due, shown]);
	// 列表刚被推过：正要点的那一下别落到别的行上。上面的搜索和底栏没动，照常接
	useLayoutEffect(() => {
		const at = slot.current;
		const area = at?.parentElement;
		if (moved === 0 || !at || !area) return;
		const stop = (e: Event) => {
			const to = e.target as Element;
			const below =
				at.compareDocumentPosition(to) & Node.DOCUMENT_POSITION_FOLLOWING;
			if (!below || to.closest("[data-testid=section-tabbar]")) return;
			e.preventDefault();
			e.stopPropagation();
		};
		area.addEventListener("click", stop, true);
		const off = () => area.removeEventListener("click", stop, true);
		const timer = setTimeout(off, SETTLE_MS);
		return () => {
			clearTimeout(timer);
			off();
		};
	}, [moved]);
	return (
		<div
			ref={slot}
			role="status"
			data-nv-slot=""
			data-entering={shown && moved > 0 ? "" : undefined}
			className="nv-slot"
		>
			{shown && (
				<div className="nv-clip">
					<button
						type="button"
						className="nv-row"
						data-phone={phone ? "" : undefined}
						data-testid="new-version"
						onClick={() => void reloadPage(t)}
					>
						<span aria-hidden className="nv-mark">
							<Icon name="refresh" size={phone ? 17 : 13} weight="bold" />
						</span>
						<span className="nv-text">{t("newVersion.title")}</span>
						<span className="nv-go">{t("newVersion.reload")}</span>
					</button>
				</div>
			)}
		</div>
	);
}

/** 侧栏看不见时的小卡，排在通知那一堆里。鼠标停在上面、焦点在里面、被弹窗挤得先收着（`held`）时不计时。 */
export function NewVersionCard({
	held = false,
}: {
	held?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [kept, setKept] = useState(false);
	useEffect(() => {
		if (kept || held) return;
		const timer = setTimeout(dismissBuildCard, CARD_MS);
		return () => clearTimeout(timer);
	}, [kept, held]);
	return (
		<div
			role="status"
			data-testid="new-version-card"
			className="glass pop-in pointer-events-auto flex max-w-full items-center gap-2.5 self-end rounded-lg py-1.5 pr-1.5 pl-2.5"
			onPointerEnter={(e) => e.pointerType === "mouse" && setKept(true)}
			onPointerLeave={() => setKept(false)}
			onFocus={() => setKept(true)}
			onBlur={() => setKept(false)}
		>
			<span aria-hidden className="nv-mark">
				<Icon name="refresh" size={14} weight="bold" />
			</span>
			<span className="min-w-0 truncate font-medium text-fg text-sm">
				{t("newVersion.title")}
			</span>
			<Button
				size="sm"
				className="ml-2"
				onClick={() => {
					// 可能要先问一句，别让两个「刷新」同时露着
					dismissBuildCard();
					void reloadPage(t);
				}}
			>
				{t("newVersion.reload")}
			</Button>
			<IconButton
				icon="close"
				box="xs"
				label={t("common.close")}
				onClick={dismissBuildCard}
			/>
		</div>
	);
}
