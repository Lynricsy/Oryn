/**
 * 折叠行的一句话摘要：不展开也知道这一轮做了什么、最后的检查过没过。
 *
 * 只用已有的信息，不调用模型：agent 给每次调用写的意图、工具参数与结果。写不出来的（旧记录没有意图、只用了认不出的工具）
 * 返回空，折叠行退回「已工作 N 分钟 · N 步」。纯函数，不含文案：各项由 TurnFoldLine 按语言写成句子。
 */
import type { ToolFacts } from "../../tool-render/facts";

export type TurnLead =
	/** 停在哪一步（主人停下，或被崩溃打断）。 */
	| { kind: "stopped"; at: string }
	| { kind: "agents"; count: number }
	/** 每次改动的意图，改得多的在前面选、按发生的先后排；`more` 是没列出的处数。 */
	| { kind: "deeds"; texts: string[]; total: number; more: number }
	| { kind: "edited"; files: string[]; total: number }
	| { kind: "read"; files: string[]; total: number }
	| { kind: "searched"; count: number }
	| { kind: "ran"; count: number }
	/** 整轮只有一步：直接用它的意图。 */
	| { kind: "only"; text: string };

/** 最后一次改动之后的最后一次检查。 */
export interface TurnCheck {
	/** 命令里认出的那一段，如 `bun run check`。 */
	name: string;
	passed: boolean;
}

export interface TurnSummary {
	leads: TurnLead[];
	check?: TurnCheck;
	/** 失败都发生在通过的检查之前：是中途的失败，不是现在还坏着。 */
	recovered: boolean;
}

/** 一句话里最多写出名字的文件、改动数。 */
const NAMED = 2;

const RUNNERS = new Set([
	"bun",
	"bunx",
	"cargo",
	"deno",
	"dotnet",
	"go",
	"gradle",
	"./gradlew",
	"just",
	"make",
	"mvn",
	"npm",
	"npx",
	"pnpm",
	"python",
	"python3",
	"swift",
	"uv",
	"uvx",
	"yarn",
]);
const CHECKERS =
	/^(?:biome|eslint|jest|mypy|oxlint|phpunit|playwright|pytest|rspec|ruff|tsc|vitest)$/;
const CHECK_TASK = /^(?:build|check|clippy|lint|test|tests|typecheck|vet)\b/;
/** 运行器与任务名之间的连接词：`bun run test`、`python -m pytest`、`pnpm exec vitest`。 */
const CONNECTORS = /^(?:run|exec|dlx|task|tool|x)$/;
/** 带一个值的选项：值不是任务名。 */
const VALUE_FLAGS =
	/^(?:--cwd|--directory|--filter|--package|--prefix|--project|--with|--workspace|-C|-F|-p|-w)$/;
/** 认出了检查器，但这次没在检查：装依赖、查版本、列用例、改格式。 */
const NOT_CHECKING =
	/^(?:install|install-deps|init|format|codegen|help|migrate|open|server|show-report|uninstall|--collect-only|--co|--dry-run|--help|--init|--list|--listTests|--showConfig|--version|-h|-V)$/;
