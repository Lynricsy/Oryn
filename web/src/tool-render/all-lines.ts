import { createContext } from "react";

/** 不在内容自己那里折：外面已经管着「看全文」（审批卡、展开的工具卡），里面不能再藏一段。 */
export const ShowAllLines = createContext(false);

/** 长内容没铺开时只给前这些行上色：点开长文件不先算完几千行的高亮。 */
export const PaintLines = createContext(Number.POSITIVE_INFINITY);
