/**
 * 聊天图片查看器的「标注副本」（T28）：线程页里把当前图片标注成副本、作为新附件放进这个线程的草稿（原图不动）；
 * 取消回到查看器、不加入任何文件；不在线程页时没有入口。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	resetComposerDrafts,
	takeComposerFiles,
} from "../../state/composer-drafts";
import type * as AnnotateLib from "../composer/image-annotate";
import { ImageViewer } from "./ImageViewer";

const { load } = vi.hoisted(() => ({ load: vi.fn() }));
vi.mock("../composer/image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000fa";

function whiteImage() {
	const c = document.createElement("canvas");
	c.width = 20;
	c.height = 10;
	const ctx = c.getContext("2d");
	if (!ctx) throw new Error("no 2d canvas");
	ctx.fillStyle = "#ffffff";
	ctx.fillRect(0, 0, 20, 10);
	return { source: c, width: 20, height: 10 };
}

function mount(path: string, onClose = vi.fn()) {
	render(
		<MemoryRouter initialEntries={[path]}>
			<Routes>
				<Route
					path="*"
					element={
						<ImageViewer
							src="/api/v1/threads/x/attachments/y/content"
							alt="chart"
							filename="chart.webp"
							onClose={onClose}
						/>
					}
				/>
				<Route
					path="t/:threadId"
					element={
						<ImageViewer
							src="/api/v1/threads/x/attachments/y/content"
							alt="chart"
							filename="chart.webp"
							onClose={onClose}
						/>
					}
				/>
			</Routes>
		</MemoryRouter>,
	);
	return onClose;
}

const annotateBtn = () =>
	screen.queryByRole("button", { name: i18n.t("imageAnnotator.copy") });

describe("聊天图片查看器的标注副本（T28）", () => {
	beforeEach(() => {
		load.mockReset();
		load.mockImplementation(() => Promise.resolve(whiteImage()));
		resetComposerDrafts();
		takeComposerFiles(A);
	});

	it("完成：副本作为新附件进入当前线程的草稿，查看器关闭", async () => {
		const onClose = mount(`/t/${A}`);
		fireEvent.click(annotateBtn() as HTMLElement);
		await screen.findByTestId("annotator-canvas");
		expect(load).toHaveBeenCalledWith(
			"/api/v1/threads/x/attachments/y/content",
		);
		expect(screen.getByTestId("annotator-origin").textContent).toBe(
			i18n.t("imageAnnotator.origin.chat"),
		);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
		const files = takeComposerFiles(A);
		expect(files.map((f) => [f.name, f.type])).toEqual([
			["chart-annotated.png", "image/png"],
		]);
	});

	it("取消：回到查看器，草稿里不多任何文件", async () => {
		const onClose = mount(`/t/${A}`);
		fireEvent.click(annotateBtn() as HTMLElement);
		await screen.findByTestId("annotator-canvas");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("common.cancel") }),
		);
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expect(annotateBtn()).not.toBeNull();
		expect(onClose).not.toHaveBeenCalled();
		expect(takeComposerFiles(A)).toEqual([]);
	});

	it("不在线程页：没有标注入口", () => {
		mount("/settings");
		expect(annotateBtn()).toBeNull();
	});
});
