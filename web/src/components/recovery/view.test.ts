import { describe, expect, it } from "vitest";
import "../../i18n";
import i18n from "../../i18n";
import {
	needsOwner,
	type Recovery,
	stillWaiting,
	turnHeld,
} from "../../lib/recovery";
import type { BubbleRow } from "../transcript/bubble-rows";
import { sharesLimit } from "./RolePicker";
import { heldRow } from "./use-held";
import { clockText, leftText, recoveryView } from "./view";

const MIN = 60_000;
/** 本地时间，避开时区 */
const NOW = new Date(2027, 0, 5, 14, 18).getTime();
const at = (day: number, h: number, m = 0) =>
	new Date(2027, 0, day, h, m).getTime();

const make = (patch: Partial<Recovery>): Recovery => ({
	id: "rec_1",
	entryId: "e1",
	revision: 1,
	phase: "waiting",
	reason: "quota",
	provider: "anthropic",
	model: "claude-opus-5-5",
	since: NOW - 2 * MIN,
	attempt: 0,
	maxAttempts: 3,
	wakeAttempts: 0,
	actions: ["stop_waiting", "change_role"],
	...patch,
});
const zh = (r: Recovery) =>
	recoveryView(r, NOW, "zh-CN", i18n.getFixedT("zh-CN"));
const en = (r: Recovery) => recoveryView(r, NOW, "en", i18n.getFixedT("en"));

describe("这一轮算不算还没收场", () => {
	it("普通模型报错、主人接手、归档有登记也不出卡", () => {
		for (const reason of ["model_error", "owner_took_over", "archived"])
			expect(turnHeld(make({ phase: "stopped", reason }))).toBe(false);
		expect(turnHeld(undefined)).toBe(false);
	});

	it("已经发给模型的不算在等；主人自己停的不算等主人", () => {
		const waking = make({ phase: "resuming", actions: ["stop_waiting"] });
		expect(stillWaiting(waking)).toBe(true);
		const sent = { ...waking, actions: [] };
		expect(stillWaiting(sent)).toBe(false);
		expect(turnHeld(sent)).toBe(true);
		const own = make({ phase: "stopped", reason: "owner_stopped" });
		expect(turnHeld(own)).toBe(true);
		expect(needsOwner(own)).toBe(false);
		expect(needsOwner(make({ phase: "stopped", reason: "weekly" }))).toBe(true);
	});
});

describe("几点、还要等多久", () => {
	const t = i18n.getFixedT("zh-CN");
	it("今天只写钟点，跨零点写明天，再远写星期、日期", () => {
		expect(zh(make({ resumeAt: at(5, 15) })).title).toBe("约 15:00 接着做");
		// 离现在不到一小时也算明天：看的是日期，不是相差多久
		const late = at(5, 23, 50);
		expect(clockText(at(6, 0, 20), late, "zh-CN", t)).toBe("明天 00:20");
		expect(zh(make({ resumeAt: at(6, 3) })).title).toBe("约明天 03:00 接着做");
		expect(
			zh(make({ phase: "stopped", reason: "weekly", resumeAt: at(7, 15) }))
				.title,
		).toBe("周四 15:00 才恢复");
		expect(clockText(at(20, 9), NOW, "zh-CN", t)).toBe("1月20日 09:00");
		expect(en(make({ resumeAt: at(6, 3) })).title).toBe(
			"Resumes 3:00 AM tomorrow",
		);
	});

	it("往上取整到分钟，到点了没有数", () => {
		expect(leftText(NOW + 1, NOW, t)).toBe("还要等 1 分钟");
		expect(leftText(NOW + 42 * MIN, NOW, t)).toBe("还要等 42 分钟");
		expect(leftText(NOW + 120 * MIN, NOW, t)).toBe("还要等 2 小时");
		expect(leftText(NOW + 762 * MIN, NOW, t)).toBe("还要等 12 小时 42 分");
		expect(leftText(NOW, NOW, t)).toBeUndefined();
	});
});

