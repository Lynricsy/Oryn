/**
 * 信息面板「SSH 主机」卡（M18）：orb 线程列出经网关可用的主机，全自动 orb 上未放开的主机标「全自动不可用」；
 * runner 线程走 omp 的 `get_ssh_hosts`（那台机器自己的配置）；全局与本项目都没有主机时不渲染。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../../api/client";
import i18n from "../../i18n";
import { MockSsh } from "../../mock/ssh";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { uiStore } from "../../state/ui";
import { InfoLayers } from "./info-parts";
import { SshSection } from "./SshSection";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../../realtime/socket", () => ({
	realtime: { cmd: (...args: unknown[]) => cmd(...args) },
}));

const T = "T-ssh";
const PROJECT = "prj_01JCZ0000000000000000ORYN";

let ssh: MockSsh;

function setup(orb: Partial<Orb>, opts: { hosts?: "none" } = {}) {
	const fullOrb = { id: "orb-ssh", state: "ready", ...orb } as Orb;
	const thread = {
		id: T,
		kind: "work",
		orbId: fullOrb.id,
		projectId: PROJECT,
	} as Thread;
	ssh = new MockSsh({
		changed: () => {},
		threads: new Map([[T, thread]]),
		orbs: new Map([[fullOrb.id, fullOrb]]),
	});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const u = new URL(input.url);
			const p = u.pathname.slice("/api/v1/".length);
			if (opts.hosts === "none" && p === "ssh/hosts")
				return Response.json({ hosts: [] });
			return (
				(await ssh.handle(input, p, input.method.toUpperCase(), u)) ??
				new Response(null, { status: 404 })
			);
		}),
	);
	cmd.mockImplementation(async (_t: string, f: Record<string, unknown>) =>
		ssh.runnerCmd(f.type as "get_ssh_hosts" | "ssh_manage" | "ssh_test", f),
	);
	getThreadStore(T)
		.getState()
		.patchLocal({
			agentStatus: "ready",
			thread,
			orb: fullOrb,
		} as unknown as Partial<ThreadViewState>);
	return render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<InfoLayers resetKey="t" label="信息" compact={false}>
					<SshSection threadId={T} />
				</InfoLayers>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	resetThreadStores();
	uiStore.setState({ collapsedCards: {} });
	cmd.mockReset();
});

afterEach(() => vi.unstubAllGlobals());

const expand = async () =>
	fireEvent.click(await screen.findByRole("button", { name: /^SSH 主机/ }));

describe("SshSection", () => {
	it("全自动 orb：列出全局与本项目主机，未放开的主机置灰并带「全自动不可用」", async () => {
		setup({ kind: "orb", projectId: PROJECT, automation: true });
		await expand();
		const panel = await screen.findByTestId("ssh-panel");
		const row = (name: string) =>
			within(panel).getByText(name).closest("li") as HTMLElement;
		expect(row("bastion")).not.toHaveTextContent("全自动不可用");
		expect(row("prod-web")).toHaveTextContent("全自动不可用");
		expect(row("staging-db")).toHaveTextContent(
			"postgres@staging-db.internal:2222",
		);
		expect(
			within(row("bastion")).getByRole("button", { name: "复制 ssh bastion" }),
		).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "管理主机" })).toHaveAttribute(
			"href",
			"/settings/ssh",
		);
		expect(cmd).not.toHaveBeenCalled();
	});

	it("runner 线程：展开后经 omp 的 get_ssh_hosts 列出那台机器的主机，不查控制面", async () => {
		setup({ kind: "runner" });
		await expand();
		const list = await screen.findByTestId("ssh-runner");
		expect(within(list).getByText("nas").closest("li")).toHaveTextContent(
			"admin@192.168.1.20:22",
		);
		// native 项不可编辑
		expect(
			screen.queryByRole("button", { name: "编辑 github.com" }),
		).toBeNull();
		expect(cmd).toHaveBeenCalledWith(T, { type: "get_ssh_hosts" });
		const calls = vi.mocked(globalThis.fetch).mock.calls;
		expect(
			calls.some(([r]) => new URL((r as Request).url).pathname.includes("ssh")),
		).toBe(false);

		fireEvent.click(screen.getByRole("button", { name: "测试 nas" }));
		await waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(
				T,
				expect.objectContaining({ type: "ssh_test" }),
			),
		);
	});

	it("全局与本项目都没有主机时不渲染", async () => {
		const { container } = setup(
			{ kind: "orb", projectId: PROJECT },
			{ hosts: "none" },
		);
		await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled());
		expect(container.querySelector(".rail-under")).toBeEmptyDOMElement();
	});
});

describe("runner SSH 卡跨线程不沿用测试结果与编辑表单（WH2-02）", () => {
	// 线程页切 /t/A → /t/B 时信息面板不重挂：同一棵树换 threadId 模拟；A、B 各在一台就绪 runner 上，都有名为 local 的主机
	const A = "T-ssh-A";
	const B = "T-ssh-B";
	let releaseTestA: (() => void) | undefined;

	function seed(id: string, orbId: string) {
		getThreadStore(id)
			.getState()
			.patchLocal({
				agentStatus: "ready",
				thread: { id, kind: "work", orbId } as Thread,
				orb: { id: orbId, state: "ready", kind: "runner" } as Orb,
			} as unknown as Partial<ThreadViewState>);
	}

	beforeEach(() => {
		seed(A, "orb-runner-a");
		seed(B, "orb-runner-b");
		releaseTestA = undefined;
		cmd.mockImplementation((t: string, f: { type: string }) => {
			if (f.type === "get_ssh_hosts")
				return Promise.resolve({
					hosts: [
						{
							name: "local",
							host: t === A ? "10.0.0.1" : "10.9.9.9",
							username: "root",
							port: 22,
							scope: "user",
							editable: true,
						},
					],
					openSshAvailable: true,
					warnings: [],
				});
			if (f.type === "ssh_test" && t === A)
				return new Promise((res) => {
					releaseTestA = () =>
						res({ name: "local", ok: true, os: "A-linux", checkedAt: "x" });
				});
			return Promise.resolve({});
		});
	});

	function mount() {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const ui = (id: string) => (
			<QueryClientProvider client={qc}>
				<MemoryRouter>
					<InfoLayers resetKey={id} label="信息" compact={false}>
						<SshSection threadId={id} />
					</InfoLayers>
				</MemoryRouter>
			</QueryClientProvider>
		);
		const r = render(ui(A));
		return (id: string) => r.rerender(ui(id));
	}

	it("A 的 ssh_test 应答在切到 B 之后到达，不标到 B 的同名主机上", async () => {
		const switchTo = mount();
		await expand();
		await screen.findByText("root@10.0.0.1:22");
		fireEvent.click(screen.getByRole("button", { name: "测试 local" }));
		// ssh_test 先以 A 发出（请求在途）
		await waitFor(() => expect(releaseTestA).toBeDefined());
		switchTo(B);
		await expand();
		await screen.findByText("root@10.9.9.9:22");
		await act(async () => releaseTestA?.());
		const row = screen
			.getByText("root@10.9.9.9:22")
			.closest("li") as HTMLElement;
		expect(within(row).queryByText("A-linux")).toBeNull();
	});

	it("在 A 打开的编辑表单，切到 B 后不再开着，不会以 A 的主机值改写 B", async () => {
		const switchTo = mount();
		await expand();
		await screen.findByText("root@10.0.0.1:22");
		fireEvent.click(screen.getByRole("button", { name: "编辑 local" }));
		await screen.findByDisplayValue("10.0.0.1");
		switchTo(B);
		await expand();
		await screen.findByText("root@10.9.9.9:22");
		const form = document.getElementById("ssh-runner-form");
		if (form)
			await act(async () => {
				fireEvent.submit(form);
			});
		expect(cmd.mock.calls.filter(([, f]) => f.type === "ssh_manage")).toEqual(
			[],
		);
	});
});
