/**
 * 全局助手的「打开」请求（T48，`state/ui-open.ts`）：空闲时直接跳到对象的页面，提示里可返回原来的页面；
 * 正在打字时不抢焦点，只给一条带「打开」的提示。引用无法识别或无权访问时只提示，不跳转。
 * 主窗口与快速提问小窗各挂一个；小窗里的站内跳转由它自己转交主窗口。
 */
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import { useStore } from "zustand";
import { ensureBotMain } from "../../api/bot-queries";
import { resolveThreadRef, type ThreadRef } from "../../api/refs-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { type OrynKind, parseOrynRef } from "../../lib/embed-target";
import { useIntentNavigation } from "../../lib/intent";
import { parseTitleCard } from "../../lib/title";
import { installTypingTracking, isTyping } from "../../lib/typing";
import { showToast } from "../../state/toasts";
import { uiOpenStore } from "../../state/ui-open";

/** 协议允许打开的对象，其余一律按无法识别处理。 */
const OPENABLE: ReadonlySet<OrynKind> = new Set([
	"thread",
	"artifact",
	"item",
	"project",
]);
/** 新请求的提示替换旧的。 */
const TOAST_ID = "ui-open";

export function UiOpenHost({
	canReturn = true,
}: {
	/** 小窗自己不换页，没有可返回的页面 */
	canReturn?: boolean;
}): null {
	const { t } = useTranslation();
	const navigate = useIntentNavigation();
	const { pathname, search, hash } = useLocation();
	const pending = useStore(uiOpenStore, (s) => s.pending);
	// 解析引用要等网络：到跳转那一刻再取当时的页面与导航函数
	const live = useRef({ t, navigate, here: "" });
	live.current = { t, navigate, here: pathname + search + hash };
	/** 最近领取的请求；还在解析的旧请求作废 */
	const latest = useRef("");
	const mounted = useRef(false);

	useEffect(() => {
		mounted.current = true;
		const off = installTypingTracking();
		return () => {
			mounted.current = false;
			off();
		};
	}, []);

	useEffect(() => {
		const event = pending && uiOpenStore.getState().consume(pending.id);
		if (!event) return;
		latest.current = event.id;
		const fail = (key: "unsupported" | "unavailable" | "failed") =>
			showToast({
				id: TOAST_ID,
				tone: "err",
				text: live.current.t(`uiOpen.${key}`),
			});

		const run = async () => {
			const ref = parseOrynRef(event.ref);
			if (!ref || !OPENABLE.has(ref.kind)) {
				fail("unsupported");
				return;
			}
			let r: ThreadRef | null = null;
			try {
				const main = await ensureBotMain(PRIMARY_BOT_ID);
				r = await resolveThreadRef(main.id, event.ref);
			} catch {
				// 网络或服务端错误：下面按打不开提示
			}
			if (!mounted.current || latest.current !== event.id) return;
			if (r?.status !== "ok" || !r.href) {
				fail(r ? "unavailable" : "failed");
				return;
			}
			const to = ref.version ? `${r.href}?v=${ref.version}` : r.href;
			const title =
				parseTitleCard(r.title ?? "").text || `${ref.kind}/${ref.id}`;
			const jump = () => {
				const { t, navigate, here } = live.current;
				if (here !== to) navigate(to);
				showToast({
					id: TOAST_ID,
					text: t("uiOpen.opened", { title }),
					...(canReturn &&
						here !== to && {
							action: {
								label: t("uiOpen.back"),
								run: () => live.current.navigate(here),
							},
						}),
				});
			};
			if (isTyping())
				showToast({
					id: TOAST_ID,
					text: live.current.t("uiOpen.request", { title }),
					action: { label: live.current.t("uiOpen.open"), run: jump },
				});
			else jump();
		};
		void run();
	}, [pending, canReturn]);
	return null;
}
