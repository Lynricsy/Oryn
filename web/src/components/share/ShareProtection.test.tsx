/** 密钥检查情况：现在遮住的、曾经公开的、访问记录分开写；没有记录与认不出的旧密钥都不说成「没有问题」。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ThreadShare } from "../../api/share-queries";
import i18n from "../../i18n";
import { stubAllVisible } from "../../test/visible";
import { ShareProtection } from "./ShareProtection";

const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(`share.protection.${k}` as "common.copy", o);

function view(
	p: Partial<ThreadShare["protection"]>,
	props: Partial<Parameters<typeof ShareProtection>[0]> = {},
	rest: Partial<ThreadShare> = {},
) {
	const share: ThreadShare = {
		id: "shr_1",
		threadId: "T-1",
		threadTitle: "t",
		mode: "live",
		slug: "0".repeat(32),
		url: "https://oryn.example/s/0",
		createdAt: 1_000,
		findings: 0,
		protection: {
			masked: 0,
			exposed: 0,
			opens: 0,
			recordedFrom: 1_000,
			oldContent: false,
			lostKeys: 0,
			needsConfirm: false,
			...p,
		},
		...rest,
	};
	render(
		<QueryClientProvider client={new QueryClient()}>
			<ShareProtection share={share} {...props} />
		</QueryClientProvider>,
	);
}

afterEach(() => vi.unstubAllGlobals());

it("遮住、曾公开、访问记录是三件事", () => {
	view({ masked: 2, exposed: 1, opens: 3, lastOpenAt: Date.now() });
	expect(screen.getByText(T("masked", { n: 2 }))).toBeInTheDocument();
	expect(screen.getByRole("alert")).toHaveTextContent(T("exposed", { n: 1 }));
	expect(screen.getByTestId("share-protection")).toHaveTextContent("3");
	expect(screen.queryByText(T("noOpens"))).toBeNull();
});

it("没有访问记录写无法确认；升级前的分享说明之前没有记录", () => {
	view({ recordedFrom: 5_000 });
	const box = screen.getByTestId("share-protection");
	expect(box).toHaveTextContent(T("noOpens"));
	expect(box).toHaveTextContent(
		T("before", {
			when: new Date(5_000).toLocaleString([], {
				dateStyle: "medium",
				timeStyle: "short",
			}),
		}),
	);
});

it("认不出旧密钥时如实说明，并给出改用快照的入口", () => {
	const onUseSnapshot = vi.fn();
	view({ oldContent: true, lostKeys: 2 }, { onUseSnapshot });
	const box = screen.getByTestId("share-protection");
	expect(box).toHaveTextContent(T("oldContent"));
	expect(box).toHaveTextContent(T("lostKeys", { n: 2 }));
	fireEvent.click(screen.getByRole("button", { name: T("useSnapshot") }));
	expect(onUseSnapshot).toHaveBeenCalledOnce();
});

it("展开后逐项列出位置与种类，可以定位", async () => {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () =>
			Response.json({
				masked: 1,
				exposed: 1,
				truncated: false,
				items: [
					{
						seq: 7,
						entryId: "e7",
						tool: "bash",
						kind: "retired",
						count: 1,
						exposed: true,
					},
				],
			}),
		),
	);
	const onLocate = vi.fn(() => true);
	view({ masked: 1, exposed: 1 }, { onLocate });
	fireEvent.click(screen.getByRole("button", { name: T("show") }));
	expect(await screen.findByText(T("kind.retired"))).toBeInTheDocument();
	expect(screen.getByText(T("itemExposed"))).toBeInTheDocument();
	fireEvent.click(
		screen.getByRole("button", {
			name: i18n.t("share.findings.locate"),
		}),
	);
	expect(onLocate).toHaveBeenCalledWith(expect.objectContaining({ seq: 7 }));
});

it("升级后先遮住了的旧分享：说明原因，看过清单后恢复；已公开原文的可以改回遮住", async () => {
	stubAllVisible();
	const calls: [string, unknown][] = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const body = input.method === "POST" ? await input.json() : null;
			calls.push([`${input.method} ${new URL(input.url).pathname}`, body]);
			if (input.method === "POST" && !body.ackToken)
				return Response.json(
					{
						code: "secrets_found",
						message: "x",
						ackToken: "t1",
						scan: {
							findings: [
								{
									rule: "github_token",
									seq: 2,
									entryId: "e2",
									preview: "ghp_…f6",
									count: 1,
								},
							],
							scanned: 3,
							truncated: false,
						},
					},
					{ status: 409 },
				);
			return Response.json({ id: "shr_1" });
		}),
	);
	const R = (k: string, o = {}) => i18n.t(`share.reveal.${k}` as never, o);
	const click = (name: string) =>
		fireEvent.click(screen.getByRole("button", { name }));
	view({ needsConfirm: true });
	expect(screen.getByText(R("old"))).toBeInTheDocument();
	click(R("review"));
	const confirm = await screen.findByRole("button", {
		name: R("confirm", { count: 1, n: "1" }),
	});
	expect(screen.queryByText("ghp_…f6")).toBeNull();
	await waitFor(() => expect(confirm).toBeEnabled());
	fireEvent.click(confirm);
	await waitFor(() => expect(calls).toHaveLength(2));
	expect(calls.map((c) => c[1])).toEqual([{}, { ackToken: "t1" }]);

	cleanup();
	view({}, {}, { findings: 2 });
	expect(screen.getByText(R("active", { n: 2 }))).toBeInTheDocument();
	expect(screen.queryByText(T("clean"))).toBeNull();
	click(R("remask"));
	await waitFor(() => expect(calls[2]?.[0]).toMatch(/^DELETE .*\/reveal$/));
});
