/**
 * 聊天图片标注器的宿主（T28）：打开它的那一行、那张卡片不见了，画的内容还在；副本、登记只属于打开时的那条对话；
 * 离开前先确认；放不回去时标注留着、可以另存。
 */
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import {
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useNavigate,
	useParams,
} from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import {
	resetComposerDrafts,
	takeComposerFiles,
} from "../../state/composer-drafts";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { resetWithheld } from "../../state/withheld";
import { queryWrapper } from "../../test/query";
import { FakeWithheld } from "../../test/withheld";
import type * as AnnotateLib from "../composer/image-annotate";
import { LeaveGuard } from "../layout/LeaveGuard";
import { QueueBar } from "../thread/QueueBar";
import { AnnotatorHost } from "./AnnotatorHost";
import { ImageViewer } from "./ImageViewer";

const { load } = vi.hoisted(() => ({ load: vi.fn() }));
vi.mock("../composer/image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: load,
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000fd";
const B = "T-0193a1b2-0000-7000-8000-0000000000fe";

let server: FakeWithheld;
let go: NavigateFunction;

beforeEach(() => {
	resetThreadStores();
	resetComposerDrafts();
	resetWithheld();
	server = new FakeWithheld();
	server.stub();
	settleConfirm(false);
	toastsStore.setState({ toasts: [] });
	const c = document.createElement("canvas");
	c.width = 20;
	c.height = 10;
	load.mockResolvedValue({ source: c, width: 20, height: 10 });
});

const frame = (f: { type: string } & Record<string, unknown>) =>
	act(() =>
		getThreadStore(A)
			.getState()
			.apply([{ type: "frame", frame: f }]),
	);
const queue = (...ids: string[]) =>
	frame({
		type: "queue_update",
		steering: ids.map((id) => ({
			id,
			text: "看这张",
			editable: true,
			timestamp: 1,
			images: [{ type: "image", mimeType: "image/png", data: btoa("raw") }],
		})),
		followUp: [],
	});

function Page() {
	const { threadId = "" } = useParams();
	return <QueueBar threadId={threadId} />;
}
function Nav() {
	go = useNavigate();
	return null;
}

/** 在 A 的排队条里点开图、画一处箭头。 */
async function draw() {
	queue("s1");
	render(
		<MemoryRouter initialEntries={[`/t/${A}`]}>
			<LeaveGuard>
				<Nav />
				<Routes>
					<Route path="t/:threadId" element={<Page />} />
				</Routes>
				<AnnotatorHost />
			</LeaveGuard>
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);
	fireEvent.click(screen.getByRole("button", { name: /排队中/ }));
	fireEvent.click(screen.getByRole("button", { name: /打开图片 1/ }));
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("imageAnnotator.copy") }),
	);
	const canvas = await screen.findByTestId("annotator-canvas");
	vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue(
		new DOMRect(0, 0, 20, 10),
	);
	fireEvent.pointerDown(canvas, { button: 0, clientX: 1, clientY: 1 });
	fireEvent.pointerUp(canvas, { button: 0, clientX: 15, clientY: 8 });
	return canvas;
}
const done = () =>
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
	);
const notice = () => screen.queryByTestId("annotator-notice")?.textContent;
const toasts = () =>
	toastsStore
		.getState()
		.toasts.map((x) => x.text)
		.join("|");

it("画到一半被读走：画的内容还在，写明已经送达；完成后副本进草稿", async () => {
	const canvas = await draw();
	queue();
	expect(notice()).toBe(i18n.t("imageAnnotator.fate.unknown"));
	frame({
		type: "message_start",
		message: { role: "user", content: "看这张", timestamp: 2 },
	});
	expect(canvas).toBeInTheDocument();
	expect(notice()).toBe(i18n.t("imageAnnotator.fate.delivered"));
	done();
	await waitFor(() => {
		settleConfirm(true);
		expect(takeComposerFiles(A)).toHaveLength(1);
	});
	expect(server.derived).toHaveLength(1);
	expect(server.derived[0]?.redacted).toBe(false);
	expect(toasts()).toContain(i18n.t("imageAnnotator.added"));
});

