/**
 * 对话之外的输入框写到一半的内容（房间发言、引导子 agent、评论回复、旁路提问、添加待办、render_ui 表单）：
 * 放在组件外，换页、关面板、虚拟列表卸载之后回来接着写。只在内存里、不上传：刷新页面前由浏览器询问，会话结束时清掉。
 * 会同步到别的设备的线程输入框在 `composer-drafts.ts`，提问的回答在 `ask-drafts.ts`。
 */
import { useCallback, useEffect, useState } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { holdsOnUnload } from "../lib/leave-page";

const store = createStore<ReadonlyMap<string, unknown>>(() => new Map());

const isBlank = (v: unknown) => typeof v === "string" && v.trim() === "";

holdsOnUnload(() => [...store.getState().values()].some((v) => !isBlank(v)));

export function clearKeptDrafts(): void {
	store.setState(new Map(), true);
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
