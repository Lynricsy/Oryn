/** 一条待答请求的轻重：工具审批、守门人卡、助手确认卡各看自己的字段；普通提问为 null。 */
import type { ExtensionUiRequest } from "../omp/types";
import { confirmLevel, parseConfirmCard } from "./confirm-card";
import { gateLevel, parseGateCard } from "./gate-card";
import type { ApprovalLevel, ToolApproval } from "./tool-approval";

export function levelOf(
	req: ExtensionUiRequest,
	approval: ToolApproval | null,
): ApprovalLevel | null {
	if (approval) return approval.level;
	const gate = req.method === "select" ? parseGateCard(req) : null;
	if (gate) return gateLevel(gate);
	const confirm = parseConfirmCard(req);
	return confirm ? confirmLevel(confirm) : null;
}
