/**
 * runner 上的目录路径（线上形式，同服务端 `internal/runnerpath`）：POSIX 为 `/a/b`，Windows 为正斜杠的 `C:/a/b`
 * 或 UNC `//srv/share/d`。只做输入的轻量规整，最终的规范化与校验在服务端；`lib/file-source.ts` 的同名助手只处理
 * orb 文件路径、不认盘符，这里不复用。
 */

/** 线上形式：trim、把 `\` 换成 `/`、去尾部 `/`；不是该系统上的绝对路径返回 null。`os` 取 runner 上报的 `os`。 */
export function normalizeRunnerPath(
	os: string | undefined,
	input: string,
): string | null {
	const s = input.trim().replace(/\\/g, "/");
	const abs =
		os === "windows" ? /^[A-Za-z]:\/|^\/\/[^/]/.test(s) : s.startsWith("/");
	if (!abs) return null;
	const trimmed = s.replace(/\/+$/, "");
	// 根目录本身（`/`、`C:/`）保留结尾的 `/`
	if (!trimmed) return "/";
	if (/^[A-Za-z]:$/.test(trimmed)) return `${trimmed}/`;
	return trimmed;
}

/** 最后一段；`C:/`、`/` 原样返回。 */
export function runnerBaseName(p: string): string {
	if (p === "/" || /^[A-Za-z]:\/$/.test(p)) return p;
	return p.replace(/\/+$/, "").split("/").pop() || p;
}
