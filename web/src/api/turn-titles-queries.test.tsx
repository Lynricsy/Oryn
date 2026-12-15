/**
 * 主线回合标题的对账：WS `main.turn_title` 把那一条就地并进该主线的缓存（同一回合替换、按回合时间从新到旧插入，不重拉）；
 * 没打开过的主线不建缓存；重连（null）让全部回合标题查询失效；读缓存的 `useMainTurnTitles` 随之更新。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
	type MainTurnTitle,
	type MainTurnTitlePage,
	type TurnTitlesSyncClient,
	turnTitlesKey,
	useMainTurnTitles,
	useRealtimeTurnTitlesSync,
} from "./turn-titles-queries";

function fakeClient() {
	const subs = new Set<
		(threadId: string | null, title: MainTurnTitle | null) => void
	>();
	const client: TurnTitlesSyncClient = {
		onMainTurnTitle: (cb) => {
			subs.add(cb);
			return () => subs.delete(cb);
		},
	};
	return {
		client,
		emit: (threadId: string | null, title: MainTurnTitle | null) => {
			for (const cb of subs) cb(threadId, title);
		},
	};
}

const title = (id: string, turnAt: number, text: string): MainTurnTitle => ({
	turnEntryId: id,
	turnAt,
	title: text,
	summary: `${text}的结果`,
	updatedAt: turnAt,
});

function Probe({ client }: { client: TurnTitlesSyncClient }) {
	useRealtimeTurnTitlesSync(client);
	// enabled = false：只读缓存（不拉取、不补生成）
	const titles = useMainTurnTitles("T-main", false);
	return (
		<p data-testid="titles">
			{titles ? [...titles.values()].map((t) => t.title).join("|") : "none"}
		</p>
	);
}

function setup() {
	const qc = new QueryClient();
	qc.setQueryData<MainTurnTitlePage>(turnTitlesKey("T-main"), {
		items: [title("e3", 3000, "三"), title("e1", 1000, "一")],
	});
	const f = fakeClient();
	render(
		<QueryClientProvider client={qc}>
			<Probe client={f.client} />
		</QueryClientProvider>,
	);
	return { qc, ...f };
}

describe("useRealtimeTurnTitlesSync", () => {
	it("main.turn_title 就地并进缓存：按回合时间插入、同一回合替换，读缓存的 hook 随之更新", async () => {
		const { qc, emit } = setup();
		await waitFor(() =>
			expect(screen.getByTestId("titles").textContent).toBe("三|一"),
		);
		act(() => emit("T-main", title("e2", 2000, "二")));
		expect(
			qc
				.getQueryData<MainTurnTitlePage>(turnTitlesKey("T-main"))
				?.items.map((t) => t.turnEntryId),
		).toEqual(["e3", "e2", "e1"]);
		await waitFor(() =>
			expect(screen.getByTestId("titles").textContent).toBe("三|二|一"),
		);
		act(() => emit("T-main", title("e3", 3000, "新三")));
		await waitFor(() =>
			expect(screen.getByTestId("titles").textContent).toBe("新三|二|一"),
		);
		act(() => emit("T-main", title("e9", 9000, "最新")));
		await waitFor(() =>
			expect(screen.getByTestId("titles").textContent).toBe("最新|新三|二|一"),
		);
	});

	it("没打开过的主线不建缓存；重连让全部回合标题失效", () => {
		const { qc, emit } = setup();
		act(() => emit("T-other", title("x1", 1, "别的")));
		expect(qc.getQueryData(turnTitlesKey("T-other"))).toBeUndefined();
		act(() => emit(null, null));
		expect(qc.getQueryState(turnTitlesKey("T-main"))?.isInvalidated).toBe(true);
	});
});
