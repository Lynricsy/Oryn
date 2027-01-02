/** 行数：攒成小批、一批批数；环境没在跑时一次也不问。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import { retryQuery } from "../../lib/query-retry";
import { getThreadStore } from "../../state/stores";
import { listTurns } from "./git";
import { useTurnLines } from "./turn-undo";

vi.mock("./git", async (load) => ({
	...(await load<typeof import("./git")>()),
	listTurns: vi.fn(),
}));

function Line({ turn }: { turn: string }) {
	const got = useTurnLines("T-1", turn, true);
	return <p>{got ? `${turn}+${got.repos[0]?.additions}` : turn}</p>;
}

const TURNS = Array.from({ length: 11 }, (_, i) => `t${i + 1}`);

const mount = (state: string, client = new QueryClient(), turns = TURNS) => {
	getThreadStore("T-1").setState({
		orb: { id: "orb_1", state, features: ["turn-undo"] } as unknown as Orb,
	});
	return render(
		<QueryClientProvider client={client}>
			{turns.map((turn) => (
				<Line key={turn} turn={turn} />
			))}
		</QueryClientProvider>,
	);
};

it("11 问分两批，前一批回来才发下一批", async () => {
	let running = 0;
	vi.mocked(listTurns).mockImplementation(async (_t, _u, _s, lines = []) => {
		expect(++running).toBe(1);
		await new Promise((done) => setTimeout(done, 5));
		running--;
		return {
			turns: lines.map((turn) => ({
				turn,
				repos: [{ files: 1, additions: 7 }],
			})),
			undos: [],
		};
	});
	mount("ready");
	await screen.findByText("t11+7");
	expect(screen.getByText("t1+7")).toBeTruthy();
	expect(
		vi.mocked(listTurns).mock.calls.map(([, , , lines]) => lines?.length),
	).toEqual([8, 3]);
});

it("环境睡着：不问，也不叫醒", async () => {
	vi.mocked(listTurns).mockClear();
	mount("frozen");
	await waitFor(() => expect(screen.getAllByText("t1").length).toBeTruthy());
	await new Promise((done) => setTimeout(done, 60));
	expect(listTurns).not.toHaveBeenCalled();
});

it("没取到的这次不再试、下次打开再问；没有快照的记住，不再问", async () => {
	// 和网页一样的默认重试
	const client = new QueryClient({
		defaultOptions: { queries: { retry: retryQuery } },
	});
	const asked: string[][] = [];
	let down = true;
	let late = false;
	vi.mocked(listTurns).mockImplementation(async (_t, _u, _s, lines = []) => {
		asked.push(lines);
		if (down) throw new Error("offline");
		return {
			turns: lines
				.filter((turn) => turn !== "gone")
				.map((turn) => ({
					turn,
					repos: [
						late
							? { files: 0, reason: "timeout" as const }
							: { files: 1, additions: 7 },
					],
				})),
			undos: [],
		};
	});
	const open = async (n: number) => {
		const view = mount("ready", client, ["a", "gone"]);
		await waitFor(() => expect(asked.length).toBe(n));
		// 网页默认隔 1 秒、2 秒自动再试：等过头，证明这次真的不再发
		await new Promise((done) => setTimeout(done, 3_300));
		expect(asked.length).toBe(n);
		const text = view.container.textContent;
		view.unmount();
		return text;
	};
	expect(await open(1)).toBe("agone");
	down = false;
	late = true;
	expect(await open(2)).toBe("agone");
	late = false;
	expect(await open(3)).toBe("a+7gone");
	expect(asked).toEqual([["a", "gone"], ["a", "gone"], ["a"]]);
}, 15_000);
