/**
 * 输入框以外能打开大图标注的入口（T28）：图已经发出、或不在待发内容里，打码收不回来，所以都没有「打码」，只能裁剪、画箭头和
 * 编号，并写明要在发送前于输入框里打码。查看器缺省就是这样：新加的入口不用做什么也没有打码。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { takeComposerFiles } from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { resetWithheld } from "../../state/withheld";
import { FakeWithheld } from "../../test/withheld";
import { ResultImages } from "../../tool-render/parts";
import type * as AnnotateLib from "../composer/image-annotate";
import NotebookPreview from "../files/preview/NotebookPreview";
import { Markdown } from "../markdown/Markdown";
import { AskFormBody } from "../thread/AskFormView";
import { QueueBar } from "../thread/QueueBar";
import { TranscriptContext } from "../transcript/context";
import { AttachmentChips, MessageView } from "../transcript/MessageView";
import { AnnotatorHost } from "./AnnotatorHost";
import { ImageViewer } from "./ImageViewer";
import { PictureViewerHost } from "./PictureViewerHost";

const { load } = vi.hoisted(() => ({ load: vi.fn() }));
vi.mock("../composer/image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000fd";
const ATT = "att_01ARZ3NDEKTSV4RRFFQ69G5FAV";
const PNG =
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";
const image = { type: "image", mimeType: "image/png", data: PNG };

/** 入口 → 挂上它；大图由入口自己的按钮打开。 */
const ENTRIES: Record<string, () => ReactNode> = {
	"查看器本身（文件预览、嵌入、文件库、附件面板都直接用它）": () => (
		<ImageViewer
			src={`data:image/png;base64,${PNG}`}
			alt="x"
			onClose={() => undefined}
		/>
	),
	排队条: () => <QueueBar threadId={A} />,
	消息大图: () => (
		<TranscriptContext.Provider
			value={{
				threadId: A,
				toolResults: new Map(),
				liveTools: {},
				subagents: {},
				openSubagent: vi.fn(),
				forkFrom: vi.fn(),
				rewindTo: vi.fn(),
				labelEntry: vi.fn(),
				readOnly: true,
			}}
		>
			<MessageView
				message={{ role: "user", content: [image], timestamp: 1 }}
				live={false}
			/>
		</TranscriptContext.Provider>
	),
	消息附件: () => (
		<AttachmentChips
			attachments={[
				{
					id: ATT,
					path: "/x/shot.png",
					name: "shot.png",
					mime: "image/png",
					size: 1,
				},
			]}
		/>
	),
	回复里的图: () => <Markdown text={`![x](https://example.com/a.png)`} />,
	工具结果: () => <ResultImages result={{ content: [image] }} />,
	提问卡: () => (
		<AskFormBody
			threadId={A}
			req={{
				type: "extension_ui_request",
				id: "f1",
				method: "form",
				html: `<form><img src="data:image/png;base64,${PNG}" alt="a"><fieldset><legend>选</legend><label><input type="radio" name="v" value="1"> 1</label></fieldset></form>`,
			}}
			answer={vi.fn()}
		/>
	),
	笔记本: () => (
		<NotebookPreview
			path="/r/a.ipynb"
			text={JSON.stringify({
				nbformat: 4,
				cells: [
					{
						cell_type: "code",
						source: "",
						outputs: [
							{ output_type: "display_data", data: { "image/png": PNG } },
						],
					},
				],
			})}
		/>
	),
};

beforeEach(() => {
	resetWithheld();
	new FakeWithheld().stub();
	resetThreadStores();
	takeComposerFiles(A);
	getThreadStore(A)
		.getState()
		.apply([
			{
				type: "frame",
				frame: {
					type: "queue_update",
					steering: [
						{
							id: "s1",
							text: "看",
							editable: true,
							timestamp: 1,
							images: [image],
						},
					],
					followUp: [],
				},
			},
		]);
	const c = document.createElement("canvas");
	c.width = 20;
	c.height = 10;
	load.mockResolvedValue({ source: c, width: 20, height: 10 });
});

it.each(Object.entries(ENTRIES))(
	"%s：没有打码，写明原因；箭头副本照样放进输入框",
	async (_, entry) => {
		const { container } = render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter initialEntries={[`/t/${A}`]}>
					<Routes>
						<Route path="t/:threadId" element={entry()} />
					</Routes>
					<AnnotatorHost />
					<PictureViewerHost />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		const copy = () =>
			screen.queryByRole("button", { name: i18n.t("imageAnnotator.copy") });
		// 排队条平时一行，点开才有图
		const queued = screen.queryByRole("button", { name: /排队中/ });
		if (queued) fireEvent.click(queued);
		if (!copy()) {
			const img = await waitFor(() => {
				const el = container.querySelector("img");
				if (!el) throw new Error("没有图");
				return el;
			});
			fireEvent.load(img);
			fireEvent.click(img);
		}
		fireEvent.click(
			await waitFor(() => copy() ?? Promise.reject(new Error("没有标注入口"))),
		);
		const canvas = await screen.findByTestId("annotator-canvas");
		for (const [tool, there] of [
			["crop", 1],
			["arrow", 1],
			["number", 1],
			["redact", 0],
		] as const)
			expect(
				screen.queryAllByRole("button", {
					name: i18n.t(`imageAnnotator.tool.${tool}`),
				}),
				tool,
			).toHaveLength(there);
		expect(screen.getByTestId("annotator-no-redact").textContent).toBe(
			i18n.t("imageAnnotator.noRedact"),
		);
		vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 20, 10),
		);
		fireEvent.pointerDown(canvas, { button: 0, clientX: 1, clientY: 1 });
		fireEvent.pointerUp(canvas, { button: 0, clientX: 15, clientY: 8 });
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		);
		await waitFor(() => expect(takeComposerFiles(A)).toHaveLength(1));
	},
);
