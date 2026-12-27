import { createContext, useContext } from "react";
import type { Project } from "../../../../api/client";
import type { useAuthorAvatars } from "../CommitLead";
import type { Column, Merge, Model } from "./model";

/** 点开一处看到的内容：它的合入，以及能带着这些数字派一条线程。 */
export interface Detail {
	title: string;
	/** 文件或目录的路径；给了就有「打开」「历史」 */
	path?: string;
	/** 已经删掉的文件不能打开 */
	kind?: "file" | "dir" | "gone";
	facts: string[];
	merges: Merge[];
	/** 派线程时的开头几句；没有时不给这个入口 */
	ask?: string;
}

export interface Analysis {
	project: Project;
	model: Model;
	/** 正在看哪一块：目录路径，空 = 整个仓库 */
	at: string;
	/** 根目录的零散文件并成一行 */
	fold: boolean;
	cols: readonly Column[];
	since: number;
	/** 「近 3 周」 */
	span: string;
	phone: boolean;
	/** 路径在正看的这一层属于哪一块，那一块的颜色 */
	colorOf: (path: string) => string;
	avatar: ReturnType<typeof useAuthorAvatars>;
	go: (at: string) => void;
	open: (d: Detail) => void;
}

export const AnalysisContext = createContext<Analysis | null>(null);

export function useAnalysis(): Analysis {
	const v = useContext(AnalysisContext);
	if (!v) throw new Error("AnalysisContext missing");
	return v;
}