describe("卡上写什么、放哪两个按钮", () => {
	it("主人让它马上做的不写倒计时，也不说额度恢复了", () => {
		for (const reason of [
			"model_selected",
			"manual_retry",
			"manual_continue",
		]) {
			const v = zh(
				make({
					reason,
					resumeAt: at(5, 15),
					actions: ["stop_waiting"],
				}),
			);
			expect(v).toMatchObject({
				group: "wake",
				title: "马上接着做",
				leftHeld: true,
				right: "stop_waiting",
				rightHeld: false,
			});
			expect(v.until).toBeUndefined();
			expect(v.sub).toBeUndefined();
		}
	});

	it("换角色时环境还没醒：不说马上，照样能停", () => {
		const v = zh(make({ reason: "model_waking", actions: ["stop_waiting"] }));
		expect(v).toMatchObject({
			tag: "叫醒中",
			title: "环境醒了就接着做",
			right: "stop_waiting",
			rightHeld: false,
		});
		expect(v.line).toBeUndefined();
	});

	it("没换成和换了没接上分开写，关掉自动接着做时给「继续」", () => {
		const stop = (reason: string, actions: Recovery["actions"]) =>
			zh(make({ phase: "stopped", reason, actions }));
		expect(stop("model_switch_failed", ["change_role", "retry"]).tag).toBe(
			"没换成",
		);
		expect(stop("model_start_failed", ["change_role", "retry"])).toMatchObject({
			tag: "换好了",
			title: "换了角色，没能接着做",
		});
		expect(stop("disabled", ["continue", "change_role"])).toMatchObject({
			left: "change_role",
			right: "continue",
			tag: "自动接着做已关",
		});
		expect(stop("workspace_saved", ["continue", "change_role"])).toMatchObject({
			left: "change_role",
			right: "continue",
			tag: "工作区已保存",
		});
	});

	it("换过账号就不倒计时：时间是旧的", () => {
		const v = zh(make({ reason: "credential_changed", resumeAt: at(5, 15) }));
		expect(v).toMatchObject({
			title: "到 15:00 再试",
			sub: "换了账号，还没查到额度",
		});
		expect(v.until).toBeUndefined();
		expect(v.span).toBeUndefined();
	});

	it("左边留给换角色；叫醒时占着位置点不了，已经发出后两个都点不了", () => {
		expect(
			zh(
				make({
					phase: "stopped",
					reason: "signed_out",
					actions: ["login", "change_role"],
				}),
			),
		).toMatchObject({
			title: "Claude 登录失效了",
			left: "change_role",
			right: "login",
		});
		const waking = zh(make({ phase: "resuming", actions: ["stop_waiting"] }));
		expect(waking).toMatchObject({
			left: "change_role",
			leftHeld: true,
			right: "stop_waiting",
			rightHeld: false,
		});
		expect(zh(make({ phase: "resuming", actions: [] })).rightHeld).toBe(true);
	});

	it("要先看上一步时重试在左；没有接口的「再等」不显示", () => {
		expect(
			zh(
				make({
					phase: "stopped",
					reason: "unsafe_retry",
					actions: ["view_previous", "retry"],
				}),
			),
		).toMatchObject({ left: "retry", right: "view_previous" });
		const weekly = zh(
			make({
				phase: "stopped",
				reason: "weekly",
				resumeAt: at(7, 15),
				actions: ["change_role", "wait"],
			}),
		);
		expect(weekly.left).toBe("change_role");
		expect(weekly.right).toBeUndefined();
	});
});

describe("哪些角色用的是同一份额度", () => {
	it("整个账号用完：同一供应商都算；只限某个模型时不连累别的", () => {
		const r = make({});
		expect(
			sharesLimit(r, { provider: "anthropic", id: "claude-sonnet-5" }),
		).toBe(true);
		expect(sharesLimit(r, { provider: "openai", id: "gpt-6.1" })).toBe(false);
		const scoped = make({ window: { label: "7 天", scope: "Opus" } });
		expect(
			sharesLimit(scoped, { provider: "anthropic", id: "claude-sonnet-5" }),
		).toBe(false);
		expect(
			sharesLimit(scoped, { provider: "anthropic", id: "claude-opus-5-5" }),
		).toBe(true);
	});
});

describe("卡挂在哪一行", () => {
	const row = (role: string, stopReason?: string, live = false): BubbleRow =>
		({
			kind: "message",
			key: `${role}${stopReason}`,
			seq: 1,
			live,
			message: { role, content: [], ...(stopReason && { stopReason }) },
		}) as unknown as BubbleRow;
	it("最后那条失败；后面一有新内容或主人又说了话就不挂", () => {
		const failed = [row("user"), row("assistant", "error")];
		expect(heldRow(failed)).toBe(1);
		expect(heldRow([...failed, row("custom")])).toBe(1);
		expect(
			heldRow([...failed, row("assistant", undefined, true)]),
		).toBeUndefined();
		expect(heldRow([...failed, row("user")])).toBeUndefined();
		expect(heldRow([row("user"), row("assistant", "stop")])).toBeUndefined();
	});
});
