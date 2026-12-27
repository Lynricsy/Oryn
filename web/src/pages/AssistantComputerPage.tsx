/** 旧的电脑整页地址（`/assistant/computer`、`/assistant/b/:botId/computer`）：转到主线右侧栏里的那一层，`?screen=` 照带。 */
import type { ReactNode } from "react";
import { Navigate, useParams, useSearchParams } from "react-router";
import { botPath, PRIMARY_BOT_ID } from "../lib/bots";

export function AssistantComputerPage(): ReactNode {
	const { botId = PRIMARY_BOT_ID } = useParams();
	const [params] = useSearchParams();
	const next = new URLSearchParams(params);
	next.set("computer", "1");
	return (
		<Navigate
			replace
			to={{ pathname: botPath(botId), search: `?${next.toString()}` }}
		/>
	);
}
