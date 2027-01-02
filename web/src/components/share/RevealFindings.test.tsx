/** 公开密钥原文：名单露出来、静置一会儿才能点；合并两次名单时数目和令牌管的一样多。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { ShareFinding, ShareScan } from "../../api/share-queries";
import { queryWrapper } from "../../test/query";
import { mergeScan, RevealFindings } from "./RevealFindings";

const finding = (f: Partial<ShareFinding>): ShareFinding => ({
	rule: "api_key_sk",
	seq: 3,
	entryId: "e3",
	role: "user",
	preview: "sk-t…23",
	count: 1,
	...f,
});
const scan = (...findings: ShareFinding[]): ShareScan => ({
	findings,
	scanned: 4,
	truncated: false,
});

it("名单没露出来不能点；露出来静置够了才行；不写出值", () => {
	vi.useFakeTimers();
	let show = (_: number) => {};
	vi.stubGlobal(
		"IntersectionObserver",
		class {
			constructor(cb: (e: { intersectionRatio: number }[]) => void) {
				show = (r) => cb([{ intersectionRatio: r }]);
			}
			observe() {}
			disconnect() {}
		},
	);
	const onReveal = vi.fn();
	render(
		<RevealFindings
			source={{ kind: "thread", threadId: "T-1", onLocate: () => true }}
			scan={scan(
				finding({ count: 2 }),
				finding({
					rule: "vault_secret",
					secretName: "PROD_TOKEN",
					entryId: "e4",
				}),
			)}
			pending={false}
			onKeep={() => {}}
			onReveal={onReveal}
		/>,
		{ wrapper: queryWrapper() },
	);
	const button = screen.getByRole("button", { name: "公开这 3 处密钥的原文" });
	expect(screen.getByText("PROD_TOKEN")).toBeInTheDocument();
	expect(screen.queryByText("sk-t…23")).toBeNull();
	act(() => void vi.advanceTimersByTime(5000));
	act(() => show(0.2));
	act(() => void vi.advanceTimersByTime(5000));
	fireEvent.click(button);
	act(() => show(1));
	act(() => void vi.advanceTimersByTime(440));
	fireEvent.click(button);
	expect(onReveal).not.toHaveBeenCalled();
	act(() => void vi.advanceTimersByTime(20));
	fireEvent.click(button);
	expect(onReveal).toHaveBeenCalledTimes(1);
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

it("又出现新的：新的在前，连同看过的一起列；同一条消息里同一种的合成一行", () => {
	const merged = mergeScan(
		scan(finding({}), finding({ entryId: "e5", seq: 5 })),
		scan(finding({ entryId: "e9", seq: 9 }), finding({ count: 2 })),
	);
	expect(merged.findings.map((f) => [f.entryId, f.count])).toEqual([
		["e9", 1],
		["e3", 3],
		["e5", 1],
	]);
});
