/** `/intake`：按 `?pwa=` 取回 SW 存下的分享交给落点选择页并回首页；`lost=1` 或取不回时提示重新分享。 */
import { render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { shareIntakeStore } from "../state/share-intake";
import { FakeResponse, fakeCaches } from "../test/intake-cache";
import { IntakePage } from "./IntakePage";

function Where() {
	return <p data-testid="where">{useLocation().pathname}</p>;
}

function mount(entry: string) {
	render(
		<MemoryRouter initialEntries={[entry]}>
			<Routes>
				<Route path="/intake" element={<IntakePage />} />
				<Route path="/" element={<Where />} />
			</Routes>
		</MemoryRouter>,
	);
}

/** 照 sw.js 的存法放一份分享：存了 1 个文件，另有 1 个超出个数上限没存。 */
async function stash(id: string) {
	const caches = fakeCaches();
	const c = await caches.open("oryn-intake");
	const base = `${location.origin}/__oryn_intake/${id}/`;
	await c.put(
		`${base}0`,
		new FakeResponse(new File(["hi"], "x", { type: "text/plain" }), {
			headers: { "x-oryn-name": encodeURIComponent("笔记.txt") },
		}),
	);
	await c.put(
		`${base}meta`,
		new FakeResponse(
			JSON.stringify({
				createdAt: Date.now(),
				title: "标题",
				text: "",
				url: "https://example.com/a",
				files: 1,
				dropped: ["多出来的.png"],
			}),
		),
	);
	vi.stubGlobal("caches", caches);
}

beforeEach(() => shareIntakeStore.setState({ pending: null }));
afterEach(() => {
	vi.unstubAllGlobals();
	shareIntakeStore.setState({ pending: null });
});

describe("IntakePage", () => {
	it("取回分享：文字（标题与网址各一段）、文件与超出上限的文件交给选择页，替换到首页", async () => {
		await stash("page-share-1");
		mount("/intake?pwa=page-share-1");
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/"),
		);
		const src = shareIntakeStore.getState().pending;
		expect(src).toMatchObject({
			source: "share",
			text: "标题\n\nhttps://example.com/a",
			files: [{ name: "笔记.txt", mime: "text/plain", size: 2 }],
			rejected: [{ name: "多出来的.png", reason: "too_many" }],
		});
	});

	it("lost=1 或取不回（已取走、被清理）：提示回原来的 App 再分享，不交给选择页", async () => {
		vi.stubGlobal("caches", fakeCaches());
		mount("/intake?lost=1");
		expect(screen.getByText(i18n.t("intake.lostTitle"))).toBeInTheDocument();
		mount("/intake?pwa=gone-share-1");
		await waitFor(() =>
			expect(screen.getAllByText(i18n.t("intake.lostTitle"))).toHaveLength(2),
		);
		expect(shareIntakeStore.getState().pending).toBeNull();
	});
});
