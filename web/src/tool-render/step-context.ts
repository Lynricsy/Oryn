/** 工具卡从外面知道的几件事。 */
import { createContext } from "react";

/** 卡片放在纸片展开后的大纸上：直接是展开的内容，不再有自己的开合。 */
export const OnSheet = createContext(false);
/** 没点就开着的编辑：改动上下只留一行，省下的点一下就补全。 */
export const TightDiff = createContext(false);
/** 没成、但同一轮里后来同样的事做成了的调用（编号）。 */
export const RecoveredContext = createContext<ReadonlySet<string>>(new Set());