/** 管道、分号、换行、后台、替换：退出码不一定是检查自己的，不据此说通过没通过。 */
const UNRELIABLE = /[|;`\n]|\$\(|(?:^|[^&])&(?!&)/;

/** 一段命令是不是检查；任务名必须就在运行器该放任务的位置上（`npm install vitest` 不是检查）。 */
function checkIn(words: readonly string[]): string | null {
	const head = words[0] ?? "";
	if (words.some((w) => NOT_CHECKING.test(w))) return null;
	if (CHECKERS.test(head)) return head;
	if (!RUNNERS.has(head)) return null;
	const name = [head];
	for (let i = 1; i < words.length; i++) {
		const w = words[i] as string;
		if (VALUE_FLAGS.test(w)) i++;
		else if (w.startsWith("-")) continue;
		else {
			if (!CONNECTORS.test(w))
				return CHECK_TASK.test(w) || CHECKERS.test(w)
					? [...name, w].join(" ")
					: null;
			name.push(w);
		}
	}
	return null;
}

/**
 * 命令里最后一个检查（测试、类型检查、构建……）；没有检查、或退出码说明不了检查结果时为 null。
 * `sole`：除了切目录没有别的命令，失败一定是它的；`a && b` 失败时说不清停在哪一个。
 */
export function checkOf(
	command: string,
): { name: string; sole: boolean } | null {
	const plain = command.trim().replace(/\s*\d?>&\d/g, "");
	if (UNRELIABLE.test(plain)) return null;
	let name: string | null = null;
	let ran = 0;
	for (const part of plain.split("&&")) {
		const words = part.trim().split(/\s+/);
		// 前置的环境变量与 timeout 不算命令名
		while (/^[A-Za-z_]\w*=/.test(words[0] ?? "")) words.shift();
		if (words[0] === "timeout") words.splice(0, 2);
		if (words[0] !== "cd") ran++;
		name = checkIn(words) ?? name;
	}
	return name === null ? null : { name, sole: ran === 1 };
}

function lastCheck(
	facts: readonly ToolFacts[],
): (TurnCheck & { at: number }) | undefined {
	for (let i = facts.length - 1; i >= 0; i--) {
		const f = facts[i] as ToolFacts;
		// 改过文件（或派出的子 agent 可能改过）以后没再检查：之前的结果说明不了现在
		if (f.changed.length > 0 || f.applied || f.counts.agents) return undefined;
		const check = f.command ? checkOf(f.command) : null;
		if (!check) continue;
		const { name, sole } = check;
		if (f.status === "ok" && !f.unsettled) return { name, passed: true, at: i };
		// 只认命令自己的退出码；超时、没跑起来的不算检查没通过
		if (f.status === "error" && f.counts.exitCode && sole)
			return { name, passed: false, at: i };
		return undefined;
	}
	return undefined;
}

/** 文件名；同一句里重名时带上一级目录。 */
export function fileNames(paths: readonly string[]): string[] {
	const parts = paths.map((p) => p.replace(/\/+$/, "").split("/"));
	const base = parts.map((p) => p.at(-1) ?? "");
	return parts.map((p, i) => {
		const name = base[i] as string;
		return base.indexOf(name) === base.lastIndexOf(name)
			? name
			: p.slice(-2).join("/");
	});
}

function named(paths: readonly string[]) {
	return { files: fileNames(paths).slice(0, NAMED), total: paths.length };
}

/** 各处改动的意图；没写意图的略过，文件都在改动卡里。 */
function deeds(facts: readonly ToolFacts[]): TurnLead | undefined {
	const volume = new Map<string, number>();
	for (const f of facts) {
		if (f.changed.length === 0 || !f.intent) continue;
		const lines = (f.counts.added ?? 0) + (f.counts.removed ?? 0);
		volume.set(f.intent, (volume.get(f.intent) ?? 0) + lines);
	}
	if (volume.size === 0) return undefined;
	const top = new Set(
		[...volume]
			.toSorted((a, b) => b[1] - a[1])
			.slice(0, NAMED)
			.map(([text]) => text),
	);
	const texts = [...volume.keys()].filter((text) => top.has(text));
	return {
		kind: "deeds",
		texts,
		total: volume.size,
		more: volume.size - texts.length,
	};
}

/** 只写已经做了的；正在做什么由输入框上方的状态行写。 */
export function summarizeTurn(
	facts: readonly ToolFacts[],
	{
		files,
		filesListed,
	}: {
		/** 实际改动过的文件（`ToolFactsSummary.files`）。 */
		files: readonly string[];
		/** 回答末尾的改动卡已经列出文件：这里只讲做了什么，不再写文件名。 */
		filesListed: boolean;
	},
): TurnSummary {
	const leads: TurnLead[] = [];
	const cut = facts.findLast((f) => f.status === "interrupted");
	const at = cut && (cut.intent ?? cut.command?.split("\n", 1)[0]);
	if (at) leads.push({ kind: "stopped", at });
	let agents = 0;
	let searches = 0;
	let commands = 0;
	const read = new Set<string>();
	for (const f of facts) {
		agents += f.counts.agents ?? 0;
		if (f.tool === "grep" || f.tool === "glob") searches++;
		if (f.command) commands++;
		if (f.read && f.status !== "error") read.add(f.read);
	}
	if (agents > 0) leads.push({ kind: "agents", count: agents });
	const only = facts.length === 1 ? facts[0]?.intent : undefined;
	const did = filesListed ? deeds(facts) : undefined;
	if (did) leads.push(did);
	// 改动没写意图（旧记录）时也不写文件名，免得和改动卡重复
	else if (files.length > 0) {
		if (!filesListed) leads.push({ kind: "edited", ...named(files) });
	} else if (leads.length === 0) {
		if (only) leads.push({ kind: "only", text: only });
		else {
			if (read.size > 0) leads.push({ kind: "read", ...named([...read]) });
			else if (searches > 0) leads.push({ kind: "searched", count: searches });
			if (commands > 0) leads.push({ kind: "ran", count: commands });
		}
	}
	const found = lastCheck(facts);
	if (!found) return { leads, recovered: false };
	const { at: index, ...check } = found;
	return {
		leads,
		check,
		recovered:
			check.passed && !facts.slice(index).some((f) => f.status === "error"),
	};
}