it("在别处移走、换了 id：画的内容还在，说法跟着变", async () => {
	const canvas = await draw();
	queue("s9");
	expect(notice()).toBeUndefined();
	queue();
	frame({ type: "queue_removed", queueIds: ["s9"] });
	expect(notice()).toBe(i18n.t("imageAnnotator.fate.removed"));
	expect(canvas).toBeInTheDocument();
});

it("切到别的对话先确认：留下就接着画，放弃后两边草稿都不变", async () => {
	const canvas = await draw();
	act(() => void go(`/t/${B}`));
	expect(confirmStore.getState().pending).not.toBeNull();
	await act(async () => settleConfirm(false));
	expect(canvas).toBeInTheDocument();
	act(() => void go(`/t/${B}`));
	await act(async () => settleConfirm(true));
	expect(screen.queryByTestId("annotator-canvas")).toBeNull();
	expect(takeComposerFiles(A)).toEqual([]);
	expect(takeComposerFiles(B)).toEqual([]);
	expect(server.derived).toEqual([]);
});

it("正在存的时候切走：登记与副本都归原来那条", async () => {
	await draw();
	let open = () => {};
	server.gate = new Promise((r) => {
		open = r;
	});
	done();
	await waitFor(() =>
		expect(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.done") }),
		).toHaveAttribute("aria-busy", "true"),
	);
	act(() => void go(`/t/${B}`));
	await act(async () => settleConfirm(true));
	open();
	await waitFor(() => {
		settleConfirm(true);
		expect(takeComposerFiles(A)).toHaveLength(1);
	});
	expect(takeComposerFiles(B)).toEqual([]);
	expect(server.derived).toHaveLength(1);
});

it("存不上：不算完成，标注留着，可以下载", async () => {
	const canvas = await draw();
	server.offline = true;
	done();
	expect(
		await screen.findByRole("button", {
			name: i18n.t("imageAnnotator.download"),
		}),
	).toBeVisible();
	expect(canvas).toBeInTheDocument();
	expect(takeComposerFiles(A)).toEqual([]);
});

it("打开它的地方整个没了（卡片消失、转录行重建）：画的内容还在，完成照常", async () => {
	const { container } = render(
		<MemoryRouter initialEntries={[`/t/${A}`]}>
			<Nav />
			<AnnotatorHost />
			<Routes>
				<Route
					path="t/:threadId"
					element={
						<ImageViewer
							src={`data:image/png;base64,${btoa("raw")}`}
							alt="图"
							onClose={() => undefined}
						/>
					}
				/>
				<Route path="t/:threadId/files" element={null} />
			</Routes>
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("imageAnnotator.copy") }),
	);
	const canvas = await screen.findByTestId("annotator-canvas");
	act(() => void go(`/t/${A}/files`));
	expect(container).toBeEmptyDOMElement();
	expect(canvas).toBeInTheDocument();
	done();
	await waitFor(() => {
		settleConfirm(true);
		expect(takeComposerFiles(A)).toHaveLength(1);
	});
});

it.each([
	["archived", "imageAnnotator.threadArchived"],
	["gone", "imageAnnotator.threadGone"],
] as const)(
	"对话已经%s：副本不放进别处，说明原因、可以下载",
	async (state, why) => {
		const canvas = await draw();
		if (state === "archived")
			act(() =>
				indexStore.setState({
					threads: { [A]: { id: A, archivedAt: 1 } as Schemas["Thread"] },
				}),
			);
		else
			vi.stubGlobal(
				"fetch",
				vi.fn(async () =>
					Response.json(
						{ code: "not_found", message: "gone" },
						{ status: 404 },
					),
				),
			);
		done();
		await waitFor(() => {
			settleConfirm(true);
			expect(screen.getByText(i18n.t(why))).toBeVisible();
		});
		expect(
			screen.getByRole("button", { name: i18n.t("imageAnnotator.download") }),
		).toBeVisible();
		expect(canvas).toBeInTheDocument();
		expect(takeComposerFiles(A)).toEqual([]);
		indexStore.setState({ threads: {} });
	},
);
