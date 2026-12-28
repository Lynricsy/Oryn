/**
 * 设置 → 回收与存储：四组运维参数的显示、单字段提交、恢复为配置文件的值、缩短保留期的二次确认、服务端拒绝后还原。
 * 走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { confirmStore } from "../../lib/confirm";
import { M39_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import ServerSettings from "./ServerSettings";

let server: MockServer;
let patches: unknown[];

beforeEach(() => {
	server = new MockServer();
	patches = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (req.method === "PATCH") patches.push(await req.clone().json());
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/settings/server"]}>
				<ServerSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const input = (name: string) =>
	screen.findByRole("spinbutton", { name }) as Promise<HTMLInputElement>;

const way = (name: string) =>
	screen.getByRole("combobox", { name: `${name}：方式` });

/** 在「不限 / 自定义」一类的下拉里选一种。 */
async function pick(name: string, option: string) {
	fireEvent.click(way(name));
	fireEvent.click(await screen.findByRole("option", { name: option }));
}

async function commit(name: string, value: string) {
	const el = await input(name);
	fireEvent.change(el, { target: { value } });
	fireEvent.blur(el);
	return el;
}

describe("设置 → 回收与存储", () => {
	it("服务器磁盘快满时最上面有提醒", async () => {
		localStorage.setItem("oryn.mock.diskLow", "1");
		try {
			mount();
			expect(await screen.findByText(/服务器磁盘只剩 20.0 GB/)).toBeVisible();
		} finally {
			localStorage.removeItem("oryn.mock.diskLow");
		}
	});

	it("四个分组与生效值", async () => {
		mount();
		expect(await input("Agent 空闲时长")).toHaveValue(5);
		for (const name of ["空闲回收", "数据保留", "磁盘上限", "工作区回收"])
			expect(screen.getByRole("region", { name })).toBeVisible();
		expect(await input("你多久没操作算离开")).toHaveValue(20);
		expect(await input("冻结多久后停机")).toHaveValue(24);
		expect(await input("资源采样")).toHaveValue(30);
		expect(await input("快照总量上限")).toHaveValue(40);
		expect(
			screen.getByRole("switch", { name: "打开线程时自动唤醒" }),
		).toBeChecked();
	});

	it("改一个字段：失焦后只发这一个字段，单位换算成毫秒", async () => {
		mount();
		await commit("Agent 空闲时长", "10");
		await waitFor(() =>
			expect(patches).toEqual([{ idle: { agentIdleMs: 600000 } }]),
		);
		const row = (await input("Agent 空闲时长")).closest("li") as HTMLElement;
		await within(row).findByText(/配置文件里是 5 分钟/);
	});

	it("值没变或不合法不发请求", async () => {
		mount();
		await commit("Agent 空闲时长", "5");
		await commit("快照总量上限", "1.5");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"请输入不小于 0 的整数",
		);
		expect(patches).toEqual([]);
	});

	it("改过的键：显示配置文件里的值，「恢复」发 null", async () => {
		server.opsOverrides.set("idle.agentIdleMs", { value: 600000, at: 1 });
		mount();
		const el = await input("Agent 空闲时长");
		await waitFor(() => expect(el).toHaveValue(10));
		const row = el.closest("li") as HTMLElement;
		expect(row).toHaveTextContent("已在这里改过 · 配置文件里是 5 分钟");
		fireEvent.click(
			within(row).getByRole("button", {
				name: "恢复「Agent 空闲时长」为配置文件里的值",
			}),
		);
		await waitFor(() =>
			expect(patches).toEqual([{ idle: { agentIdleMs: null } }]),
		);
		await waitFor(() => expect(el).toHaveValue(5));
		expect(
			within(row).queryByRole("button", { name: /恢复/ }),
		).not.toBeInTheDocument();
	});

	it("缩短保留期先确认：取消不发请求并还原，确认才发", async () => {
		mount();
		// 回车提交后确认框抢走焦点、输入框失焦：只弹一次确认
		let asked = 0;
		const unsubscribe = confirmStore.subscribe((s, prev) => {
			if (s.pending && s.pending !== prev.pending) asked++;
		});
		const el = await input("资源采样");
		fireEvent.change(el, { target: { value: "7" } });
		fireEvent.keyDown(el, { key: "Enter" });
		fireEvent.blur(el);
		const req = await answerConfirm(false);
		expect(req.title).toBe("缩短「资源采样」的保留期？");
		expect(req.danger).toBe(true);
		await waitFor(() => expect(el).toHaveValue(30));
		expect(patches).toEqual([]);
		expect(asked).toBe(1);
		unsubscribe();

		await commit("资源采样", "7");
		await answerConfirm(true);
		await waitFor(() =>
			expect(patches).toEqual([{ statsRetention: { samplesMs: 604800000 } }]),
		);
		await waitFor(() => expect(el).toHaveValue(7));
	});

	it("服务端拒绝：错误显示在分组下，输入框还原成生效值", async () => {
		mount();
		const el = await commit("资源采样", "0.5");
		await answerConfirm(true);
		const group = screen.getByRole("region", { name: "数据保留" });
		expect(await within(group).findByRole("alert")).toHaveTextContent(
			"不短于 24h",
		);
		await waitFor(() => expect(el).toHaveValue(30));
		expect(patches).toEqual([{ statsRetention: { samplesMs: 43200000 } }]);
	});

	it("页面上没有裸的 0：表示默认值的显示默认值，表示一种选择的用下拉", async () => {
		mount();
		expect(await input("无活动多久后释放环境")).toHaveValue(7);
		expect(await input("到期前提示")).toHaveValue(72);
		expect(await input("备份总量上限")).toHaveValue(200);
		expect(way("工作区备份")).toHaveTextContent("跟随线程");
		expect(screen.queryByRole("spinbutton", { name: "工作区备份" })).toBeNull();
		for (const el of screen.getAllByRole("spinbutton"))
			expect(el).not.toHaveValue(0);

		// 选一种方式就直接提交 0，不弹确认
		await pick("无活动多久后释放环境", "不释放");
		await waitFor(() =>
			expect(patches).toEqual([{ workspace: { reclaimAfterMs: 0 } }]),
		);
		await waitFor(() =>
			expect(way("无活动多久后释放环境")).toHaveTextContent("不释放"),
		);
		await waitFor(() => expect(way("备份总量上限")).toBeEnabled());
		await pick("备份总量上限", "不限");
		await waitFor(() =>
			expect(patches).toEqual([
				{ workspace: { reclaimAfterMs: 0 } },
				{ workspace: { archiveMaxTotalGb: 0 } },
			]),
		);
	});

	it("选了「自定义」没填就离开：退回原来的方式，不提交", async () => {
		mount();
		await input("到期前提示");
		await pick("工作区备份", "自定义");
		fireEvent.blur(await input("工作区备份"));
		await waitFor(() =>
			expect(way("工作区备份")).toHaveTextContent("跟随线程"),
		);
		expect(patches).toEqual([]);
	});

	it("数字框里填 0 不会悄悄变成「不释放」；改选回原来的方式时错误一起消失", async () => {
		mount();
		await commit("无活动多久后释放环境", "0");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"请输入大于 0 的数字",
		);
		await commit("无活动多久后释放环境", "7");
		expect(screen.queryByRole("alert")).toBeNull();
		await pick("工作区备份", "自定义");
		await commit("工作区备份", "-1");
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		await pick("工作区备份", "跟随线程");
		expect(screen.queryByRole("alert")).toBeNull();
		await pick("工作区备份", "自定义");
		expect(await input("工作区备份")).toHaveValue(null);
		expect(patches).toEqual([]);
	});

	it("备份保留期从「跟随线程」改成定期：先确认", async () => {
		mount();
		await input("到期前提示");
		await pick("工作区备份", "自定义");
		await commit("工作区备份", "30");
		const req = await answerConfirm(true);
		expect(req.title).toBe("缩短「工作区备份」的保留期？");
		expect(req.body).toBe(
			"超出新保留期的工作区备份会被永久删除，对应线程无法再恢复工作区。",
		);
		await waitFor(() =>
			expect(patches).toEqual([
				{ workspace: { archiveRetentionMs: 2592000000 } },
			]),
		);
		await waitFor(async () =>
			expect(await input("工作区备份")).toHaveValue(30),
		);
	});

	it("到期前提示不短于释放时长：服务端拒绝，错误显示在工作区分组下", async () => {
		mount();
		const el = await commit("到期前提示", "168");
		const group = screen.getByRole("region", { name: "工作区回收" });
		expect(await within(group).findByRole("alert")).toHaveTextContent(
			"workspace.reclaim_notice 必须小于 workspace.reclaim_after",
		);
		await waitFor(() => expect(el).toHaveValue(72));
		expect(patches).toEqual([{ workspace: { reclaimNoticeMs: 604800000 } }]);
	});

	it("工作区回收下方的备份用量：已用 / 上限、份数、最近失败；上限改成不限后跟着变", async () => {
		mount();
		const usage = await screen.findByTestId("archive-usage");
		// mock：两份备份 1.2 GB + 3.4 GB，上限 200 GB
		expect(usage).toHaveTextContent("4.6 GB / 200.0 GB");
		expect(within(usage).getByRole("meter")).toBeInTheDocument();
		const group = screen.getByRole("region", { name: "工作区回收" });
		expect(group).toHaveTextContent("2 份备份 · 1 台环境等待释放");
		const failures = within(group).getByTestId("archive-failures");
		expect(failures).toHaveTextContent(
			"orb-01jd39fail00000000000000001 · 那次没能释放：验收时没能恢复出一样的内容",
		);
		expect(failures).toHaveTextContent(
			"那次没能释放：有内容保存不了 · /home/user/workspace/data/pg/PG_VERSION · 3.4 GB打开线程，在信息面板里看是哪些文件",
		);
		expect(
			within(failures).getByRole("link", { name: "整理导出脚本" }),
		).toHaveAttribute("href", `/t/${M39_IDS.blockedThread}`);
		await pick("备份总量上限", "不限");
		await waitFor(() =>
			expect(screen.getByTestId("archive-usage")).toHaveTextContent(
				"4.6 GB / 不限",
			),
		);
		expect(
			within(screen.getByTestId("archive-usage")).queryByRole("meter"),
		).toBeNull();
	});
});
