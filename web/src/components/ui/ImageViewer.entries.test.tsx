/**
 * 能打开大图标注的每个入口（T28）：打码要拦得住原图，副本登记的来源就必须说得出它是谁——附件 / 文件库文件的 id，或图片内容的摘要
 * （服务端据此在附件、文件库、发出和没发出的消息里找全内容相同的，见 `internal/threads/lineage_content.go`）。
 * `ImageEntry` 加了新的一项、这里没写它怎样认来源，类型检查就不通过。
 */

import { createHash } from "node:crypto";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { settleConfirm } from "../../lib/confirm";
import { createImageUrl } from "../../lib/image-blob";
import {
	resetComposerDrafts,
	takeComposerFiles,
} from "../../state/composer-drafts";
import { resetWithheld } from "../../state/withheld";
import { FakeWithheld } from "../../test/withheld";
import type * as AnnotateLib from "../composer/image-annotate";
import { AnnotatorHost } from "./AnnotatorHost";
import {
	type ImageEntry,
	ImageViewer,
	type LightboxImage,
} from "./ImageViewer";

const { load } = vi.hoisted(() => ({ load: vi.fn() }));
vi.mock("../composer/image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000fb";
const SUM = "cd".repeat(32);
const RAW = "raw image bytes";
const RAW_SUM = createHash("sha256").update(RAW).digest("hex");
const DATA = `data:image/png;base64,${btoa(RAW)}`;
const ATT = "att_01ARZ3NDEKTSV4RRFFQ69G5FAV";
const AFL = "afl_01ARZ3NDEKTSV4RRFFQ69G5FAV";

type Source = Omit<LightboxImage, "alt">;
type Known = { refs?: string[]; image?: string };
/** `own`：入口自己接管标注；`none`：不在对话里，没有标注入口。 */
const ENTRIES: Record<ImageEntry, [Source, Known][] | "own" | "none"> = {
	composer: "own",
	share: "none",
	// 助手与 Space 对话的内联图片没有附件，排队时也还没有 blob 地址
	queue: [
		[{ src: DATA, origin: { near: [] } }, { image: RAW_SUM }],
		[
			{ src: `/api/v1/attachments/${ATT}/content?inline=true` },
			{ refs: [ATT] },
		],
	],
	message: [
		[{ src: `/api/v1/blobs/${SUM}`, origin: { near: [] } }, { image: SUM }],
		[{ src: `/api/v1/blobs/${SUM}`, origin: { id: ATT } }, { refs: [ATT] }],
	],
	messageAttachment: [
		[
			{ src: `/api/v1/attachments/${ATT}/content?inline=true` },
			{ refs: [ATT] },
		],
	],
	// 回复里贴出的工作区、文件库文件，和外面的图片
	markdown: [[{ src: "/files/shot.png" }, { image: RAW_SUM }]],
	tool: [
		[{ src: `/api/v1/blobs/${SUM}` }, { image: SUM }],
		[{ src: DATA }, { image: RAW_SUM }],
	],
	askForm: [[{ src: "/files/shot.png" }, { image: RAW_SUM }]],
	sessionTree: [[{ src: `/api/v1/blobs/${SUM}` }, { image: SUM }]],
	library: [
		[{ src: `/api/v1/assistant/files/${AFL}/content` }, { refs: [AFL] }],
	],
	filePreview: [[{ src: createImageUrl(new Blob([RAW])) }, { image: RAW_SUM }]],
	notebook: [[{ src: DATA }, { image: RAW_SUM }]],
	embed: [[{ src: "/files/shot.png" }, { image: RAW_SUM }]],
};

let server: FakeWithheld;

beforeEach(() => {
	resetWithheld();
	server = new FakeWithheld();
	const c = document.createElement("canvas");
	c.width = 20;
	c.height = 10;
	load.mockResolvedValue({ source: c, width: 20, height: 10 });
	resetComposerDrafts();
	takeComposerFiles(A);
	vi.spyOn(globalThis, "fetch").mockImplementation(
		async (req) =>
			(req instanceof Request ? await server.handle(req) : null) ??
			new Response(RAW, { headers: { "content-type": "image/png" } }),
	);
});

const cases = Object.entries(ENTRIES).flatMap(([entry, list]) =>
	typeof list === "string"
		? []
		: list.map(
				([source, known], i) =>
					[`${entry} ${i + 1}`, entry as ImageEntry, source, known] as const,
			),
);

async function redact(entry: ImageEntry, source: Source): Promise<void> {
	render(
		<MemoryRouter initialEntries={[`/t/${A}`]}>
			<Routes>
				<Route
					path="t/:threadId"
					element={
						<ImageViewer
							entry={entry}
							images={[{ alt: "图片 1", ...source }]}
							onClose={() => undefined}
						/>
					}
				/>
			</Routes>
			<AnnotatorHost />
		</MemoryRouter>,
	);
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("imageAnnotator.copy") }),
	);
	const canvas = await screen.findByTestId("annotator-canvas");
	vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue(
		new DOMRect(0, 0, 20, 10),
	);
	fireEvent.pointerDown(canvas, { button: 0, clientX: 1, clientY: 1 });
	fireEvent.pointerUp(canvas, { button: 0, clientX: 15, clientY: 8 });
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
	);
}

it.each(cases)("%s：打码副本说得出来源", async (_, entry, source, known) => {
	await redact(entry, source);
	await waitFor(() => expect(server.derived).toHaveLength(1));
	const sent = server.derived[0];
	expect(sent?.redacted).toBe(true);
	expect(sent?.parents).toEqual(known.refs ?? []);
	if (known.image) expect(sent?.image).toBe(known.image);
	await waitFor(() => {
		settleConfirm(true); // 假控制面认不到来源时会问
		expect(takeComposerFiles(A)).toHaveLength(1);
	});
});

it("读不到内容、又不知道是哪个附件：不算完成，标注留着", async () => {
	vi.mocked(fetch).mockRejectedValue(new TypeError("offline"));
	await redact("markdown", { src: "/files/shot.png" });
	expect(
		await screen.findByText(i18n.t("imageAnnotator.sourceUnreadable"), {
			exact: false,
		}),
	).toBeInTheDocument();
	expect(screen.getByTestId("annotator-canvas")).toBeInTheDocument();
	expect(takeComposerFiles(A)).toEqual([]);
});
