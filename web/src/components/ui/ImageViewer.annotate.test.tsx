/**
 * 聊天图片查看器的「标注副本」（T28）：线程页里把当前图片标注成副本、作为新附件放进这个线程的草稿（原图不动）；
 * 取消回到查看器、不加入任何文件；不在线程页时没有入口。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type { ChatImageOrigin } from "../../lib/chat-image-origin";
import { settleConfirm } from "../../lib/confirm";
import { ConversationThreadContext } from "../../lib/conversation-thread";
import {
	resetComposerDrafts,
	takeComposerFiles,
} from "../../state/composer-drafts";
import { resetWithheld } from "../../state/withheld";
import { FakeWithheld } from "../../test/withheld";
import type * as AnnotateLib from "../composer/image-annotate";
import { AnnotatorHost } from "./AnnotatorHost";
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
					path="space/:spaceId"
					element={
						<ConversationThreadContext.Provider value={A}>
							<ImageViewer
								src="/api/v1/threads/x/attachments/y/content"
								alt="chart"
								filename="chart.webp"
								onClose={onClose}
							/>
						</ConversationThreadContext.Provider>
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
			<AnnotatorHost />
		</MemoryRouter>,
	);
	return onClose;
}

const annotateBtn = () =>
	screen.queryByRole("button", { name: i18n.t("imageAnnotator.copy") });

describe("聊天图片查看器的标注副本（T28）", () => {
	let server: FakeWithheld;
	beforeEach(() => {
		resetWithheld();
		server = new FakeWithheld();
		server.stub();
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
		await waitFor(() => {
			settleConfirm(true);
			expect(onClose).toHaveBeenCalledTimes(1);
		});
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
		await waitFor(() => expect(annotateBtn()).not.toBeNull());
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		expect(onClose).not.toHaveBeenCalled();
		expect(takeComposerFiles(A)).toEqual([]);
	});

	it("Bot 主线、Space 对话：地址里没有线程 id，副本进给出的那条对话的草稿", async () => {
		const onClose = mount("/space/S-1");
		fireEvent.click(annotateBtn() as HTMLElement);
		await screen.findByTestId("annotator-canvas");
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await waitFor(() => {
			settleConfirm(true);
			expect(onClose).toHaveBeenCalledTimes(1);
		});
		expect(takeComposerFiles(A)).toHaveLength(1);
	});

	it("不在线程页：没有标注入口", () => {
		mount("/settings");
		expect(annotateBtn()).toBeNull();
	});

	it("聊天大图：副本带着它是哪个附件；分不清时带候选与图的内容", async () => {
		const SUM = "ab".repeat(32);
		const annotate = async (origin: ChatImageOrigin) => {
			const view = render(
				<MemoryRouter initialEntries={[`/t/${A}`]}>
					<Routes>
						<Route
							path="t/:threadId"
							element={
								<ImageViewer
									images={[
										{ src: `/api/v1/blobs/${SUM}`, alt: "图片 1", origin },
									]}
									onClose={() => undefined}
								/>
							}
						/>
					</Routes>
					<AnnotatorHost />
				</MemoryRouter>,
			);
			fireEvent.click(annotateBtn() as HTMLElement);
			const canvas = await screen.findByTestId("annotator-canvas");
			vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue(
				new DOMRect(0, 0, 20, 10),
			);
			fireEvent.pointerDown(canvas, { button: 0, clientX: 1, clientY: 1 });
			fireEvent.pointerUp(canvas, { button: 0, clientX: 15, clientY: 8 });
			fireEvent.click(
				screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
			);
			await waitFor(() => {
				settleConfirm(true);
				expect(takeComposerFiles(A)).toHaveLength(1);
			});
			view.unmount();
			const sent = server.derived.at(-1);
			return {
				origin: {
					refs: sent?.parents,
					redacted: sent?.redacted,
					image: sent?.image,
					near: sent?.near,
				},
			};
		};
		const known = await annotate({ id: "att_1" });
		expect(known.origin).toEqual({
			refs: ["att_1"],
			redacted: false,
			image: SUM,
			near: undefined,
		});
		const unsure = await annotate({ near: ["att_1", "att_2"] });
		expect(unsure.origin).toEqual({
			refs: [],
			redacted: false,
			image: SUM,
			near: ["att_1", "att_2"],
		});
	});
});
