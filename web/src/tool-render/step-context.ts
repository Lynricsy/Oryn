/** 工具卡从外面知道的几件事。 */
import { createContext, type ReactNode } from "react";

/**
 * 卡片放在纸片展开后的大纸上：直接是展开的内容，不再有自己的开合。
 * 给了 `body` 就只画它，卡片本身只管右键菜单、原文入口这些操作。
 */
export interface SheetHost {
	body?: ReactNode;
	/** 这张纸合了几次读取时，「复制输出」要的是全部 */
	output?: string | undefined;
}
export const OnSheet = createContext<SheetHost | null>(null);
/** 没点就开着的编辑：改动上下只留一行，省下的点一下就补全。 */
export const TightDiff = createContext(false);
/** 没成、但同一轮里后来同样的事做成了的调用（编号）。 */
export const RecoveredContext = createContext<ReadonlySet<string>>(new Set());
