/** 密钥检查情况：现在遮住的、曾经公开的、访问记录分开写；没有记录与认不出的旧密钥都不说成「没有问题」。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ThreadShare } from "../../api/share-queries";
import i18n from "../../i18n";
import { ShareProtection } from "./ShareProtection";

const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(`share.protection.${k}` as "common.copy", o);

function view(
	p: Partial<ThreadShare["protection"]>,
	props: Partial<Parameters<typeof ShareProtection>[0]> = {},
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
			...p,
		},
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
