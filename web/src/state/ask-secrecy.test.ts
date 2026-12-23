/** 提问里的敏感判定：判错的后果是密码、卡号写进 sessionStorage 或随输入框草稿明文同步。拿不准的也不写盘。 */
import { expect, it } from "vitest";
import { secrecyOf, withOptions } from "./ask-drafts";

it.each([
	["请输入 PIN 码", "secret"],
	["请填收到的验证码（6 位）：", "secret"],
	["短信校验码", "secret"],
	["Enter the OTP", "secret"],
	["One-time code", "secret"],
	["把助记词贴在这里", "memory"],
	["钱包的助记词", "secret"],
	["Seed phrase", "secret"],
	["恢复码", "secret"],
	["Recovery codes", "secret"],
	["SSH private key", "secret"],
	["部署用的 SSH key？", "secret"],
	["密码是什么", "memory"],
	["What is your PIN?", "memory"],
	["银行卡号", "memory"],
	["Card number", "memory"],
	["cardNumber", "memory"],
	["userOTP", "secret"],
	["2FA code", "secret"],
	["你的 2FA 是多少", "memory"],
	["cvv2Code", "memory"],
	["身份证号", "memory"],
])("%s → %s", (label, want) => {
	expect(secrecyOf(label)).toBe(want);
});

it.each([
	"报告叫什么？",
	"Which hotpink shade?",
	"用哪个主键？",
	"Shipping address",
	"Seeding strategy",
	"Discard the changes?",
	"代码放在哪个目录",
])("普通问题照常保存：%s", (label) => {
	expect(secrecyOf(label)).toBe("keep");
});

it("题干看不出来时看选项：提到密码的只留在内存；普通选项照常保存；不降低题干已判定的", () => {
	expect(withOptions("keep", ["用密码登录", "用 Passkey"])).toBe("memory");
	expect(withOptions("keep", ["甲", "乙"])).toBe("keep");
	expect(withOptions("secret", ["甲"])).toBe("secret");
});
