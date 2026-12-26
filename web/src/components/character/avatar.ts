/** 小头像的静态 SVG：只有头，不带动作，表情只跟着几种要紧的状态变。 */
import { num } from "./curve";
import {
	type CharacterPack,
	type CharacterState,
	rigOf,
	SMALL_AVATAR,
} from "./format";
import { type Frame, headFrame } from "./frame";
import { colorVars, headMarkup } from "./markup";
import { type PoseNumbers, stillPose } from "./pose";

/** 不大于这个尺寸时描一圈细边：浅色角色不会融进底色。再大轮廓本来就清楚。 */
const EDGE_MAX = 40;
const EDGE_WIDTH = 0.7;
/** 占位的实例名，用时换成真的。 */
const ID = "__ch__";

const MOODS: Partial<Record<CharacterState, Partial<PoseNumbers>>> = {
	err: { mc: -1, br: 1, ba: 1 },
	done: { hap: 1, mo: 0.8 },
	wait: { mo: 0.5, br: 0.9, bh: 2 },
};

/** 把一帧写死进骨架里。 */
const freeze = (html: string, frame: Frame) =>
	html.replace(/ data-k="([^"]+)"/g, (_, key: string) =>
		Object.entries(frame[key] ?? {})
			.map(([k, v]) => (v ? ` ${k}="${v}"` : ""))
			.join(""),
	);

const PAINTED =
	/ (?:fill|stroke|stroke-width|stroke-linejoin|opacity|fill-opacity|stroke-opacity)="[^"]*"/g;
/**
 * 外轮廓的细边：同一批图形描粗、涂成一个颜色，垫在下面。不用滤镜：Safari 里 SVG 滤镜在小尺寸会糊。
 * `w` 是边宽（画布单位）。
 */
function edge(art: string, w: number): string {
	const body = art.replace(
		/<(g|path|ellipse|circle|rect|line|polyline|polygon)\b([^>]*?)(\/?)>/g,
		(_, tag: string, attrs: string, end: string) => {
			const val = (k: string) =>
				attrs.match(new RegExp(` ${k}="([^"]*)"`))?.[1];
			const hollow = val("fill") === "none" ? ' fill="none"' : "";
			const bare = attrs.replace(PAINTED, "");
			if (tag === "g") return `<g${bare}${hollow}>`;
			const stroke = val("stroke");
			const own =
				stroke && stroke !== "none" ? Number(val("stroke-width") ?? 1) : 0;
			return `<${tag}${bare}${hollow} stroke-width="${num(own + w * 2)}"${end}>`;
		},
	);
	return `<g class="ch-edge">${body}</g>`;
}

const cache = new WeakMap<CharacterPack, Map<string, string>>();

function build(pack: CharacterPack, size: number, mood: CharacterState) {
	const small = size <= SMALL_AVATAR ? pack.avatar?.small : undefined;
	const rig = rigOf(
		small ? { ...pack, parts: small.parts, face: small.face } : pack,
	);
	const [x, y, side] = small?.box ?? pack.avatar?.box ?? [76, -6, 188];
	const pose = { ...stillPose(rig, "idle"), ...MOODS[mood] };
	const { defs, art } = headMarkup(rig, ID);
	const drawn = freeze(art, headFrame(rig, pose));
	const line = size <= EDGE_MAX ? edge(drawn, (EDGE_WIDTH * side) / size) : "";
	return `<svg viewBox="${x} ${y} ${side} ${side}" width="100%" height="100%" style="display:block;${colorVars(rig, false)}">${defs}${line}${drawn}</svg>`;
}

/** `id` 每处不同，渐变才不会引用到别处（那处可能藏着）的定义。 */
export function avatarSvg(
	pack: CharacterPack,
	size: number,
	mood: CharacterState,
	id: string,
): string {
	let built = cache.get(pack);
	if (!built) {
		built = new Map();
		cache.set(pack, built);
	}
	const key = `${size}:${MOODS[mood] ? mood : "idle"}`;
	let svg = built.get(key);
	if (svg === undefined) {
		svg = build(pack, size, mood);
		built.set(key, svg);
	}
	return pack.gradients ? svg.replaceAll(ID, id) : svg;
}
