/**
 * 图片标注副本（T28）：打码块在画布上是完全不透明的实色（读像素断言），撤销 / 重做按顺序回退与恢复，
 * 完成时导出的 PNG 副本里打码区域同样不透明、尺寸跟随裁剪。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { ImageAnnotator } from "./ImageAnnotator";
import type * as AnnotateLib from "./image-annotate";

const { load } = vi.hoisted(() => ({ load: vi.fn() }));
vi.mock("./image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));

const W = 120;
const H = 80;

/** 一张纯白的「原图」：jsdom 的画布可直接当 drawImage 的源。 */
function whiteImage() {
	const c = document.createElement("canvas");
	c.width = W;
	c.height = H;
	const ctx = c.getContext("2d");
	if (!ctx) throw new Error("no 2d canvas");
	ctx.fillStyle = "#ffffff";
	ctx.fillRect(0, 0, W, H);
	return { source: c, width: W, height: H };
}

function canvas(): HTMLCanvasElement {
	return screen.getByTestId("annotator-canvas") as HTMLCanvasElement;
}

/** 画布按 1:1 显示：客户端坐标 = 原图像素坐标。 */
function layoutOneToOne(el: HTMLCanvasElement) {
	vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
		left: 0,
		top: 0,
		right: el.width,
		bottom: el.height,
		width: el.width,
		height: el.height,
		x: 0,
		y: 0,
		toJSON: () => ({}),
	});
}

function drag(from: [number, number], to: [number, number]) {
	const el = canvas();
	layoutOneToOne(el);
	fireEvent.pointerDown(el, {
		button: 0,
		pointerId: 1,
		clientX: from[0],
		clientY: from[1],
	});
	fireEvent.pointerMove(el, { pointerId: 1, clientX: to[0], clientY: to[1] });
	fireEvent.pointerUp(el, { pointerId: 1, clientX: to[0], clientY: to[1] });
}

function pixel(el: HTMLCanvasElement, x: number, y: number): number[] {
	const ctx = el.getContext("2d");
	if (!ctx) throw new Error("no 2d canvas");
	return Array.from(ctx.getImageData(x, y, 1, 1).data);
}

function pick(tool: "crop" | "arrow" | "number" | "redact") {
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t(`imageAnnotator.tool.${tool}`) }),
	);
}

async function open(onDone = vi.fn(), onCancel = vi.fn()) {
	render(
		<ImageAnnotator
			src="blob:original"
			name="shot.jpg"
			origin="uploaded"
			canRedact
			onCancel={onCancel}
			onDone={onDone}
		/>,
	);
	await screen.findByTestId("annotator-canvas");
	return { onDone, onCancel };
}

const BLACK = [0, 0, 0, 255];
const WHITE = [255, 255, 255, 255];

describe("ImageAnnotator", () => {
	beforeEach(() => {
		load.mockReset();
		load.mockResolvedValue(whiteImage());
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("打码区域的像素是完全不透明的实色，框外不受影响", async () => {
		await open();
		pick("redact");
		drag([10, 10], [50, 40]);
		const el = canvas();
		expect(pixel(el, 10, 10)).toEqual(BLACK);
		expect(pixel(el, 30, 25)).toEqual(BLACK);
		expect(pixel(el, 49, 39)).toEqual(BLACK);
		expect(pixel(el, 60, 25)).toEqual(WHITE);
	});

	it("撤销按顺序回退、重做恢复；新操作清空重做", async () => {
		await open();
		pick("redact");
		drag([0, 0], [20, 20]);
		drag([60, 40], [90, 70]);
		const undo = screen.getByRole("button", {
			name: i18n.t("imageAnnotator.undo"),
		}) as HTMLButtonElement;
		const redo = screen.getByRole("button", {
			name: i18n.t("imageAnnotator.redo"),
		}) as HTMLButtonElement;
		expect(redo.disabled).toBe(true);
		fireEvent.click(undo);
		expect(pixel(canvas(), 70, 50)).toEqual(WHITE);
		expect(pixel(canvas(), 10, 10)).toEqual(BLACK);
		fireEvent.click(undo);
		expect(pixel(canvas(), 10, 10)).toEqual(WHITE);
		expect(undo.disabled).toBe(true);
		fireEvent.click(redo);
		expect(pixel(canvas(), 10, 10)).toEqual(BLACK);
		expect(pixel(canvas(), 70, 50)).toEqual(WHITE);
		// 新操作之后，被撤销的第二块不能再重做回来
		drag([100, 0], [119, 20]);
		expect(redo.disabled).toBe(true);
		expect(pixel(canvas(), 70, 50)).toEqual(WHITE);
	});

	it("完成：导出 PNG 副本，尺寸跟随裁剪、打码区域不透明", async () => {
		let exported: HTMLCanvasElement | null = null;
		const toBlob = HTMLCanvasElement.prototype.toBlob;
		vi.spyOn(HTMLCanvasElement.prototype, "toBlob").mockImplementation(
			function (this: HTMLCanvasElement, ...args) {
				exported = this;
				return toBlob.apply(this, args);
			},
		);
		const { onDone } = await open();
		pick("crop");
		drag([20, 10], [100, 70]);
		pick("redact");
		// 裁剪后画布左上角是原图 (20, 10)：客户端 (0, 0)–(30, 30) = 原图 (20, 10)–(50, 40)
		drag([0, 0], [30, 30]);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
		const file = onDone.mock.calls[0]?.[0] as File;
		expect(file.name).toBe("shot-annotated.png");
		expect(file.type).toBe("image/png");
		const out = exported as HTMLCanvasElement | null;
		if (!out) throw new Error("not exported");
		expect([out.width, out.height]).toEqual([80, 60]);
		expect(pixel(out, 0, 0)).toEqual(BLACK);
		expect(pixel(out, 29, 29)).toEqual(BLACK);
		expect(pixel(out, 40, 40)).toEqual(WHITE);
	});
});
