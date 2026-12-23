/** 上一个对话框的保存晚到：不能把后来打开的那个关掉，也不能把人带走。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import * as actions from "../../state/actions";
import { uiStore } from "../../state/ui";
import { ThreadDialogs } from "./Dialogs";

const T = "T-0193a1b2-0000-7000-8000-0000000000f2";

afterEach(() => {
	uiStore.getState().close();
	vi.restoreAllMocks();
});

const Where = () => <output>{useLocation().pathname}</output>;

it("分叉等应答时关掉、打开改名：改名框与写的字还在，也不跳到新线程", async () => {
	let done: (v: never) => void = () => undefined;
	vi.spyOn(actions, "forkThread").mockReturnValue(
		new Promise((r) => {
			done = r;
		}),
	);
	uiStore.getState().open({ kind: "fork" });
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter initialEntries={["/here"]}>
				<ThreadDialogs threadId={T} />
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	fireEvent.click(screen.getByRole("button", { name: i18n.t("fork.submit") }));
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("common.cancel") }),
	);
	act(() => uiStore.getState().open({ kind: "rename" }));
	fireEvent.change(screen.getByRole("textbox"), {
		target: { value: "新名字" },
	});
	await act(async () => done({ id: "T-new" } as never));
	expect(screen.getByRole("textbox")).toHaveValue("新名字");
	expect(screen.getByText("/here")).toBeInTheDocument();
});
