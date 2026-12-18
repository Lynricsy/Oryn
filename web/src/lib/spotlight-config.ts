import { type Document, isMap, isScalar, isSeq } from "yaml";

// Core spotlight/settings.ts 与 catalog 的 runtime/behavior.kdl。评分模型是专用接口的裸 ID。
export const SPOTLIGHT_MODELS = ["whiskers-latest", "whiskers-1.0.0"] as const;
export const SPOTLIGHT_THINKING = ["low", "med", "high", "max"] as const;
export const STENCIL_HOST = "cloud.stencil.so";
const ORIGIN = `https://${STENCIL_HOST}`;

export interface SpotlightOptions {
	tools: string;
	holdout: string;
	scoreFree: string;
	model: string;
	thinking: string;
	timeoutMs: string;
}

export const SPOTLIGHT_DEFAULTS: SpotlightOptions = {
	tools: "*",
	holdout: "0.05",
	scoreFree: "0.15",
	model: SPOTLIGHT_MODELS[0],
	thinking: "med",
	timeoutMs: "5000",
};

const PATHS = {
	tools: ["spotlight", "experiment", "tools"],
	holdout: ["spotlight", "experiment", "holdout"],
	scoreFree: ["spotlight", "experiment", "scoreFree"],
	model: ["spotlight", "model"],
	thinking: ["spotlight", "thinking"],
	timeoutMs: ["spotlight", "timeoutMs"],
	enabled: ["spotlight", "experiment", "enabled"],
} as const;

/** 只编辑普通映射。别名、锚点与合并键的改动可能连带修改另一项，交还配置文件编辑器。 */
function editable(doc: Document, path: string[]): boolean {
	if (doc.errors.length || doc.warnings.length) return false;
	let node: unknown = doc.contents;
	if (node === null) return true;
	for (const key of path) {
		if (!isMap(node) || node.anchor || node.has("<<")) return false;
		node = node.get(key, true);
		if (node === undefined) return true;
	}
	return isMap(node) && !node.anchor && !node.has("<<");
}

export interface SpotlightSettings {
	enabled: boolean;
	options: SpotlightOptions;
	customUrl: boolean;
	restricted: boolean;
}

export function readSpotlight(doc: Document): SpotlightSettings | null {
	if (!editable(doc, ["spotlight", "experiment"])) return null;
	const enabled = doc.getIn(PATHS.enabled);
	if (enabled !== undefined && typeof enabled !== "boolean") return null;
	const options = { ...SPOTLIGHT_DEFAULTS };
	for (const key of Object.keys(options) as (keyof SpotlightOptions)[]) {
		const value = doc.getIn(PATHS[key]);
		if (value === undefined) continue;
		if (key === "tools") {
			if (!isSeq(value)) return null;
			const tools: string[] = [];
			for (const item of value.items) {
				if (!isScalar(item) || typeof item.value !== "string") return null;
				tools.push(item.value.trim());
			}
			options.tools = tools.length ? tools.join(", ") : "[]";
		} else if (key === "model" || key === "thinking") {
			if (
				typeof value !== "string" ||
				!value.trim() ||
				value.includes("sk-omp-")
			)
				return null;
			if (
				key === "thinking" &&
				!SPOTLIGHT_THINKING.some((level) => level === value)
			)
				return null;
			options[key] = value;
		} else {
			if (typeof value !== "number") return null;
			options[key] = String(value);
		}
	}
	const url = doc.getIn(["spotlight", "url"]);
	return {
		enabled: enabled ?? false,
		options,
		customUrl: url !== undefined && url !== `${ORIGIN}/v1/spotlight`,
		restricted:
			doc.getIn(["models", "noSpotlight"]) === true ||
			doc.getIn(["models", "offline"]) === true,
	};
}

export function parseSpotlight(options: SpotlightOptions) {
	const tools =
		options.tools.trim() === "[]"
			? []
			: [...new Set(options.tools.split(/[,，]/).map((name) => name.trim()))];
	const timeoutMs = Number(options.timeoutMs);
	const errors = {
		tools: tools.some(
			(name) =>
				!name ||
				/\s/.test(name) ||
				(name.includes("*") && (name !== "*" || tools.length > 1)),
		),
		holdout: !validShare(options.holdout),
		scoreFree: !validShare(options.scoreFree),
		timeoutMs:
			!Number.isInteger(timeoutMs) ||
			timeoutMs <= 0 ||
			timeoutMs > 2_147_483_647,
	};
	return {
		errors,
		values: {
			tools,
			timeoutMs,
			holdout: Number(options.holdout),
			scoreFree: Number(options.scoreFree),
			model: options.model,
			thinking: options.thinking,
		},
	};
}

function validShare(text: string): boolean {
	const n = Number(text);
	return text.trim() !== "" && n >= 0 && n <= 1;
}

interface SpotlightValues {
	tools: string[];
	holdout: number;
	scoreFree: number;
	model: string;
	thinking: string;
	timeoutMs: number;
}

/** 只动用户改过的键，恢复默认时收掉空映射。保留其它实验参数和 spotlight.url。 */
export function writeSpotlight(
	doc: Document,
	changes: SpotlightValues | { enabled: boolean },
	baseline?: SpotlightOptions,
): void {
	const patch: Partial<SpotlightValues & { enabled: boolean }> = changes;
	for (const key of Object.keys(patch) as (keyof typeof patch)[]) {
		const value = patch[key];
		if (
			key !== "enabled" &&
			baseline &&
			baseline[key] ===
				(Array.isArray(value) ? value.join(", ") || "[]" : String(value))
		)
			continue;
		const path = PATHS[key];
		const isDefault =
			key === "enabled"
				? value === false
				: String(value) === SPOTLIGHT_DEFAULTS[key];
		if (isDefault) {
			if (!doc.deleteIn(path)) continue;
			for (let depth = path.length - 1; depth > 0; depth--) {
				const parent = path.slice(0, depth);
				const map = doc.getIn(parent);
				if (!isMap(map) || map.items.length) break;
				doc.deleteIn(parent);
			}
		} else {
			doc.setIn(path, Array.isArray(value) ? doc.createNode(value) : value);
		}
	}
}
