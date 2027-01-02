/** 「我的提问」：按天分组，写出每一问的结果；点一条交给转录去跳。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { expect, it, onTestFinished, vi } from "vitest";
import { api } from "../../api/client";
import type { AskSource } from "./asks";
import { QuestionList } from "./QuestionList";
import type { OutlineTurn } from "./turn-rail";

const TURNS: [OutlineTurn, OutlineTurn, OutlineTurn] = [
	{ entryId: "a", seq: 1, text: "先看重连", chars: 10, edited: false },
	{ entryId: "b", seq: 5, text: "改成退避", chars: 10, edited: true },
	{
		entryId: "c",
		seq: 9,
		text: "",
		chars: 10,
		edited: true,
		stopped: "aborted",
	},
];

const SOURCE: AskSource = {
	threadId: "T",
	version: "1:0",
	settled: "1",
	doing: undefined,
};

function mount(current: number | null, turns: OutlineTurn[] = TURNS) {
	const client = new QueryClient({
		defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY } },
	});
	client.setQueryData(["thread-questions", "T", "1:0"], {
		turns,
		settled: "1",
	});
	const onPick = vi.fn();
	render(
		<QueryClientProvider client={client}>
			<QuestionList
				source={SOURCE}
				current={current}
				onPick={onPick}
				onClose={() => undefined}
			/>
		</QueryClientProvider>,
	);
	return onPick;
}

it("停在正看的那一问；筛选带数量，筛出来点一条跳过去", () => {
	const onPick = mount(6);
	expect(document.activeElement).toHaveTextContent("改成退避");
	expect(document.activeElement).toHaveAttribute("aria-current", "location");
	fireEvent.click(screen.getByRole("button", { name: /^没做完\s*1$/ }));
	const rows = screen.getAllByRole("listitem");
	expect(rows).toHaveLength(1);
	expect(rows[0]).toHaveTextContent("已中断");
	fireEvent.click(rows[0]?.querySelector("button") as HTMLElement);
	expect(onPick).toHaveBeenCalledWith(TURNS[2]);
});

const at = (day: number, hour: number) =>
	new Date(2027, 0, day, hour, 5).getTime();

it("按天分组；一个文件写名字、几个写数量，用时写在时间后面", () => {
	vi.useFakeTimers({ now: at(2, 12), toFake: ["Date"] });
	mount(null, [
		{ ...TURNS[0], at: at(1, 9), tookMs: 40_000 },
		{
			...TURNS[1],
			at: at(2, 10),
			files: 1,
			paths: ["/home/user/repo/src/socket.ts"],
			tookMs: 6 * 60_000,
		},
		{ ...TURNS[2], at: at(2, 11), files: 3, paths: ["/a.ts", "/b.ts"] },
	]);
	const days = screen.getAllByRole("heading", { level: 3 });
	expect(days.map((x) => x.textContent)).toEqual(["昨天1 问", "今天2 问"]);
	const rows = screen.getAllByRole("listitem").map((x) => x.textContent);
	expect(rows[0]).toMatch(/先看重连.*40\s*秒/);
	expect(rows[1]).toMatch(/改成退避.*socket\.ts.*6\s*分钟/);
	expect(rows[2]).toMatch(/3 个文件/);
	vi.useRealTimers();
});

const OLD = { ...TURNS[1], files: 1, paths: ["/r/a.ts"] };
const DONE = { ...OLD, files: 2, paths: ["/r/a.ts", "/r/b.ts"] };
const NEXT: OutlineTurn = { ...TURNS[0], entryId: "n", seq: 9, text: "又一问" };

/** 目录接口由用例决定什么时候回、回什么；列表里先有第一版结果（做到 "1"） */
function held(turns: OutlineTurn[]) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	client.setQueryData(["thread-questions", "T", "1:0"], {
		turns,
		settled: "1",
	});
	const waiting: ((answer: unknown) => void)[] = [];
	const get = vi
		.spyOn(api, "GET")
		.mockImplementation(
			() => new Promise((done) => waiting.push(done)) as never,
		);
	onTestFinished(() => get.mockRestore());
	const answer = (body: object, status: number) =>
		act(async () => {
			waiting.shift()?.({ ...body, response: new Response(null, { status }) });
			await new Promise((done) => setTimeout(done, 10));
		});
	const view = (at: Partial<AskSource>) => (
		<QueryClientProvider client={client}>
			<QuestionList
				source={{ ...SOURCE, ...at }}
				current={null}
				onPick={() => undefined}
				onClose={() => undefined}
			/>
		</QueryClientProvider>
	);
	const { rerender } = render(view({ doing: turns.at(-1)?.seq }));
	return {
		get,
		at: (next: Partial<AskSource>) => rerender(view(next)),
		ok: (next: OutlineTurn[]) => answer({ data: { turns: next } }, 200),
		fail: () =>
			answer({ error: { code: "outline_timeout", message: "x" } }, 503),
		row: (text: string) =>
			screen
				.getAllByRole("listitem")
				.find((x) => x.textContent?.includes(text)),
	};
}

