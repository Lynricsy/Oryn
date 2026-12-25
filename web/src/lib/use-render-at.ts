import { useEffect, useState } from "react";

/** 到某一时刻重渲染一次；超过 setTimeout 上限的不排。 */
export function useRenderAt(at: number | undefined) {
	const [, tick] = useState(0);
	useEffect(() => {
		if (at === undefined) return;
		const delay = at - Date.now();
		if (delay <= 0 || delay > 2 ** 31 - 1) return;
		const id = setTimeout(() => tick((n) => n + 1), delay);
		return () => clearTimeout(id);
	}, [at]);
}
