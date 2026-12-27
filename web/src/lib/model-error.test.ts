import { describe, expect, it } from "vitest";
import i18n from "../i18n";
import { modelErrorKind, plainError } from "./model-error";

describe("modelErrorKind", () => {
	it.each([
		["429 Too Many Requests", "rateLimit"],
		["529 Overloaded", "rateLimit"],
		["401 invalid x-api-key", "auth"],
		["ECONNRESET: The socket connection was closed unexpectedly", "network"],
		["500 Internal Server Error", "server"],
		["max_tokens must be at most 500 tokens", undefined],
	])("%s", (message, kind) => {
		expect(modelErrorKind(message)).toBe(kind);
	});
});

describe("plainError", () => {
	const quota =
		'402 {"type":"error","error":{"type":"insufficient_quota","message":"budget reached"}}';

	it.each([
		quota,
		'403 {"error":{"code":"insufficient_quota"}}',
		"429 insufficient_quota: check your plan",
	])("额度用完不当成限流或密钥问题：%s", (raw) => {
		expect(plainError(i18n.t, raw)).toEqual({
			text: "模型额度用完了",
			detail: raw,
		});
	});

	it.each([
		['{"type":"error","code":"weird_thing"}'],
		["<html><body>teapot</body></html>"],
		["panic: weird\n  at a.ts:1\n  at b.ts:2"],
		["x".repeat(200)],
	])("认不出的长文、JSON、网页、多行：只说出错了，原文进详情：%s", (raw) => {
		expect(plainError(i18n.t, raw)).toEqual({ text: "出错了", detail: raw });
	});

	it("认不出但只有一短句：照原文，没有详情", () => {
		expect(plainError(i18n.t, "this message was not delivered")).toEqual({
			text: "this message was not delivered",
		});
	});
});
