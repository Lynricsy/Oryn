import { afterEach, expect, it } from "vitest";
import type { PreparedImage } from "./images";
import {
	clearInlineImages,
	keepInlineImages,
	keptInlineImage,
} from "./inline-image-cache";

const image = (data: string): PreparedImage => ({
	type: "image",
	data,
	mimeType: "image/png",
	width: 1,
	height: 1,
	inlineBytes: data.length,
	name: data,
});
const item = (key: string) => ({
	key,
	name: key,
	size: 1,
	local: true,
	image: image(key),
});

afterEach(clearInlineImages);

it("断网时发出的图离开输入框后仍留着数据，有结果之后才清掉", () => {
	const sending = new Set(["a"]);
	const referenced = (key: string) => sending.has(key);
	keepInlineImages("T", [item("a"), item("b")], referenced);
	keepInlineImages("T", [item("c")], referenced);
	expect(keptInlineImage("T", "a")?.data).toBe("a");
	expect(keptInlineImage("T", "b")).toBeUndefined();
	expect(keptInlineImage("T", "c")?.data).toBe("c");
	sending.clear();
	keepInlineImages("T", [], referenced);
	expect(keptInlineImage("T", "a")).toBeUndefined();
});
