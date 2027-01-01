/** 批量展开/收起工具卡与思考（Rewind 模式 Ctrl+O）：epoch 递增时重置各卡片的手动展开态。 */
import { createContext, useContext } from "react";

export interface ToolsExpandState {
	expanded: boolean;
	epoch: number;
}

export const DEFAULT_TOOLS_EXPAND: ToolsExpandState = {
	expanded: false,
	epoch: 0,
};

export const ToolsExpandContext =
	createContext<ToolsExpandState>(DEFAULT_TOOLS_EXPAND);

export function useToolsExpand(): ToolsExpandState {
	return useContext(ToolsExpandContext);
}