it("在做的只写在做，来多少消息都不重取；停下后取到才就地换", async () => {
	const list = held([TURNS[0], OLD]);
	expect(list.row("改成退避")).toHaveTextContent("在做");
	expect(list.row("改成退避")).not.toHaveTextContent("a.ts");
	expect(screen.getByRole("button", { name: /^有改动\s*0$/ })).toBeTruthy();
	list.at({ doing: OLD.seq });
	expect(list.get).not.toHaveBeenCalled();
	list.at({ settled: "2" });
	expect(list.get).toHaveBeenCalledTimes(1);
	expect(list.row("改成退避")).toHaveTextContent("在做");
	await list.ok([TURNS[0], DONE]);
	expect(list.row("改成退避")).toHaveTextContent("2 个文件");
	expect(list.row("改成退避")).not.toHaveTextContent("在做");
});

it("重取失败留着已有的；下一次停下重取时按这一次算，不先露旧结果", async () => {
	const list = held([TURNS[0], OLD]);
	list.at({ settled: "2" });
	await list.fail();
	expect(list.row("改成退避")).toHaveTextContent("a.ts");
	// 接着又干了一阵再停下
	list.at({ settled: "2", doing: OLD.seq });
	const seen: string[] = [];
	const watch = new MutationObserver(() =>
		seen.push(list.row("改成退避")?.textContent ?? ""),
	);
	watch.observe(document.body, {
		subtree: true,
		childList: true,
		characterData: true,
	});
	list.at({ settled: "3" });
	expect(list.row("改成退避")).toHaveTextContent("在做");
	await list.ok([TURNS[0], DONE]);
	watch.disconnect();
	expect(list.row("改成退避")).toHaveTextContent("2 个文件");
	expect(seen.filter((x) => x.includes("a.ts"))).toEqual([]);
});

it("又发了一问：新目录没到、到了、没取到，上一问都写自己的结果", async () => {
	for (const end of ["ok", "fail"] as const) {
		const list = held([TURNS[0], OLD]);
		list.at({ settled: "2" });
		await list.ok([TURNS[0], DONE]);
		const mine = () => {
			expect(list.row("改成退避")).toHaveTextContent("2 个文件");
			expect(list.row("改成退避")).not.toHaveTextContent("在做");
		};
		list.at({ settled: "3", doing: NEXT.seq });
		mine();
		expect(screen.queryByText("在做")).toBeNull();
		await (end === "ok" ? list.ok([TURNS[0], DONE, NEXT]) : list.fail());
		mine();
		expect(screen.queryByText("在做") !== null).toBe(end === "ok");
		cleanup();
		vi.restoreAllMocks();
	}
});

it("自动消息那一轮停下重取时，早做完的那一问不写在做", async () => {
	const list = held([TURNS[0], OLD]);
	list.at({ settled: "2" });
	await list.ok([TURNS[0], DONE]);
	list.at({ settled: "3" });
	expect(list.get).toHaveBeenCalledTimes(2);
	expect(list.row("改成退避")).toHaveTextContent("2 个文件");
});
