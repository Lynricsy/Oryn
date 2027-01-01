/** 提问卡里的图怎么点开：名字、翻着看的范围、SVG 与读不到的图。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it } from "vitest";
import { closePictures, picturesStore } from "../../state/viewing-pictures";
import { PictureViewerHost } from "../ui/PictureViewerHost";
import { QuestionBlock } from "./AskBody";
import { OptionMedia } from "./AskRich";

afterEach(closePictures);

const url = (name: string) => `https://pics.example/${name}.png`;

function draw(question: string, options: { label: string }[]) {
	const answers: unknown[] = [];
	render(
		<MemoryRouter>
			<QuestionBlock
				q={{ id: "q1", question, options }}
				value={{ selected: [], custom: "" }}
				onChange={(v) => answers.push(v)}
			/>
			<PictureViewerHost />
		</MemoryRouter>,
	);
	return answers;
}

/** jsdom 不载入图片：给出大小再报载入完。 */
function load(img: HTMLElement, width: number, height: number) {
	Object.defineProperty(img, "naturalWidth", { value: width });
	Object.defineProperty(img, "naturalHeight", { value: height });
	fireEvent.load(img);
}

it("一个选项两张图时标题带上各自的说明，各选项的图一起翻着看", async () => {
	const answers = draw("选哪个？", [
		{ label: `甲 ![改前](${url("a1")}) ![改后](${url("a2")})` },
		{ label: `乙 ![乙](${url("b1")})` },
	]);
	for (const img of screen.getAllByRole("img")) load(img, 1584, 990);
	fireEvent.click(screen.getByAltText("改后"));
	expect(picturesStore.getState().session).toMatchObject({
		index: 1,
		images: [
			{ caption: "甲 · 改前", src: url("a1") },
			{ caption: "甲 · 改后", src: url("a2") },
			{ caption: "乙", src: url("b1") },
		],
	});
	expect(
		await screen.findByRole("dialog", { name: "甲 · 改后" }),
	).toBeDefined();
	expect(answers).toEqual([]);
});

it("读不到的图没有放大按钮，也不在翻着看的图里", () => {
	draw("选哪个？", [
		{ label: `丙 ![丙](${url("c1")})` },
		{ label: `丁 ![丁](${url("c2")})` },
	]);
	load(screen.getByAltText("丙"), 780, 1688);
	fireEvent.error(screen.getByAltText("丁"));
	expect(screen.queryByRole("button", { name: "查看大图：丁" })).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: "查看大图：丙" }));
	expect(picturesStore.getState().session?.images).toHaveLength(1);
});

it("内联的 SVG 也能点开，按画布大小给出原图尺寸", () => {
	const svg = encodeURIComponent(
		'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 120"><rect width="9" height="9" fill="var(--fg)"/></svg>',
	);
	render(
		<OptionMedia
			media={[
				{
					kind: "image",
					src: `data:image/svg+xml,${svg}`,
					alt: "",
					option: "戊",
				},
			]}
		/>,
	);
	fireEvent.click(screen.getByRole("button", { name: "查看大图：戊" }));
	const src = picturesStore.getState().session?.images[0]?.src ?? "";
	const shown = decodeURIComponent(src);
	expect(shown).toMatch(/^data:image\/svg\+xml/);
	expect(shown).toContain('width="320" height="120"');
});
