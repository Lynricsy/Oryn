/** 这一片界面属于哪条对话，给地址里没有线程 id 的页面用：Bot 的主线（`/assistant/b/<botId>`）与 Space 对话（`/space/<id>`）。 */
import { createContext } from "react";

export const ConversationThreadContext = createContext<string | undefined>(
	undefined,
);
