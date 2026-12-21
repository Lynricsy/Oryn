import type { Schemas } from "../api/client";

const encoder = new TextEncoder();

function invalid(message: string): Response {
	return Response.json({ code: "invalid_request", message }, { status: 400 });
}

/** 仅供浏览器内 mock：用 JS 正则模拟两种引擎，文件名均相对搜索根。 */
export function searchContents(
	req: Request,
	params: URLSearchParams,
	files: Iterable<[string, string]>,
	// 镜像只有文件快照，靠文件前缀判断目录是否存在；工作区已在文件树中校验并筛过目录。
	dir = "",
): Response {
	req.signal.throwIfAborted();
	const q = params.get("q");
	if (
		!q ||
		q.includes("\0") ||
		/[\r\n]/.test(q) ||
		(q.length > 4096 && [...q].length > 4096)
	)
		return invalid("q 必须为非空单行文本，至多 4096 个字符");
	const raw = params.get("limit") ?? "200";
	if (!/^\d+$/.test(raw) || Number(raw) < 1)
		return invalid("limit 必须是正整数");
	const limit = Math.min(Number(raw), 1000);
	const regex = params.get("regex") ?? "false";
	const sensitive = params.get("case") ?? "false";
	const bool = /^(?:true|True|TRUE|false|False|FALSE|[tTfF01])$/;
	if (!bool.test(regex) || !bool.test(sensitive))
		return invalid("regex 和 case 必须是布尔值");
	const enabled = /^[tT1]/;
	const pattern = enabled.test(regex)
		? q
		: q.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
	let re: RegExp;
	try {
		re = new RegExp(pattern, enabled.test(sensitive) ? "u" : "iu");
	} catch {
		return invalid("正则表达式无效");
	}

	const result: Schemas["ContentSearchResult"] = {
		files: [],
		truncated: false,
	};
	let count = 0;
	const prefix = dir ? `${dir}/` : "";
	let foundDir = !dir;
	for (const [path, body] of files) {
		if (!path.startsWith(prefix)) continue;
		foundDir = true;
		const matches: Schemas["ContentSearchMatch"][] = [];
		// 逐行处理，不为大日志分配整份行数组，也不把结尾的换行算作额外空行。
		let start = 0;
		for (let line = 1; start < body.length; line++) {
			const nl = body.indexOf("\n", start);
			const end = nl < 0 ? body.length : nl;
			const text = body.slice(start, body[end - 1] === "\r" ? end - 1 : end);
			start = end + 1;
			const index = text.search(re);
			if (index < 0) continue;
			if (count === limit) {
				result.truncated = true;
				return Response.json(result);
			}
			if (!matches.length) result.files.push({ path, matches });
			matches.push({
				line,
				col: 1 + encoder.encode(text.slice(0, index)).length,
				text: text.length > 400 ? (text.match(/^.{0,400}/su)?.[0] ?? "") : text,
			});
			count++;
		}
	}
	if (!foundDir)
		return Response.json(
			{ code: "path_not_found", message: "目录不存在" },
			{ status: 404 },
		);
	return Response.json(result);
}
