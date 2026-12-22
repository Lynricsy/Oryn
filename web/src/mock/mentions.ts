/**
 * mock 后端的 `get_mention_candidates`：模仿 Core 统一提及引擎的输出（`{value, label, description?, group}`），
 * 让调色板与占位在 mock 里能完整走一遍。规则（简化版 Core）：
 * - token 是 `@` 到光标的原文；`@m:` / `@chat:` / `@git:` / `@int:` / `@ssh:` / `@s:` 指明类别，帧里的 `lock` 也行；
 * - 裸 `@`（或 `lock: "files"`）只列文件；`@目录/` 列该目录的直接子项；
 * - 裸 `@查询` 不限类别：文件在前，其余类别各取前两条混排；
 * - 按查询子串过滤（label / value / description，不区分大小写）；
 * - 普通候选的 value 尾随一个空格，目录不带（同 Core）。
 *
 * 与真实 orb 对齐：chat 类为空（orb 上只有当前这一个 omp 会话，Web 的线程作用域改用线程索引）；integrations 类为空
 * （常见的 MCP 服务器只提供工具，Core 只列资源）。
 */

interface Candidate {
	value: string;
	label: string;
	description?: string;
	group: string;
}

const FILES: { path: string; dir?: boolean }[] = [
	{ path: "src", dir: true },
	{ path: "docs", dir: true },
	{ path: "README.md" },
	{ path: "package.json" },
	{ path: "src/components", dir: true },
	{ path: "src/app.ts" },
	{ path: "src/main.ts" },
	{ path: "src/util.ts" },
	{ path: "src/main.tsx" },
	{ path: "src/lib", dir: true },
	{ path: "src/lib/mentions.ts" },
	{ path: "src/lib/composer-glyphs.ts" },
	{ path: "src/components/Composer.tsx" },
	{ path: "docs/protocol.md" },
];

/** 模型：Core 的 label 是选择器，description 是显示名（带思考级别 / 速度）。 */
const MODELS: [selector: string, name: string][] = [
	["anthropic/claude-opus-5-5:high", "Claude Opus 5.5 · high"],
	["anthropic/claude-sonnet-5", "Claude Sonnet 5"],
	["openai/gpt-6.2", "GPT-6.2"],
	["google/gemini-4-pro", "Gemini 4 Pro"],
	["deepseek/deepseek-v4", "DeepSeek V4"],
	["moonshot/kimi-k3", "Kimi K3"],
];

const OTHERS: Candidate[] = [
	...MODELS.map(([selector, name]) => ({
		value: `^${selector} `,
		label: selector,
		description: name,
		group: "models",
	})),
	{
		value: "git://diff ",
		label: "Uncommitted changes",
		description: "4 files",
		group: "vcs",
	},
	{
		value: "git://branch/main ",
		label: "main",
		description: "current branch",
		group: "vcs",
	},
	{
		value: "git://branch/feat/composer-paste-mentions ",
		label: "feat/composer-paste-mentions",
		description: "branch",
		group: "vcs",
	},
	{
		value: "git://commit/abc1234 ",
		label: "abc1234",
		description: "fix: keep caret after paste",
		group: "vcs",
	},
	{
		value: "pr://12 ",
		label: "#12",
		description: "Fix login redirect loop",
		group: "vcs",
	},
	{
		value: "issue://34 ",
		label: "#34",
		description: "Mention palette overflows on narrow screens",
		group: "vcs",
	},
	{
		value: "ssh://nas/ ",
		label: "nas",
		description: "192.168.1.20",
		group: "ssh",
	},
	{
		value: "ssh://build-box/ ",
		label: "build-box",
		description: "ci@build.internal",
		group: "ssh",
	},
];

const NAMESPACE: Record<string, string> = {
	m: "models",
	chat: "chat",
	git: "vcs",
	int: "integrations",
	ssh: "ssh",
	s: "secrets",
};

const LINKED_FILES = [
	"README.md",
	"packages/coding-agent/src/modes/rpc/rpc-mode.ts",
	"packages/coding-agent/src/session/seq.ts",
];

function fileCandidate(path: string, dir?: boolean): Candidate {
	const slash = path.lastIndexOf("/");
	return {
		value: dir ? `@${path}/` : `@${path} `,
		label: `${path.slice(slash + 1)}${dir ? "/" : ""}`,
		description: path,
		group: "files",
	};
}

/** 关联仓库里的文件（`seedLinkedRepo`）：同 Core，标签带挂载名，插入相对工作目录的路径。 */
function linkedFiles(query: string, mounts: readonly string[]): Candidate[] {
	const q = query.toLowerCase();
	if (!q) return [];
	return mounts.flatMap((mount) =>
		LINKED_FILES.filter((f) => f.toLowerCase().includes(q)).map((f) => ({
			value: `@../linked/${mount}/${f} `,
			label: `${mount}/${f}`,
			group: "files",
		})),
	);
}

function files(query: string): Candidate[] {
	const slash = query.lastIndexOf("/");
	if (slash >= 0) {
		// `@src/li`：列 src 的直接子项，再按 `li` 过滤
		const dir = query.slice(0, slash);
		const rest = query.slice(slash + 1).toLowerCase();
		return FILES.filter((f) => {
			const at = f.path.lastIndexOf("/");
			return (
				at >= 0 &&
				f.path.slice(0, at) === dir &&
				f.path
					.slice(at + 1)
					.toLowerCase()
					.includes(rest)
			);
		}).map((f) => fileCandidate(f.path, f.dir));
	}
	const q = query.toLowerCase();
	return FILES.filter((f) =>
		q ? f.path.toLowerCase().includes(q) : !f.path.includes("/"),
	).map((f) => fileCandidate(f.path, f.dir));
}

function matches(c: Candidate, q: string): boolean {
	const needle = q.toLowerCase();
	return [c.label, c.value, c.description ?? ""].some((s) =>
		s.toLowerCase().includes(needle),
	);
}

export function mockMentionCandidates(
	token: string,
	lock?: string,
	mounts: readonly string[] = [],
): Candidate[] {
	if (!token.startsWith("@")) return [];
	let body = token.slice(1);
	let category = lock;
	const colon = body.indexOf(":");
	const ns =
		colon > 0 ? NAMESPACE[body.slice(0, colon).toLowerCase()] : undefined;
	if (ns) {
		category = ns;
		body = body.slice(colon + 1);
	}
	if (category === "secrets") return [];
	if (
		category === "files" ||
		(!category && body === "") ||
		body.includes("/")
	) {
		const q = body.replace(/^"/, "");
		return [...files(q), ...linkedFiles(q, mounts)];
	}
	if (category)
		return OTHERS.filter((c) => c.group === category && matches(c, body));
	// 不限类别：文件在前，其余类别各取前两条
	const mixed = files(body).slice(0, 6);
	const seen = new Map<string, number>();
	for (const c of OTHERS) {
		if (!matches(c, body)) continue;
		const n = seen.get(c.group) ?? 0;
		if (n >= 2) continue;
		seen.set(c.group, n + 1);
		mixed.push(c);
	}
	return mixed;
}
