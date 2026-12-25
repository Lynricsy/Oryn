/**
 * 对话之外的输入框写到一半的内容（房间发言、引导子 agent、评论回复、旁路提问、添加待办、render_ui 表单）：
 * 放在组件外，换页、关面板、虚拟列表卸载之后回来接着写。只在内存里、不上传：刷新页面前由浏览器询问，会话结束时清掉。
 * 会同步到别的设备的线程输入框在 `composer-drafts.ts`，提问的回答在 `ask-drafts.ts`。
 */
import { type RefObject, useCallback, useEffect, useState } from "react";
import { flushSync } from "react-dom";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import i18n from "../i18n";
import { holdsOnUnload } from "../lib/leave-page";
import {
	followSent,
	type SentSpan,
	useSentEdits,
	withoutSent,
} from "./composer-drafts";
import { showToast } from "./toasts";

const store = createStore<ReadonlyMap<string, unknown>>(() => new Map());

/** 正在发出的草稿 → 发出的那一段。放在组件外：等结果时离开再回来，照样不能重发，接着写的照样认得出。 */
const sends = createStore<Readonly<Record<string, SentSpan>>>(() => ({}));

const isBlank = (v: unknown) => typeof v === "string" && v.trim() === "";

holdsOnUnload(() => [...store.getState().values()].some((v) => !isBlank(v)));

export function clearKeptDrafts(): void {
	store.setState(new Map(), true);
	sends.setState({}, true);
}

/**
 * 用法同 `useState`，内容按 `key` 留在组件外；设成 `empty` 即清除。`key` 为 null 时没有可对应的对象，只留在组件里。
 * 输入框要标 `data-draft-kept`：换页不用先确认。
 */
export function useKeptDraft<T>(
	key: string | null,
	empty: T,
): [T, (next: T | ((now: T) => T)) => void] {
	const [local, setLocal] = useState(empty);
	const [none] = useState(empty);
	const kept = useStore(store, (s) =>
		key !== null && s.has(key) ? (s.get(key) as T) : none,
	);
	const set = useCallback(
		(next: T | ((now: T) => T)) => {
			if (key === null) {
				setLocal(next);
				return;
			}
			store.setState((s) => {
				const now = s.has(key) ? (s.get(key) as T) : none;
				const value =
					typeof next === "function" ? (next as (now: T) => T)(now) : next;
				if (Object.is(value, now)) return s;
				const span = sends.getState()[key];
				if (span && typeof now === "string" && typeof value === "string")
					followSent(span, now, value);
				const map = new Map(s);
				if (Object.is(value, none)) map.delete(key);
				else map.set(key, value);
				return map;
			}, true);
		},
		[key, none],
	);
	return [key === null ? local : kept, set];
}

/**
 * 发出 `useKeptDraft(key)` 里的文字，规则同线程输入框（`composer-drafts.ts`）：等结果期间可以接着写，成功后只去掉发出的那一段；
 * 没有结果之前不再发。`run` 返回 false 或抛错表示没有发出，文字原样留着。
 */
export function useKeptSend(
	key: string,
	inputRef: RefObject<HTMLTextAreaElement | null>,
	isComposing: () => boolean,
): [sending: boolean, send: (run: () => Promise<boolean>) => Promise<void>] {
	const sending = useStore(sends, (s) => key in s);
	useSentEdits(inputRef, () => sends.getState()[key] ?? null);
	const send = async (run: () => Promise<boolean>) => {
		if (key in sends.getState()) return;
		const text = () => (store.getState().get(key) as string | undefined) ?? "";
		const span: SentSpan = { end: text().length };
		sends.setState({ [key]: span });
		try {
			if (!(await run())) return;
			// 组字途中改输入框的值会打断输入法
			while (inputRef.current?.isConnected && isComposing())
				await new Promise((r) => setTimeout(r, 50));
			const { edited } = span;
			const now = text();
			const rest = withoutSent(span, now);
			const el = inputRef.current;
			const caret = (el?.selectionStart ?? 0) - (now.length - rest.length);
			flushSync(() =>
				store.setState((s) => {
					const map = new Map(s);
					if (rest) map.set(key, rest);
					else map.delete(key);
					return map;
				}, true),
			);
			if (rest !== now)
				el?.setSelectionRange(Math.max(0, caret), Math.max(0, caret));
			if (edited) showToast({ text: i18n.t("composer.sentStillHere") });
		} finally {
			sends.setState(({ [key]: _, ...rest }) => rest, true);
		}
	};
	return [sending, send];
}

/**
 * 草稿已经和服务端一致就丢掉：改回了原样，或已经存成但应答丢了、弹窗先关了。
 * 留着的话，别处之后写的新内容会被这份旧草稿盖住。`saved` 还没取到时传 undefined。
 */
export function useDropSavedDraft(
	draft: string | null,
	saved: string | undefined,
	setDraft: (next: (now: string | null) => string | null) => void,
): void {
	useEffect(() => {
		if (draft !== null && draft === saved)
			setDraft((now) => (now === draft ? null : now));
	}, [draft, saved, setDraft]);
}
