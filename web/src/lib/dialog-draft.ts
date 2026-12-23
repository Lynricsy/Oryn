/**
 * 弹窗里要手动保存的表单（技能、提示词、常用语……）共用的关闭规则：
 * - 有没保存的内容时，Esc、点遮罩、右上角关闭与「取消」都走 `leave`，先确认再关；链接与后退由 `useUnsaved` 登记后交给 `LeaveGuard`；
 * - 保存成功后走 `settle`：保存途中又改过就不关，改过的内容仍算没保存。
 * 基线（`saved`，打开时或上次保存时的内容）由表单自己持有，因为各表单存下后要跟着更新的东西不同。
 */
import type { TFunction } from "i18next";
import { type RefObject, useCallback, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { confirmAction, settleConfirm } from "./confirm";
import { useUnsaved } from "./leave-page";

export function sameDraft(a: unknown, b: unknown): boolean {
	return a === b || JSON.stringify(a) === JSON.stringify(b);
}

/**
 * 提交成功后清空输入框用：`setDraft(clearSent(sent, ""))`。只有草稿仍是提交的那份才清成 `empty`，途中又改过的留着。
 */
export function clearSent<T>(sent: T, empty: T): (now: T) => T {
	return (now) => (sameDraft(now, sent) ? empty : now);
}

/** 丢掉弹窗里没保存的内容之前问一句；取消为 false。 */
export function confirmDiscard(t: TFunction): Promise<boolean> {
	return confirmAction({
		title: t("leaveGuard.dialogTitle"),
		body: t("leaveGuard.dialogBody"),
		action: t("leaveGuard.dialogDiscard"),
	});
}

/**
 * 保存成功后调用，`submitted` 是发出去的那份：表单没再改过就执行 `done`（缺省关闭弹窗）并返回 true；
 * 途中又改过返回 false，弹窗留着，调用方要把基线换成 `submitted`。
 * 弹窗在保存途中已被关掉时什么也不做（返回 true）：这时开着的可能是另一个弹窗。
 */
export type Settle<T> = (submitted: T, done?: () => void) => boolean;

export function useSettle<T>(draft: T, onClose: () => void): Settle<T> {
	const live = useRef({ draft, onClose });
	live.current = { draft, onClose };
	const mounted = useMounted();
	return useCallback(
		(submitted, done) => {
			if (!mounted.current) return true;
			if (!sameDraft(live.current.draft, submitted)) return false;
			(done ?? live.current.onClose)();
			return true;
		},
		[mounted],
	);
}

/** 还挂着没有：弹窗等应答时可能已被关掉，之后不该再动别的东西。 */
export function useMounted(): RefObject<boolean> {
	const mounted = useRef(false);
	useLayoutEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	return mounted;
}

export interface DialogDraft<T> {
	/** 有没保存的内容；给 `Dialog` 的 `unsaved` */
	dirty: boolean;
	/** 主人要关：没有没保存的内容就直接关，否则先确认 */
	leave: () => void;
	settle: Settle<T>;
}

export function useDialogDraft<T>(
	draft: T,
	saved: T,
	onClose: () => void,
	/** 弹窗开合记在地址里（关闭就是后退）时传 false：不能再压历史记录拦后退 */
	guardPage = true,
): DialogDraft<T> {
	const { t } = useTranslation();
	const dirty = !sameDraft(draft, saved);
	useUnsaved(guardPage && dirty);
	const settle = useSettle(draft, onClose);
	const live = useRef({ dirty, onClose });
	live.current = { dirty, onClose };
	const asking = useRef<symbol | null>(null);
	useLayoutEffect(
		() => () => {
			// 问到一半时保存成功、弹窗已经关了：确认框也收起
			if (asking.current) settleConfirm(false);
			asking.current = null;
		},
		[],
	);
	const leave = useCallback(() => {
		if (!live.current.dirty) {
			live.current.onClose();
			return;
		}
		const id = Symbol();
		asking.current = id;
		void confirmDiscard(t).then((ok) => {
			if (asking.current !== id) return;
			asking.current = null;
			if (ok) live.current.onClose();
		});
	}, [t]);
	return { dirty, leave, settle };
}
