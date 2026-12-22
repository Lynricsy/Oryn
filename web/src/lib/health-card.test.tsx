/** 健康卡片（M57）：参数解析（残缺、缺数据）与直出渲染；校验没通过时不画卡。 */
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { HealthCard } from "../components/health/HealthCard";
import { type HealthCardView, normalizeHealthCard } from "./health-card";

function card(args: unknown): HealthCardView {
	const v = normalizeHealthCard(args);
	if (!v) throw new Error("应当解析出卡片");
	return v;
}

const trend = (metric: string, points: [string, number][]) => ({
	kind: "trend",
	title: "趋势",
	trend: { metric, points: points.map(([date, value]) => ({ date, value })) },
});

describe("normalizeHealthCard", () => {
	it("流式中还没有必需部分时返回 null，补齐后才出卡", () => {
		expect(normalizeHealthCard(undefined)).toBeNull();
		expect(normalizeHealthCard({ kind: "sleep", title: "昨晚" })).toBeNull();
		expect(
			normalizeHealthCard({ kind: "sleep", title: "昨晚", sleep: {} }),
		).toBeNull();
		expect(normalizeHealthCard(trend("steps", [["2026-12-01", 1]]))).toBeNull();
		expect(
			normalizeHealthCard({
				kind: "sleep",
				title: "昨晚",
				sleep: { minutes: 400 },
			}),
		).toMatchObject({ kind: "sleep", minutes: 400, stages: [] });
	});

	it("不认识的指标、负数与坏日期丢掉，不当成 0", () => {
		expect(
			normalizeHealthCard({
				kind: "activity",
				title: "活动",
				activity: {
					items: [
						{ metric: "steps", value: 0 },
						{ metric: "distance", value: -1 },
						{ metric: "constructor", value: 3 },
					],
				},
			}),
		).toMatchObject({ items: [{ metric: "steps", value: 0 }] });
		expect(
			normalizeHealthCard(
				trend("weight", [
					["2026-12-01", 62],
					["昨天", 61],
				]),
			),
		).toBeNull();
	});
});

describe("HealthCard", () => {
	it("睡眠：只列有数据的阶段", () => {
		render(
			<HealthCard
				card={card({
					kind: "sleep",
					title: "昨晚的睡眠",
					sleep: { minutes: 430, deep: 70, core: 360 },
				})}
			/>,
		);
		expect(screen.getByText("7 小时 10 分")).toBeInTheDocument();
		expect(screen.getByText("深睡")).toBeInTheDocument();
		expect(screen.queryByText("快速眼动")).toBeNull();
	});

	it("趋势：缺数据的日子断开，不连线也不补零", () => {
		const { container } = render(
			<HealthCard
				card={card(
					trend("restingHeartRate", [
						["2026-12-01", 58],
						["2026-12-02", 60],
						["2026-12-05", 56],
					]),
				)}
			/>,
		);
		expect(
			container.querySelectorAll("svg[viewBox='0 0 5 100'] path"),
		).toHaveLength(2);
		expect(screen.getByText(/58 次\/分/)).toBeInTheDocument();
	});

	it("不认识的运动类型显示成通用名称", () => {
		render(
			<HealthCard
				card={card({
					kind: "workout",
					title: "运动",
					date: "2026-12-20",
					workout: { type: "curling", minutes: 45 },
				})}
			/>,
		);
		expect(screen.getAllByText("运动")).toHaveLength(2);
	});
});
