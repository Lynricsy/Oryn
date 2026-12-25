import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Orb } from "../../../api/client";
import { makeOrb } from "../../../mock/fixtures";
import { indexStore } from "../../../state/stores";
import { queryWrapper } from "../../../test/query";
import { OrbLoad, OrbTotals } from "./orb";

const ORB = "orb-card";

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.setState({ threads: {}, orbs: {} });
});

function open(orb: Orb, memLimitMB = 8192) {
	const metrics = vi.fn();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			if (!req.url.includes("/metrics")) return Response.json({ orbs: [] });
			metrics();
			return Response.json({
				orbId: ORB,
				step: 30,
				samples: [
					{
						ts: 1,
						cpuPct: 200,
						cpuLimitCores: 4,
						memUsedMB: 2048,
						memLimitMB,
						diskUsedMB: 5120,
						netRxBytes: 0,
						netTxBytes: 0,
					},
				],
			});
		}),
	);
	const on = (id: string, archivedAt?: number) =>
		({ id, orbId: ORB, archivedAt }) as never;
	indexStore.setState({
		orbs: { [ORB]: orb },
		threads: { a: on("a"), b: on("b"), old: on("old", 1) },
	});
	render(<OrbLoad orbId={ORB} threadId="a" />, { wrapper: queryWrapper() });
	return metrics;
}

const meter = (name: string) => screen.getByRole("meter", { name });

it("就绪：CPU 按可用核数、内存按上限算占比；共用数不含自己与已归档的", async () => {
	open(makeOrb(ORB, ["a"], "ready"));
	// 取数期间已占好两行
	expect(screen.getAllByText("—")).toHaveLength(2);
	expect(await screen.findByText("50%")).toBeInTheDocument();
	expect(screen.getByText("2 GB / 8 GB")).toBeInTheDocument();
	expect(meter("CPU")).toHaveAttribute("aria-valuenow", "50");
	expect(meter("内存")).toHaveAttribute("aria-valuenow", "25");
	expect(screen.getByText(/磁盘 5 GB · 与 1 个线程共用/)).toBeInTheDocument();
});

it("内存不限：只写用量，不画占比", async () => {
	open({ ...makeOrb(ORB, ["a"], "ready"), memoryMB: 0 }, 0);
	expect(await screen.findByText("2 GB")).toBeInTheDocument();
	expect(screen.queryByRole("meter", { name: "内存" })).toBeNull();
});

it("冻结：只写状态，不取采样", async () => {
	const metrics = open(makeOrb(ORB, ["a"], "frozen"));
	expect(screen.getByText("已冻结")).toBeInTheDocument();
	await waitFor(() => expect(fetch).toHaveBeenCalled());
	expect(metrics).not.toHaveBeenCalled();
	expect(screen.queryByRole("meter")).toBeNull();
});

it("合计：跨 provider 只加传入且就绪的 orb，没有采样的跳过；一次请求取回", async () => {
	const item = (id: string, cpuPct?: number, memUsedMB?: number) => ({
		id,
		latestSample: cpuPct === undefined ? undefined : { cpuPct, memUsedMB },
	});
	const fetch = vi.fn(async (_: Request) =>
		Response.json({
			providers: [
				{ orbItems: [item("a", 150, 2048), item("cold", 900, 9000)] },
				{
					orbItems: [item("b", 100, 1024), item("new"), item("other", 800, 9)],
				},
			],
		}),
	);
	vi.stubGlobal("fetch", fetch);
	const orb = (id: string, state: Orb["state"]) => makeOrb(id, [], state);
	render(
		<OrbTotals
			orbs={[
				orb("a", "ready"),
				orb("b", "ready"),
				orb("new", "ready"),
				orb("cold", "frozen"),
			]}
		/>,
		{ wrapper: queryWrapper() },
	);
	expect(screen.getByText("3 台在跑 · 1 台冻结")).toBeInTheDocument();
	expect(screen.getByText("—")).toBeInTheDocument();
	expect(await screen.findByText("CPU 2.5 核 · 内存 3 GB")).toBeInTheDocument();
	expect(fetch).toHaveBeenCalledTimes(1);
});
