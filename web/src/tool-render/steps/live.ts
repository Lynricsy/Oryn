/**
 * 一条对话里几个步骤同时在出输出时，只有最近在动的那个露出几行，总高才有上限。
 * 正在露的安静了 `QUIET_MS` 才换人：几个都在刷时不来回跳。
 */
import { useCallback, useEffect, useSyncExternalStore } from "react";

const QUIET_MS = 2_000;

interface Stage {
	shown: string | null;
	/** 各步最近一次出输出的时刻 */
	at: Map<string, number>;
	listeners: Set<() => void>;
}

const stages = new Map<string, Stage>();

function stageOf(scope: string): Stage {
	let s = stages.get(scope);
	if (!s) {
		s = { shown: null, at: new Map(), listeners: new Set() };
		stages.set(scope, s);
	}
	return s;
}

function show(s: Stage, id: string | null): void {
	if (s.shown === id) return;
	s.shown = id;
	for (const l of s.listeners) l();
}

/** 这一步现在该不该露。`beat` 每次有新输出都不同；空串是还没有输出。 */
export function useOnStage(scope: string, id: string, beat: string): boolean {
	const subscribe = useCallback(
		(on: () => void) => {
			const s = stageOf(scope);
			s.listeners.add(on);
			return () => {
				s.listeners.delete(on);
				if (s.listeners.size === 0 && s.at.size === 0) stages.delete(scope);
			};
		},
		[scope],
	);
	const shown = useSyncExternalStore(
		subscribe,
		() => stages.get(scope)?.shown ?? null,
		() => null,
	);
	useEffect(() => {
		if (!beat) return;
		const s = stageOf(scope);
		const now = Date.now();
		s.at.set(id, now);
		const quiet = s.shown === null || now - (s.at.get(s.shown) ?? 0) > QUIET_MS;
		if (quiet) show(s, id);
	}, [scope, id, beat]);
	useEffect(
		() => () => {
			const s = stages.get(scope);
			if (!s) return;
			s.at.delete(id);
			if (s.shown !== id) return;
			// 它跑完了：交给剩下的里最近在动的
			const next = [...s.at].sort((a, b) => b[1] - a[1])[0];
			show(s, next?.[0] ?? null);
			if (!next && s.listeners.size === 0) stages.delete(scope);
		},
		[scope, id],
	);
	return shown === id;
}
