/** 服务端时钟换算：样本来自写请求应答的 `Date` 头，读请求（可能来自 HTTP 缓存）的不算。 */
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "../api/client";
import {
	noteServerDate,
	resetServerClock,
	serverToLocal,
} from "./server-clock";

const NOW = Date.parse("2026-12-22T08:00:00Z");
const TEN_MIN = 600_000;

beforeEach(() => {
	resetServerClock();
	vi.useFakeTimers({ now: NOW });
});

afterEach(() => {
	resetServerClock();
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

function respondAt(serverNow: number) {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () =>
			Response.json(
				{},
				{ headers: { Date: new Date(serverNow).toUTCString() } },
			),
		),
	);
}

it("本机快 10 分钟：写请求取样后服务端时刻换算到本机时间线", async () => {
	expect(serverToLocal(NOW)).toBeUndefined();
	respondAt(NOW - TEN_MIN);
	await api.GET("/api/v1/me");
	expect(serverToLocal(NOW)).toBeUndefined();
	await api.POST("/api/v1/ws-ticket");
	const local = serverToLocal(NOW - TEN_MIN) as number;
	expect(Math.abs(local - NOW)).toBeLessThanOrEqual(1000);
});

it("误差范围内的取样不改换算结果；没有或坏的 Date 头忽略；时钟被校准后更正", () => {
	noteServerDate(new Date(NOW).toUTCString(), NOW, NOW + 200);
	expect(serverToLocal(NOW)).toBe(NOW);
	noteServerDate(new Date(NOW).toUTCString(), NOW + 700, NOW + 900);
	expect(serverToLocal(NOW)).toBe(NOW);
	noteServerDate(null, NOW, NOW);
	noteServerDate("不是日期", NOW, NOW);
	expect(serverToLocal(NOW)).toBe(NOW);
	noteServerDate(new Date(NOW + TEN_MIN).toUTCString(), NOW, NOW);
	expect(serverToLocal(NOW + TEN_MIN)).toBe(NOW - 500);
});
