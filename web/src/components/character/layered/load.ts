/** 取角色的图片。每张只取一次，同一个角色在几处出现时共用。 */
import type { LayeredPack, LayerPart } from "./format";
import { PROPS } from "./props";

export type Images = ReadonlyMap<string, HTMLImageElement>;

/** 矢量部件按画布的几倍画成图。图片部件由制作时定。 */
const DETAIL = 3.2;
/** 只收本包内的图片：写在包里的，或本站接口给的。 */
export const isOwnImage = (src: string) =>
	/^(?:data:image\/(?:webp|png);base64,|\/api\/)/.test(src);

function sourceOf({ img, svg = "", box }: LayerPart): string {
	if (img !== undefined) {
		if (!isOwnImage(img)) throw new Error("角色图片不在本包内");
		return img;
	}
	const [x, y, w, h] = box;
	// 当图片加载：浏览器不执行里面的脚本，也不去取外链
	return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="${x} ${y} ${w} ${h}" width="${Math.ceil(w * DETAIL)}" height="${Math.ceil(h * DETAIL)}">${svg}</svg>`,
	)}`;
}

async function loadAll(parts: Readonly<Record<string, LayerPart>>) {
	return Promise.all(
		Object.entries(parts).map(async ([id, part]) => {
			const image = new Image();
			image.src = sourceOf(part);
			await image.decode();
			return [id, image] as const;
		}),
	);
}

const packs = new WeakMap<LayeredPack, Promise<Images>>();
let props: ReturnType<typeof loadAll> | undefined;

export function imagesOf(pack: LayeredPack): Promise<Images> {
	let found = packs.get(pack);
	if (!found) {
		props ??= loadAll(PROPS).catch((e: unknown) => {
			// 下一个角色再试
			props = undefined;
			throw e;
		});
		found = Promise.all([props, loadAll(pack.parts)]).then(
			([shared, own]) => new Map([...shared, ...own]),
		);
		packs.set(pack, found);
		// 这次没取到的，下次再试
		found.catch(() => packs.delete(pack));
	}
	return found;
}
