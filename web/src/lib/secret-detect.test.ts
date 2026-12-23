import { describe, expect, it } from "vitest";
import {
	detectEmbeddedTokens,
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

describe("夹在文字里的密钥", () => {
	const KEY = "q7Vd2LxP9sKf4TzR8mWb3NcY6hJg1AeU";
	const GHP = "ghp_EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLE0";

	it.each([
		"把v2接口的超时改成30秒，然后重新部署一次",
		"帮我看下PR365的改动有没有问题，重点看composer部分",
		"用python写个脚本，把data目录下2024年的csv合并成一个",
		"登录页在iPhone15上按钮被挡住了，麻烦修一下",
		"日本語のテキストにabc123を入れて長い文章にする",
		"把detectHighEntropyToken(text)改成getUserById2FromCache(id)再跑一遍",
		"接着T-01a2a24d-ca95-71ef-a9dc-ae950378413a做，待办是ptd_01MAHBWP3CAYXBQJH4AE08R630",
		"镜像是sha256:4b825dc642cb6eb9a060e54bf8d69288fbee4904，提交0123456789abcdef0123456789abcdef01234567",
		"看web/src/state/ask-secrecy.ts和https://example.com/docs/setup1?tab=linux2#Install",
	])("普通句子不算：%s", (text) => {
		expect(detectPastedSecrets(text)).toEqual([]);
		expect(detectEmbeddedTokens(text)).toEqual([]);
	});

	it.each([
		[`用这个就行：${GHP}，下周我换掉`, GHP],
		[`用这个${GHP}下周我换掉`, GHP],
		[`用这个就行：${KEY}，下周我换掉`, KEY],
		[`用这个${KEY}下周我换掉`, KEY],
		[`キーは${KEY}です`, KEY],
		[`配置写token=${KEY}就行`, KEY],
	])("紧贴着文字也认得出，区间只含密钥：%s", (text, key) => {
		const spans = detectPastedSecrets(text);
		expect(spans.map((s) => s.value)).toEqual([key]);
		expect(text.slice(spans[0]?.start, spans[0]?.end)).toBe(key);
	});

	it("空格隔开的只在 detectEmbeddedTokens 里认，粘贴大段文字不逐个编号来问", () => {
		const text = `新的 key 是 ${KEY} 下周换`;
		expect(detectEmbeddedTokens(text).map((s) => s.value)).toEqual([KEY]);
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
