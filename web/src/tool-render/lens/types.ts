/**
 * 命令透镜（T11）：把 bash 输出解析成结构化数据。每种格式一个纯函数解析器，按输出内容的特征识别，
 * 认不出时返回 null（卡片退回原文）。这里只放与渲染无关的数据形状。
 */

/** 输出里的源码位置；`path` 照原文（相对路径由渲染层按根目录 / 工作目录解析）。 */
export interface LensLocation {
	path: string;
	line?: number;
	column?: number;
	/** 只知道文件名、不知道它相对哪个目录（Go 测试日志）：只显示，不可点。 */
	unresolved?: boolean;
}

/** 一段失败片段：可引用到输入框。 */
export interface LensSnippet {
	/** 片段标题（测试名、诊断首行）。 */
	title: string;
	location?: LensLocation;
	/** 原文片段（多行）。 */
	text: string;
}

export interface TestCounts {
	passed: number;
	failed: number;
	skipped: number;
}

export type TestFormat = "go" | "vitest" | "bun" | "pytest" | "playwright";

export interface TestsLens {
	kind: "tests";
	format: TestFormat;
	/** 测试运行器自己打印的汇总行；没看到（被截断、或该格式没有汇总行）时为 null。 */
	summary: TestCounts | null;
	/** 按逐条结果行数出来的数目，只覆盖看得见的那部分输出。 */
	seen: TestCounts;
	failures: LensSnippet[];
	/** Go 的包级结果（`ok` / `FAIL` 行）。 */
	packages?: GoPackageResult[];
	/** 输出里写明的根目录（vitest 的 `RUN` 行、pytest 的 `rootdir:`），相对路径据此解析。 */
	root?: string;
}

export interface GoPackageResult {
	name: string;
	ok: boolean;
	/** 耗时、`(cached)`、`[build failed]` 等原文尾注。 */
	note: string;
}

export type DiagnosticFormat = "tsc" | "rust" | "eslint";

export interface Diagnostic extends LensSnippet {
	severity: "error" | "warning";
	/** 规则或错误码（`TS2322`、`E0308`、`no-console`）。 */
	code?: string;
	message: string;
}

export interface DiagnosticsLens {
	kind: "diagnostics";
	format: DiagnosticFormat;
	items: Diagnostic[];
	/** 工具自己的汇总行（`Found 2 errors`、`✖ 3 problems`、`could not compile … due to 2 previous errors`）。 */
	summary: { errors: number; warnings: number } | null;
}

export type GitChange =
	| "modified"
	| "added"
	| "deleted"
	| "renamed"
	| "copied"
	| "typechange"
	| "unmerged"
	| "untracked";

export type GitArea = "staged" | "unstaged" | "untracked" | "unmerged";

export interface GitStatusEntry {
	area: GitArea;
	change: GitChange;
	path: string;
	/** 改名 / 复制的原路径。 */
	from?: string;
}

export interface GitStatusLens {
	kind: "git-status";
	branch: string | null;
	upstream: string | null;
	ahead: number;
	behind: number;
	entries: GitStatusEntry[];
}

export interface GitCommit {
	hash: string;
	refs: string[];
	author?: string;
	date?: string;
	subject: string;
}

export interface GitLogLens {
	kind: "git-log";
	commits: GitCommit[];
}

export type Lens = TestsLens | DiagnosticsLens | GitStatusLens | GitLogLens;

/** 解析器：认不出这种格式时返回 null。`hint` 是命令的第一个词（只作提示）。 */
export type LensParser = (text: string, hint: string | null) => Lens | null;
