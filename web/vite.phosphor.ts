import type { Plugin } from "vite";

// `@phosphor-icons/react` 每个图标定义都打包了 6 套字重（bold/duotone/fill/light/regular/thin），
// 本项目 IconProps 仅允许 regular / bold / fill 三种，构建时剥离未用到的 duotone / light / thin（约省 55% 图标体积）。
const PHOSPHOR_KEEP = new Set(["regular", "bold", "fill"]);
const PHOSPHOR_DEF_RE = /@phosphor-icons\/react\/dist\/defs\/[^/]+\.es\.js$/;

function stripPhosphorDefs(code: string): string | null {
	const marker = "new Map([";
	const start = code.indexOf(marker);
	if (start === -1) return null;
	const listStart = start + marker.length;
	let i = listStart;
	const len = code.length;
	let depth = 1; // inside outer `[`
	let entryStart = -1;
	const kept: string[] = [];
	let removed = 0;

	while (i < len && depth > 0) {
		const ch = code[i];
		// Skip string literals
		if (ch === '"' || ch === "'" || ch === "`") {
			const q = ch;
			i++;
			while (i < len) {
				if (code[i] === "\\") {
					i += 2;
					continue;
				}
				if (code[i] === q) {
					i++;
					break;
				}
				i++;
			}
			continue;
		}
		// Skip line / block comments
		if (ch === "/" && code[i + 1] === "/") {
			i += 2;
			while (i < len && code[i] !== "\n") i++;
			continue;
		}
		if (ch === "/" && code[i + 1] === "*") {
			i += 2;
			while (i < len && !(code[i] === "*" && code[i + 1] === "/")) i++;
			i += 2;
			continue;
		}
		if (ch === "[" || ch === "(" || ch === "{") {
			if (depth === 1 && ch === "[") entryStart = i;
			depth++;
		} else if (ch === "]" || ch === ")" || ch === "}") {
			depth--;
			if (depth === 1 && ch === "]" && entryStart !== -1) {
				const entry = code.slice(entryStart, i + 1);
				const key = /^\[\s*["']([a-z]+)["']\s*,/.exec(entry)?.[1];
				if (key && !PHOSPHOR_KEEP.has(key)) removed++;
				else kept.push(entry);
				entryStart = -1;
			} else if (depth === 0) {
				break;
			}
		}
		i++;
	}
	if (depth !== 0 || removed === 0) return null;
	return `${code.slice(0, listStart)}\n${kept.join(",\n")}\n${code.slice(i)}`;
}

export function stripUnusedPhosphorWeights(): Plugin {
	return {
		name: "oryn-strip-phosphor-weights",
		transform(code, id) {
			if (!PHOSPHOR_DEF_RE.test(id)) return null;
			const out = stripPhosphorDefs(code);
			return out ? { code: out, map: null } : null;
		},
	};
}
