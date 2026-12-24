import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { Schemas } from "../../api/client";
import "../../i18n";
import { ConfigCopiesBanner } from "./ConfigCopies";

const T = "T-0193a1b2-0000-7000-8000-00000000a001";

function copy(
	id: string,
	path: string,
	outcome: Schemas["ConfigCopyOutcome"],
): Schemas["ConfigCopy"] {
	return {
		id,
		path,
		outcome,
		kind: outcome === "kept" ? "created" : "modified",
		size: 1,
		createdAt: 1,
		seen: false,
	};
}

let list: Schemas["ConfigCopyList"];
const calls: string[] = [];

beforeEach(() => {
	localStorage.clear();
	calls.length = 0;
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
		const req = new Request(input as RequestInfo, init);
		const { pathname } = new URL(req.url);
		calls.push(`${req.method} ${pathname}`);
		if (pathname.endsWith("/seen")) {
			list.copies = list.copies.map((c) => ({ ...c, seen: true }));
			return new Response(null, { status: 204 });
		}
		return Response.json(list);
	});
});

afterEach(() => vi.restoreAllMocks());

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<ConfigCopiesBanner threadId={T} />
		</QueryClientProvider>,
	);
}

test("按结果分行说明用的是哪一份，同一个技能的文件合成一项；关掉后记在服务端", async () => {
	list = {
		copies: [
			copy("1", "config.yml", "replaced"),
			copy("2", "skills/x/SKILL.md", "kept"),
			copy("3", "skills/x/ref/a.md", "kept"),
		],
		unsaved: [],
	};
	mount();
	const lines = within(
		await screen.findByTestId("config-copies-banner"),
	).getAllByRole("listitem");
	expect(lines).toHaveLength(2);
	expect(lines[0]).toHaveTextContent("config.yml");
	expect(lines[1]?.textContent?.match(/skills\/x/g)).toHaveLength(1);

	await userEvent.click(screen.getAllByRole("button").at(-1) as HTMLElement);
	await waitFor(() =>
		expect(screen.queryByTestId("config-copies-banner")).toBeNull(),
	);
	expect(calls).toContain(`POST /api/v1/threads/${T}/config-copies/seen`);
});

test("没能留底的单独提示；关掉后同样的原因不再出现，换了原因会再提示", async () => {
	const unsaved = (reason: string) => ({
		copies: [],
		unsaved: [{ path: "rules/r.md", reason, inUse: true }],
	});
	list = unsaved("disk_full");
	const first = mount();
	expect(await screen.findByTestId("config-copies-banner")).toHaveTextContent(
		"rules/r.md",
	);
	await userEvent.click(screen.getAllByRole("button").at(-1) as HTMLElement);
	expect(screen.queryByTestId("config-copies-banner")).toBeNull();
	expect(calls.some((c) => c.startsWith("POST"))).toBe(false);
	first.unmount();

	list = unsaved("failed");
	mount();
	expect(await screen.findByTestId("config-copies-banner")).toBeVisible();
});
