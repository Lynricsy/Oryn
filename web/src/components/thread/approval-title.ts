/** 工具审批的一句话：卡片标题（带是谁）与列表里的一行（不带）。只有纯函数，侧栏也能引用而不带进整张卡。 */
import type { TFunction } from "i18next";
import { gateLine } from "../../lib/gate-card";
import {
	commandOf,
	isApprovalText,
	parseToolApproval,
	type ToolApproval,
} from "../../lib/tool-approval";
import { mcpOrigin } from "../../tool-render/tools/xdev";

/** MCP 工具写成「server / tool」，与工具卡头部一致。 */
export function toolLabel(name: string): string {
	const mcp = mcpOrigin(name, undefined);
	return mcp ? `${mcp.server} / ${mcp.tool}` : name;
}

export function baseName(path: string): string {
	return path.split("/").filter(Boolean).at(-1) ?? path;
}

/** 卡片标题：「Sonnet 想运行一条命令」；不知道是谁时写「agent」。 */
export function approvalTitle(
	a: ToolApproval,
	t: TFunction,
	name?: string,
): string {
	const who = name ?? t("ui.approval.agent");
	const [first] = a.paths;
	const gone = a.wipe?.dirs ?? [];
	if (gone.length > 1)
		return t("ui.approval.title.wipes", { who, count: gone.length });
	if (gone[0])
		return t("ui.approval.title.wipe", { who, name: baseName(gone[0]) });
	switch (a.kind) {
		case "command":
			return t("ui.approval.title.command", { who });
		case "code":
			return t("ui.approval.title.code", { who });
		case "edit":
			return a.paths.length === 1 && first
				? t("ui.approval.title.edit", { who, name: baseName(first) })
				: a.paths.length === 0
					? t("ui.approval.title.editUnknown", { who })
					: t("ui.approval.title.edits", { who, count: a.paths.length });
		case "read":
			return a.tool === "read" && first
				? t("ui.approval.title.read", { who, name: baseName(first) })
				: t("ui.approval.title.search", { who });
		default:
			return t("ui.approval.title.tool", {
				who,
				name: toolLabel(a.tool),
			});
	}
}

/**
 * 列表里的一行：「想运行 curl …」「想改 reconnect.go」。`question` 是一触作答的问题，`body` 是通知正文（同样的内容压成一行）；
 * 守门人的卡同样按界面语言写；都不是时为 null，照原文显示。
 */
export function approvalLine(
	question: string | undefined,
	body: string | undefined,
	t: TFunction,
): string | null {
	const gate = gateLine(question, t) ?? gateLine(body, t);
	if (gate) return gate;
	const raw = [question, body].find((s) => s && isApprovalText(s));
	if (!raw) return null;
	// 正文压成了一行：把固定的小标题拆回各自的行，解析才认得
	const title = raw.includes("\n")
		? raw
		: raw
				.replace(/ (?=Reason: )/, "\n")
				.replace(
					/(Reason: Critical pattern detected) (?=Workspace deletion: )/,
					"$1\n",
				)
				.replace(/ (?=(?:Command|Path|File|Language|Arguments): )/, "\n")
				.replace(/ Content: /, "\nContent:\n");
	const a = parseToolApproval({
		type: "extension_ui_request",
		id: "",
		method: "select",
		title,
		options: ["Approve", "Deny"],
	});
	if (!a) return null;
	// 要删整个目录的，说删哪个，不写命令
	const command = a.kind === "command" && !a.wipe?.dirs.length && commandOf(a);
	const line = command
		? t("ui.approval.runs", { text: command })
		: approvalTitle(a, t, "").trim();
	return line.charAt(0).toUpperCase() + line.slice(1);
}
