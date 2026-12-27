/** 「我的提问」：编号按整个对话算，筛选不改编号；点一条交给转录去跳。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { QuestionList } from "./QuestionList";

const TURNS = [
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

function mount(current: number | null) {
	const client = new QueryClient({
		defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY } },
	});
	client.setQueryData(["thread-questions", "T", "1:0"], { turns: TURNS });
	const onPick = vi.fn();
	render(
		<QueryClientProvider client={client}>
			<QuestionList
				threadId="T"
				version="1:0"
				current={current}
				onPick={onPick}
				onClose={() => undefined}
			/>
		</QueryClientProvider>,
	);
	return onPick;
}

it("停在正看的那一问；筛选后编号不变，点一条跳过去", () => {
	const onPick = mount(6);
	expect(document.activeElement).toHaveTextContent("改成退避");
	expect(document.activeElement).toHaveAttribute("aria-current", "location");
	fireEvent.click(screen.getByRole("button", { name: "没做完" }));
	const rows = screen.getAllByRole("listitem");
	expect(rows).toHaveLength(1);
	expect(rows[0]).toHaveTextContent(/^3/);
	fireEvent.click(rows[0]?.querySelector("button") as HTMLElement);
	expect(onPick).toHaveBeenCalledWith(TURNS[2]);
});
