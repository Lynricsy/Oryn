/** 「我的提问」：按天分组，写出每一问的结果；点一条交给转录去跳。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { expect, it, vi } from "vitest";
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
	live: false,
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

it("在做的那一问只写在做；停下后取到新结果才换，没取到留着已有的", async () => {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const before = { ...TURNS[1], files: 1, paths: ["/r/a.ts"] };
	const after = { ...before, files: 2, paths: ["/r/a.ts", "/r/b.ts"] };
	client.setQueryData(["thread-questions", "T", "1:0"], {
		turns: [TURNS[0], before],
		settled: "1",
	});
	let answer = (_: unknown) => {};
	const get = vi.spyOn(api, "GET").mockImplementation(
		() =>
			new Promise((done) => {
				answer = done as typeof answer;
			}) as never,
	);
	const view = (source: AskSource) => (
		<QueryClientProvider client={client}>
			<QuestionList
				source={source}
				current={null}
				onPick={() => undefined}
				onClose={() => undefined}
			/>
		</QueryClientProvider>
	);
	const last = () => screen.getAllByRole("listitem").at(-1);
	const { rerender } = render(view({ ...SOURCE, live: true }));
	expect(last()).toHaveTextContent("在做");
	expect(last()).not.toHaveTextContent("a.ts");
	expect(screen.getByRole("button", { name: /^有改动\s*0$/ })).toBeTruthy();
	// 干活时来多少消息都不重取
	rerender(view({ ...SOURCE, live: true }));
	expect(get).not.toHaveBeenCalled();
	// 停下：新结果没到之前仍写在做
	rerender(view({ ...SOURCE, settled: "2" }));
	expect(get).toHaveBeenCalledTimes(1);
	expect(last()).toHaveTextContent("在做");
	await act(async () =>
		answer({
			data: { turns: [TURNS[0], after] },
			response: new Response(null, { status: 200 }),
		}),
	);
	await waitFor(() => expect(last()).toHaveTextContent("2 个文件"));
	expect(last()).not.toHaveTextContent("在做");
	rerender(view({ ...SOURCE, settled: "3" }));
	expect(last()).toHaveTextContent("在做");
	await act(async () =>
		answer({
			error: { code: "internal", message: "x" },
			response: new Response(null, { status: 500 }),
		}),
	);
	await waitFor(() => expect(last()).not.toHaveTextContent("在做"));
	expect(last()).toHaveTextContent("2 个文件");
	expect(get).toHaveBeenCalledTimes(2);
	get.mockRestore();
});
