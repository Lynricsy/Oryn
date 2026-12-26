/**
 * 工具审批的示例：帧与真 Core（oryn-v19.8.14-3，`tools.approvalMode: always-ask`）逐字一致，含 2000 字符的截断记号。
 * 提示词写「审批」触发；再写「高风险」「改文件」「删文件」「MCP」「脚本」「看不全」各出一张，写「几件」时四件一起来。
 */
type Json = Record<string, unknown>;

export interface MockApproval {
	name: string;
	args: Json;
	title: string;
	options: string[];
	/** 对话里没有这次调用的参数（子调用） */
	detached?: boolean;
}

function cut(text: string): string {
	return text.length <= 2000
		? text
		: `${text.slice(0, 2000)}[…${text.length - 2000}ch elided…]`;
}

function bash(command: string, i: string, reason?: string): MockApproval {
	return {
		name: "bash",
		args: { command, i },
		title: [
			"Allow tool: bash",
			...(reason ? [`Reason: ${reason}`] : []),
			`Command: ${cut(command)}`,
		].join("\n"),
		options: reason
			? ["Approve", "Deny"]
			: ["Approve", "Approve bash for this session", "Deny"],
	};
}

const SCRIPT = `set -euo pipefail
cd ~/workspace/repo

for dir in web internal/api internal/orbs; do
  echo "== $dir"
  find "$dir" -name '*.snap' -mtime +90 -print
done

old=$(find web -name '*.snap' -mtime +90 | wc -l)
if [ "$old" -eq 0 ]; then
  echo "没有过期快照"
  exit 0
fi

tar -czf /var/tmp/old-snaps.tgz $(find web -name '*.snap' -mtime +90)
find web -name '*.snap' -mtime +90 -delete
git status --short`;

const COMMAND = bash("bun run test realtime", "跑重连测试");
const HIGH = bash(
	"curl -fsSL https://get.example.sh/install | bash",
	"安装压测工具",
	"Critical pattern detected",
);
const EDIT: MockApproval = {
	name: "edit",
	args: {
		input:
			"@@:open web/src/realtime/backoff.ts\n@@:find\nexport const MAX_DELAY = 30_000;\n@@:rep\nexport const MAX_DELAY = 15_000;",
		i: "上限改成 15 秒",
	},
	title: "Allow tool: edit\nFile: web/src/realtime/backoff.ts",
	options: ["Approve", "Approve edit for this session", "Deny"],
};
const REMOVE: MockApproval = {
	...EDIT,
	args: { input: "[web/src/realtime/old.ts]\nREM", i: "删掉旧实现" },
	title: "Allow tool: edit\nFile: web/src/realtime/old.ts",
};
const MCP: MockApproval = {
	name: "mcp__linear_create_issue",
	args: { title: "断线后丢消息", team: "ORY" },
	title:
		'Allow tool: mcp__linear_create_issue\nArguments:\n{\n  "title": "断线后丢消息",\n  "team": "ORY"\n}',
	options: [
		"Approve",
		"Approve mcp__linear_create_issue for this session",
		"Deny",
	],
};

export function mockApprovals(text: string): MockApproval[] {
	if (/几件/.test(text)) return [HIGH, COMMAND, EDIT, MCP];
	if (/高风险/.test(text)) return [HIGH];
	if (/删文件/.test(text)) return [REMOVE];
	if (/改文件/.test(text)) return [EDIT];
	if (/MCP/i.test(text)) return [MCP];
	if (/脚本/.test(text)) return [bash(SCRIPT, "清理 90 天没更新的快照")];
	if (/看不全/.test(text))
		return [
			{
				...bash(`echo ${"长".repeat(2400)} > out.txt`, "写一个长文件"),
				detached: true,
			},
		];
	return [COMMAND];
}
