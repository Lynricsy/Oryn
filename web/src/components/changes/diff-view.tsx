/** 并排显示 diff 的本机偏好（T45）：各处 diff 共用一个开关，存 localStorage，不跨设备同步。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { IconButton } from "../ui/primitives";

export const DIFF_SPLIT_KEY = "oryn.diff.split";
/** diff 区域不足这个宽度（px）时强制单栏，开关也不显示。 */
export const DIFF_SPLIT_MIN_WIDTH = 560;

function read(): boolean {
	try {
		// 没选过时并排：窄处由各处自己退回单栏
		return localStorage.getItem(DIFF_SPLIT_KEY) !== "0";
	} catch {
		return true;
	}
}

const store = createStore<{ split: boolean }>(() => ({ split: read() }));

export function setDiffSplit(split: boolean): void {
	try {
		localStorage.setItem(DIFF_SPLIT_KEY, split ? "1" : "0");
	} catch {
		// 不可写时只在本次会话有效
	}
	store.setState({ split });
}

if (typeof window !== "undefined")
	window.addEventListener("storage", (e) => {
		if (e.key === null || e.key === DIFF_SPLIT_KEY)
			store.setState({ split: read() });
	});

export function useDiffSplit(): boolean {
	return useStore(store, (s) => s.split);
}

export function DiffSplitToggle(): ReactNode {
	const { t } = useTranslation();
	const split = useDiffSplit();
	return (
		<IconButton
			box="xs"
			icon="columns"
			label={t("changes.diff.split")}
			active={split}
			onClick={() => setDiffSplit(!split)}
		/>
	);
}
