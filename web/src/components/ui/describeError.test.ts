/** describeError：已知错误码的文案；managed_by_oryn 点名被拦的命令并保留服务端原文（M12.1 走查问题 5）。 */
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import i18n from "../../i18n";
import type { Failure } from "../../lib/action-error";
import { OmpCommandError } from "../../realtime/socket";
import { describeError, explainError } from "./primitives";

const t = i18n.t.bind(i18n);

describe("describeError", () => {
	it.each(["github_org_restricted", "github_sso_required"] as const)(
		"建线程和关联挂载显示具体的恢复办法：%s",
		(code) => {
			expect(describeError(new ApiError(409, code, "unavailable"), t)).toBe(
				t(`errors.${code}`),
			);
		},
	);

	it("managed_by_oryn：点名斜杠命令并保留服务端原文", () => {
		const e = new OmpCommandError(
			"prompt",
			"managed_by_oryn",
			"/session delete is managed by Oryn",
		);
		const msg = describeError(e, t);
		expect(msg).toBe(
			"/session delete 由 Oryn 管理（会改动线程绑定的会话），不能直接发给 agent。服务端原文：/session delete is managed by Oryn",
		);
	});

	it("managed_by_oryn：RPC 命令同样点名", () => {
		const e = new OmpCommandError(
			"switch_session",
			"managed_by_oryn",
			"switch_session is managed by Oryn",
		);
		expect(describeError(e, t)).toMatch(/^switch_session 由 Oryn 管理/);
	});

	it("managed_by_oryn：原文对不上格式时仍附上原文；没有原文时用通用说明", () => {
		const odd = new ApiError(403, "managed_by_oryn", "blocked by policy");
		expect(describeError(odd, t)).toBe(
			"该操作由 Oryn 管理，不能直接发给 agent。服务端原文：blocked by policy",
		);
		const bare = new OmpCommandError("prompt", "managed_by_oryn", "");
		expect(describeError(bare, t)).toBe(i18n.t("errors.managed_by_oryn"));
	});

	it("英文界面同样点名", async () => {
		await i18n.changeLanguage("en");
		try {
			const e = new OmpCommandError(
				"prompt",
				"managed_by_oryn",
				"/move is managed by Oryn",
			);
			expect(describeError(e, t)).toMatch(/^\/move is managed by Oryn \(/);
		} finally {
			await i18n.changeLanguage("zh-CN");
		}
	});

	it("其它已知错误码与未知错误不受影响", () => {
		expect(
			describeError(new OmpCommandError("prompt", "timeout", "late"), t),
		).toBe(i18n.t("errors.timeout"));
		expect(describeError(new Error("boom"), t)).toBe(
			t("errors.withDetail", {
				text: t("errors.failure.unknown"),
				detail: "boom",
			}),
		);
	});

	it.each<[string, Error, Failure]>([
		["断网", new TypeError("Failed to fetch"), "offline"],
		["Safari 断网", new TypeError("Load failed"), "offline"],
		["数据库忙", new ApiError(503, "temporarily_unavailable", "x"), "busy"],
		["磁盘满", new ApiError(507, "server_disk_full", "x"), "storageFull"],
		[
			"数据库原文",
			new ApiError(500, "internal", "database is locked"),
			"server",
		],
		[
			"建环境失败",
			new ApiError(400, "orb_create_failed", "创建 orb: x"),
			"orbCreate",
		],
		["没登记的 404", new ApiError(404, "x_gone", "no such x"), "notFound"],
		["没登记的 4xx", new ApiError(422, "odd", "bad thing"), "rejected"],
	])("%s 说成中文，原始报错另给", (_, error, failure) => {
		expect(explainError(error, t)).toEqual({
			text: t(`errors.failure.${failure}`),
			detail: error.message,
		});
		// 说不清具体原因的，一句话里带上原文；其余的原文没有用处
		expect(describeError(error, t).includes(error.message)).toBe(
			["orbCreate", "rejected"].includes(failure),
		);
	});

	it("服务端用界面语言写好的说明照原样显示", async () => {
		const zh = new ApiError(400, "invalid_request", "名字不能为空");
		const en = new ApiError(400, "invalid_request", "name is required");
		expect(explainError(zh, t)).toEqual({ text: "名字不能为空" });
		expect(explainError(en, t).text).toBe(t("errors.failure.rejected"));
		await i18n.changeLanguage("en");
		try {
			expect(explainError(en, t)).toEqual({ text: "name is required" });
			expect(explainError(zh, t).text).toBe(t("errors.failure.rejected"));
		} finally {
			await i18n.changeLanguage("zh-CN");
		}
	});

	it("留存的内容丢失或损坏：说明打不开，不露出服务端英文", () => {
		const e = new ApiError(410, "kept_content_missing", "missing or damaged");
		expect(describeError(e, t)).toMatch(/丢失或损坏/);
		const unsaved = new ApiError(404, "kept_not_saved", "not saved");
		expect(describeError(unsaved, t)).toMatch(/没有存下来/);
	});
});
