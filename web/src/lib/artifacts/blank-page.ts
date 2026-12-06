/**
 * 画布新画框在 agent 写内容之前的空白页。纯数据模块，不依赖界面组件：mock 后端（以及在 bun 里直接导入 mock 的截图 /
 * 验收脚本）也用它，不能经由画框组件把整棵组件树带进来。
 */
import type { ArtifactDetail } from "../../api/artifact-queries";

/** 新画框的空白页（与 internal/artifacts/live.go 的 BlankPage 逐字节相同）。 */
export const BLANK_PAGE =
	'<!doctype html>\n<html>\n<head>\n<meta charset="utf-8">\n</head>\n<body></body>\n</html>\n';
const BLANK_BYTES = new TextEncoder().encode(BLANK_PAGE).byteLength;

let blankSha: string | null = null;
// 安全上下文才有 crypto.subtle；没有时只按大小判断
if (typeof crypto !== "undefined" && crypto.subtle)
	void crypto.subtle
		.digest("SHA-256", new TextEncoder().encode(BLANK_PAGE))
		.then((d) => {
			blankSha = Array.from(new Uint8Array(d), (b) =>
				b.toString(16).padStart(2, "0"),
			).join("");
		})
		.catch(() => undefined);

/** 文件是不是空白页（agent 还没写内容的画框）。 */
export function isBlankPage(f: ArtifactDetail["files"][number]): boolean {
	return f.size === BLANK_BYTES && (blankSha === null || f.sha256 === blankSha);
}
