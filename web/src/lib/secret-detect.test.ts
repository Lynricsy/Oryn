import { describe, expect, it } from "vitest";
import {
	detectPastedSecrets,
	isUnsafeSecretName,
	normalizeSecretId,
} from "./secret-detect";

// 拼接出来，免得这份测试文件自己被密钥扫描当成泄漏
const stripeKey = ["sk", "test", "ABCDEFGHIJKLMNOPQRSTUVWXYZ1234"].join("_");
const githubToken = `ghp_${"aB3dE5fG7hJ9kL1mN2pQ4rS6tU8vW0xY2zA4"}`;
const openaiKey = `sk-proj-${"Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv1Wx2Yz3"}`;
const awsKey = ["AKIA", "IOSFODNN7EXAMPLE"].join("");
const jwt = [
	"eyJhbGciOiJIUzI1NiJ9",
	"eyJzdWIiOiIxMjM0NTY3ODkwIn0",
	"dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
].join(".");
const highEntropy = "aB9$kL2mN8pQ4rT7vW1xZ3";

describe("detectPastedSecrets", () => {
	it("认出厂商凭据并给出友好种类名与建议名：GitHub、OpenAI、Anthropic、AWS、JWT", () => {
		const anthropicKey = `sk-ant-${"Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv1Wx2Yz3"}`;
		for (const [value, secretKind, label, suggestedName] of [
			[githubToken, "github", "GitHub token", "github-token"],
			[openaiKey, "openai", "OpenAI key", "openai-key"],
			[anthropicKey, "anthropic", "Anthropic key", "anthropic-key"],
			[awsKey, "aws", "AWS access key", "aws-access-key"],
			[jwt, "jwt", "JWT", "jwt"],
		] as const) {
			const text = `token: ${value} 用这个`;
			expect(detectPastedSecrets(text)).toEqual([
				expect.objectContaining({
					value,
					kind: "pattern",
					secretKind,
					label,
					suggestedName,
					start: text.indexOf(value),
				}),
			]);
		}
	});

	it("按粘贴顺序给出精确的值区间：URL 密码、ENV 赋值、凭据", () => {
		const text = `🔒 postgres://u:supersecretpw@db\nexport API_TOKEN="my_real_secret_val"; ${stripeKey}`;
		const expected = [
			{
				value: "supersecretpw",
				kind: "url-password",
				suggestedName: "postgres-password",
			},
			{
				value: "my_real_secret_val",
				kind: "env-assignment",
				suggestedName: "api_token",
			},
			{ value: stripeKey, kind: "pattern", suggestedName: "stripe-key" },
		];
		expect(detectPastedSecrets(text)).toEqual(
			expected.map((span) => {
				const start = text.indexOf(span.value);
				return expect.objectContaining({
					...span,
					start,
					end: start + span.value.length,
				});
			}),
		);
	});

	it("重叠时凭据形状优先于 URL 密码与 ENV 值", () => {
		const text = [
			`API_TOKEN='${stripeKey}'`,
			`postgres://u:${stripeKey}@db`,
			'DATABASE_PASSWORD="postgres://u:supersecretpw@db"',
			`Bearer ${stripeKey}`,
		].join("\n");
		expect(
			detectPastedSecrets(text).map(({ kind, value }) => [kind, value]),
		).toEqual([
			["pattern", stripeKey],
			["pattern", stripeKey],
			["url-password", "supersecretpw"],
			["pattern", stripeKey],
		]);
	});

	it("PEM 私钥整块认出，赋值只取值", () => {
		const pem = [
			["-----BEGIN ", "PRIVATE KEY", "-----"].join(""),
			"synthetic-pem-body",
			["-----END ", "PRIVATE KEY", "-----"].join(""),
		].join("\n");
		const text = `${pem}\nAPI_PASSWORD='quoted value with spaces'; AUTH_TOKEN=bare-secret-value`;
		expect(
			detectPastedSecrets(text).map(({ value, kind, suggestedName }) => [
				value,
				kind,
				suggestedName,
			]),
		).toEqual([
			[pem, "pattern", "private-key"],
			["quoted value with spaces", "env-assignment", "api_password"],
			["bare-secret-value", "env-assignment", "auth_token"],
		]);
	});

	it("没配对 END 的 BEGIN 行不吞掉后面的完整私钥块；长串之后的连接串密码照认", () => {
		const begin = ["-----BEGIN ", "PRIVATE KEY", "-----"].join("");
		const pem = [
			begin,
			"synthetic-pem-body",
			["-----END ", "PRIVATE KEY", "-----"].join(""),
		].join("\n");
		// 前面一堆残缺的 BEGIN 行：只认最后那个配对完整的块
		const text = `${`${begin}\n`.repeat(3)}${pem}`;
		expect(detectPastedSecrets(text).map((s) => s.value)).toEqual([pem]);
		// 长长一串 scheme 字符之后的正常连接串：密码区间不变
		const url = `${"a".repeat(5000)} postgres://u:hunter2hunter2@db`;
		expect(detectPastedSecrets(url).map((s) => [s.start, s.value])).toEqual([
			[url.indexOf("hunter2"), "hunter2hunter2"],
		]);
	});

	it("高熵只认整段单个 token，并保留去空白后的偏移", () => {
		expect(detectPastedSecrets(`  ${highEntropy}\r\n`)).toEqual([
			{
				value: highEntropy,
				kind: "high-entropy",
				secretKind: "highEntropy",
				label: "High-entropy string",
				start: 2,
				end: 2 + highEntropy.length,
			},
		]);
		expect(detectPastedSecrets(`unstructured text ${highEntropy}`)).toEqual([]);
		for (const token of [
			"Xk3pQ9aZ_m2Rt7Lw-8vNc4Hy",
			"Xk3-pQ9-aZ2-mRt-7Lw-vNc-4Hy",
			"ABCD-1234-EFGH-5678-IJKL",
		]) {
			expect(
				detectPastedSecrets(token).map(({ kind, value }) => [kind, value]),
			).toEqual([["high-entropy", token]]);
		}
	});

	it.each([
		"b171dfad5291605864ea5ab6d0fd85e226b0bc3b",
		"de305d54-75b4-431b-adb2-eb6b9e546014",
		"/usr/local/bin/file.ts",
		"relative8/path3/to/lib17/File33.ts",
		"C:\\Users\\a1B2c3D4e5F6g7H8\\file.txt",
		"https://example.com/foo/bar",
		"RandomA5b6C7d8E9f0@example.com",
		"camelCaseLongIdentifierName",
		"a-long-but-readable-kebab-identifier",
		"PrayStation_POEM_6_DOME_v2.mp4",
		"Screenshot_2026-12-03_11-49-51.png",
		"d41d8cd98f00b204e9800998ecf8427e.JPG",
		"@s:random-a1B2c3D4e5F6g7h8",
		"API_KEY=changeme",
		"API_KEY=your_api_key",
		"API_KEY=aaaaaaaaaaaaaaaaaaaaaa",
		"API_KEY=<your-api-key>",
		"API_KEY=$MY_SECRET_VALUE",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"Ab1Ab1Ab1Ab1Ab1Ab1Ab1Ab1",
		"把这个函数改成异步的，然后跑一下测试",
		"token_expiry_seconds = 3600",
	])("不误报 %s", (text) => {
		expect(detectPastedSecrets(text)).toEqual([]);
	});
});

describe("normalizeSecretId / isUnsafeSecretName", () => {
	it("规范化名字，非法时返回 undefined", () => {
		expect(normalizeSecretId("  GitHub Token!! ")).toBe("github-token");
		expect(normalizeSecretId("--a..b--")).toBe("a..b");
		expect(normalizeSecretId("！！")).toBeUndefined();
		expect(normalizeSecretId(`${"a".repeat(63)}-x`)).toBe("a".repeat(63));
	});

	it("拒绝把值本身当名字", () => {
		expect(isUnsafeSecretName(stripeKey, "different value")).toBe(true);
		expect(
			isUnsafeSecretName("service-SUPER_SECRET_PW-2026", "supersecretpw"),
		).toBe(true);
		expect(isUnsafeSecretName("database-password", "supersecretpw")).toBe(
			false,
		);
	});
});
