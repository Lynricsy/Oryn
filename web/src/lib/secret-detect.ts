/**
 * 粘贴文本里的疑似密钥：移植自 omp `secrets/detect.ts`、`patterns.ts`、`id.ts`（行为保持一致，便于对照）。
 * 只看文本本身，不读环境、不改任何存储。识别四类：厂商凭据形状（GitHub / OpenAI / AWS / JWT / PEM 私钥…）、
 * 连接串里的密码（`scheme://user:密码@host`）、`ENV=值` 赋值里名字像密钥的值、整段只有一个高熵 token。
 * UUID、路径、URL、邮箱、十六进制摘要、可读的标识符 / 文件名不算。
 *
 * 与 omp 不同的一处：中日韩文字不用空格分词，整句会被当成一个 token。所以先按中日韩文字与全角标点切开，逐段判断，
 * 紧贴在中文里的密钥照样认得出（{@link detectEmbeddedTokens}）。
 */

import { NotAfter } from "./not-after";

/** 密钥 id 的合法形状（与 Core 的 `SECRET_ID_RE` 一致）。 */
export const SECRET_ID_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;

/** 把用户给的名字规范化成密钥 id：小写、非法字符换成 `-`、合并连续 `-`、去首尾 `-._`、截到 64；不合法返回 undefined。 */
export function normalizeSecretId(raw: string): string | undefined {
	const normalized = raw
		.trim()
		.toLowerCase()
		.replace(/[^a-z0-9._-]+/g, "-")
		.replace(/-{2,}/g, "-")
		.replace(/^[-._]+|[-._]+$/g, "");
	// 截断可能在右端露出标点：去掉它，保证规范化幂等
	const id =
		normalized.length <= 64
			? normalized
			: normalized.slice(0, 64).replace(/[-._]+$/, "");
	return SECRET_ID_RE.test(id) ? id : undefined;
}

/** 名字像密钥的环境变量（`*_KEY`、`*_TOKEN`、`*_PASSWORD`…）。 */
const SECRET_ENV_PATTERNS =
	/(?:KEY|SECRET|TOKEN|PASSWORD|PASS|AUTH|CREDENTIAL|PRIVATE|OAUTH)(?:_|$)/i;

/**
 * 连接串里的密码：`scheme://user:密码@`。各段有长度上限、scheme 有左边界：在几 MB 的单行里也只是线性扫描
 * （否则每个位置都把后面整段吞下再回退，粘贴大段日志会卡死页面）。
 */
const URL_PASSWORD = new NotAfter(
	/[a-z0-9+.-]/,
	/[a-z][a-z0-9+.-]{0,31}:\/\//i,
	/[^/:@?#\s]{0,256}:([^/?#\s]{1,256})@/,
);

/** 常见服务商 token（同 pi-ai 的 `SENSITIVE_TOKEN_RE`）。 */
const SENSITIVE_TOKEN = new NotAfter(
	/[a-zA-Z0-9_*-]/,
	/(?=gh[opusr]_|github_pat_|glpat-|sk-)/i,
	/(?:gh[opusr]_[a-zA-Z0-9_*]{36,}|github_pat_[a-zA-Z0-9_*]{36,}|glpat-[a-zA-Z0-9_*-]{20,}|sk-proj-[a-zA-Z0-9_*-]{36,}|sk-ant-[a-zA-Z0-9_*-]{36,}|sk-[a-zA-Z0-9_*-]{48,})(?![a-zA-Z0-9_*-])/,
);

/** `head` 前后都不能紧挨着 `[A-Za-z0-9_-]` 的 token。 */
const token = (head: RegExp, rest: RegExp) =>
	new NotAfter(
		/[A-Za-z0-9_-]/,
		head,
		new RegExp(`${rest.source}(?![A-Za-z0-9_-])`),
	);

/** PEM 私钥块：BEGIN 行、正文、配对的 END 行整块。正文不跨下一个 BEGIN：重复的 BEGIN 行不会让每一个都扫到文末。 */
const PEM_PRIVATE_KEY_RE =
	/-----BEGIN [A-Z ]{0,40}PRIVATE KEY-----(?:(?!-----BEGIN )[\s\S])*?-----END [A-Z ]{0,40}PRIVATE KEY-----/g;
/** `Bearer ` 之后的值在第 1 组，整条只取下前缀：上一个值的结尾可以正好是下一个的 `Bearer`。 */
const BEARER_RE = /\bBearer (?=([A-Za-z0-9._~+/=-]{20,})(?![A-Za-z0-9_-]))/gi;

/** 厂商前缀锚定的凭据形状；没有泛化的关键字 / 熵规则（`token_expiry_seconds` 这类标识符不能误报）。 */
const CREDENTIAL_PATTERNS: readonly {
	name: string;
	pattern: NotAfter | RegExp;
}[] = [
	{ name: "Credential", pattern: SENSITIVE_TOKEN },
	{ name: "AWSAccessKey", pattern: token(/AKIA|ASIA/, /[A-Z0-9]{16}/) },
	{ name: "GoogleAPIKey", pattern: token(/AIza/, /[A-Za-z0-9_-]{30,}/) },
	{ name: "SlackToken", pattern: token(/xox[abprs]-/, /[A-Za-z0-9-]{10,}/) },
	{ name: "NpmToken", pattern: token(/npm_/, /[A-Za-z0-9]{30,}/) },
	{
		name: "StripeKey",
		pattern: token(/(?:sk|rk)_(?:live|test)_/, /[A-Za-z0-9]{20,}/),
	},
	{ name: "StripeWebhookSecret", pattern: token(/whsec_/, /[A-Za-z0-9]{20,}/) },
	{ name: "HuggingFaceToken", pattern: token(/hf_/, /[A-Za-z0-9]{30,}/) },
	{
		name: "SendGridKey",
		pattern: token(/SG\./, /[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}/),
	},
	{
		name: "JWT",
		pattern: token(
			/eyJ/,
			/[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/,
		),
	},
	{ name: "BearerToken", pattern: BEARER_RE },
	{ name: "PrivateKey", pattern: PEM_PRIVATE_KEY_RE },
];

/** 密钥种类（界面上按 i18n 的 `composerPaste.secret.kinds.<种类>` 显示；`env` 直接显示变量名）。 */
export type SecretKind =
	| "github"
	| "gitlab"
	| "anthropic"
	| "openai"
	| "aws"
	| "google"
	| "slack"
	| "npm"
	| "stripe"
	| "stripeWebhook"
	| "huggingface"
	| "sendgrid"
	| "jwt"
	| "bearer"
	| "privateKey"
	| "urlPassword"
	| "env"
	| "highEntropy";

/** 种类的英文名：作为保存时的 `label`，也据此生成建议名（`GitHub token` → `github-token`）。 */
export const SECRET_KIND_LABEL: Record<Exclude<SecretKind, "env">, string> = {
	github: "GitHub token",
	gitlab: "GitLab token",
	anthropic: "Anthropic key",
	openai: "OpenAI key",
	aws: "AWS access key",
	google: "Google API key",
	slack: "Slack token",
	npm: "npm token",
	stripe: "Stripe key",
	stripeWebhook: "Stripe webhook secret",
	huggingface: "Hugging Face token",
	sendgrid: "SendGrid key",
	jwt: "JWT",
	bearer: "Bearer token",
	privateKey: "Private key",
	urlPassword: "URL password",
	highEntropy: "High-entropy string",
};

/** omp 的模式名 → 种类；`Credential` 再按值的前缀细分。 */
const PATTERN_KIND: Record<string, Exclude<SecretKind, "env">> = {
	AWSAccessKey: "aws",
	GoogleAPIKey: "google",
	SlackToken: "slack",
	NpmToken: "npm",
	StripeKey: "stripe",
	StripeWebhookSecret: "stripeWebhook",
	HuggingFaceToken: "huggingface",
	SendGridKey: "sendgrid",
	JWT: "jwt",
	BearerToken: "bearer",
	PrivateKey: "privateKey",
};

function credentialKind(value: string): Exclude<SecretKind, "env"> {
	if (/^(?:gh[opusr]_|github_pat_)/i.test(value)) return "github";
	if (/^glpat-/i.test(value)) return "gitlab";
	if (/^sk-ant-/i.test(value)) return "anthropic";
	return "openai";
}

export interface DetectedSecretSpan {
	readonly start: number;
	readonly end: number;
	readonly value: string;
	readonly kind: "pattern" | "url-password" | "env-assignment" | "high-entropy";
	readonly secretKind: SecretKind;
	/** 种类的英文名（`GitHub token`…；ENV 赋值是变量名），保存时作为密钥的 label。 */
	readonly label: string;
	/** 建议的密钥名（已规范化）。 */
	readonly suggestedName?: string;
}

const ENV_ASSIGNMENT_RE =
	/(?:^|[\s;,])(?:export\s+)?([A-Z][A-Z0-9_]*)\s*=\s*(?:"([^"\n]{8,})"|'([^'\n]{8,})'|([^\s"'`;#]{8,}))/dg;
const PLACEHOLDER_RE = /^\$\$[\s\S]*\$\$$/;
const ENV_REFERENCE_RE = /^\$(?:[a-z_]\w*|\{[a-z_]\w*\})$/i;
const DUMMY_VALUE_RE =
	/^(?:change[-_ ]?me|your[-_ ](?:api[-_ ]?key|token|password)|replace[-_ ]?me|<[^>]*>|(.)\1*)$/iu;
const UUID_RE =
	/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const NON_SECRET_TOKEN_RE =
	/^(?:@s:|[a-z][a-z0-9+.-]*:\/\/|\.{1,2}\/|~\/|[a-z]:[\\/]|[a-z_]\w*=(?=[^=]))/i;
const EMAIL_RE = /^[^@]+@[^@]+\.[^@]+$/;
const PATH_SEGMENTS_RE = /[^/]+\/[^/]+/;
/**
 * 标识符 / slug / 文件名里以 `-` `_` `.` 分开的一段：全小写或全大写的词、4 个字母以上的大小写混合词、数字、短标签（`v2`、`1080p`）。
 * 短的大小写混合或字母数字混合段（`Xk3`、`mRt`）仍可疑：分组的恢复码与生成的 key 正是这种形状。
 */
const NAME_SEGMENT_RE =
	/^(?:[a-z]+|[A-Z]+|[a-zA-Z]{4,}|\d+|[a-zA-Z]\d{1,4}|\d{3,4}[a-zA-Z])$/;
// 可读的名字至少有一段含小写词
const NAME_WORD_RE = /[a-z]{3}/;
const NAME_SEPARATOR_RE = /[-_.]+/;
// 扩展名只能佐证文件名，不能让不可读的主干变得可读
const FILE_EXTENSION_RE = /\.(?:[a-z][a-z0-9]{0,4}|[A-Z][A-Z0-9]{0,4})$/;
const PRIORITY = {
	pattern: 0,
	"url-password": 1,
	"env-assignment": 2,
	"high-entropy": 3,
} as const;

/** 找出粘贴文本里的疑似密钥（按位置排序、互不重叠）。 */
export function detectPastedSecrets(text: string): DetectedSecretSpan[] {
	const spans: DetectedSecretSpan[] = [];
	for (const { name, pattern } of CREDENTIAL_PATTERNS) {
		for (const match of pattern instanceof NotAfter
			? pattern.matchAll(text)
			: text.matchAll(pattern)) {
			const value = match[1] ?? match[0];
			const start =
				match[1] === undefined ? match.index : match.index + match[0].length;
			const secretKind = PATTERN_KIND[name] ?? credentialKind(value);
			const label = SECRET_KIND_LABEL[secretKind];
			spans.push({
				start,
				end: start + value.length,
				value,
				kind: "pattern",
				secretKind,
				label,
				suggestedName: normalizeSecretId(label),
			});
		}
	}
	for (const match of URL_PASSWORD.matchAll(text)) {
		const value = match[1];
		if (value === undefined || value.length < 8) continue;
		// 规则以「密码@」收尾
		const end = match.index + match[0].length - 1;
		const scheme = match[0].slice(0, match[0].indexOf(":"));
		spans.push({
			start: end - value.length,
			end,
			value,
			kind: "url-password",
			secretKind: "urlPassword",
			label: SECRET_KIND_LABEL.urlPassword,
			suggestedName: normalizeSecretId(`${scheme}-password`),
		});
	}
	for (const match of text.matchAll(ENV_ASSIGNMENT_RE)) {
		const key = match[1];
		if (key === undefined || !SECRET_ENV_PATTERNS.test(key)) continue;
		const group = match[2] !== undefined ? 2 : match[3] !== undefined ? 3 : 4;
		const value = match[group];
		const range = match.indices?.[group];
		if (value === undefined || !range) continue;
		if (
			PLACEHOLDER_RE.test(value) ||
			ENV_REFERENCE_RE.test(value) ||
			DUMMY_VALUE_RE.test(value)
		)
			continue;
		spans.push({
			start: range[0],
			end: range[1],
			value,
			kind: "env-assignment",
			secretKind: "env",
			label: key,
			suggestedName: normalizeSecretId(key),
		});
	}
	if (spans.length > 1) return deduplicateSpans(spans);
	if (spans.length === 0) {
		if (NON_ASCII_BREAK_RE.test(text)) {
			// 有空白的大段文字（日志、代码）不逐段猜，免得每个编号都来问一遍
			if (!/\s/.test(text.trim())) return detectEmbeddedTokens(text);
		} else {
			const token = detectHighEntropyToken(text);
			if (token) spans.push(token);
		}
	}
	return spans;
}

/** 中日韩文字、全角标点与别的非 ASCII 字符：前后是两段。 */
const NON_ASCII_BREAK_RE = /\P{ASCII}/u;
/** 夹在文字里的一段：再按空白、括号、引号、逗号分开。 */
const FRAGMENT_RE = /(?:(?![()[\]{}<>,;"'`|\\])[!-~])+/g;
/** 线程、待办等对象的 id：短前缀 + UUID / ULID。 */
const OBJECT_ID_RE =
	/^(?!(?:sk|pk|rk|key|token|secret)[-_])[a-z]{1,8}[-_](?:[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|0[0-9A-HJKMNP-TV-Z]{25})$/i;
const DIGEST_RE = /^(?:sha\d{1,3}|md5)[:-]/i;

/** 夹在一段文字里的高熵 token（空白、中日韩文字、标点都算分隔）。比整段单个 token 更严：名字、代码、编号不能误报。 */
export function detectEmbeddedTokens(text: string): DetectedSecretSpan[] {
	const spans: DetectedSecretSpan[] = [];
	for (const match of text.matchAll(FRAGMENT_RE)) {
		// `密钥:值`、`token=值` 只看值；句末的标点不算
		const raw = match[0].replace(/[.:!?]+$/, "");
		const name = /^[a-z_][\w-]*[:=](?!\/\/)(?=[^=])/i.exec(raw)?.[0] ?? "";
		const lead =
			name && !DIGEST_RE.test(raw)
				? name.length
				: (/^[.:!?=]+/.exec(raw)?.[0].length ?? 0);
		const value = raw.slice(lead);
		if (OBJECT_ID_RE.test(value) || DIGEST_RE.test(value)) continue;
		if (!isJumbled(value)) continue;
		const token = detectHighEntropyToken(value);
		if (!token) continue;
		const start = match.index + lead;
		spans.push({ ...token, start, end: start + value.length });
	}
	return spans;
}

/** 随机串的大小写、数字换得勤；`detectHighEntropyToken`、`getUserById2` 这样的名字每个词都有好几个字母。 */
function isJumbled(value: string): boolean {
	const runs = value.match(/[A-Z]?[a-z]+|[A-Z]+|\d+/g);
	if (!runs) return false;
	const letters = runs.reduce((n, run) => n + run.length, 0);
	return letters / value.length >= 0.7 && letters / runs.length < 3;
}

/** 整段（去掉首尾空白）只有一个 token、且足够随机时才认作密钥。 */
function detectHighEntropyToken(text: string): DetectedSecretSpan | undefined {
	const value = text.trim();
	const length = value.length;
	if (length < 20 || length > 512 || /\s/.test(value)) return;
	if (
		PLACEHOLDER_RE.test(value) ||
		NON_SECRET_TOKEN_RE.test(value) ||
		EMAIL_RE.test(value) ||
		PATH_SEGMENTS_RE.test(value) ||
		UUID_RE.test(value) ||
		isHexDigest(value) ||
		isReadableName(value)
	)
		return;

	const lower = /[a-z]/.test(value);
	const upper = /[A-Z]/.test(value);
	const digit = /[0-9]/.test(value);
	const symbol = /[^a-zA-Z0-9]/.test(value);
	if (
		Number(lower) + Number(upper) + Number(digit) + Number(symbol) < 3 &&
		!(length >= 32 && digit && (lower || upper))
	)
		return;

	const counts = new Map<string, number>();
	let size = 0;
	for (const char of value) {
		counts.set(char, (counts.get(char) ?? 0) + 1);
		size++;
	}
	let entropy = 0;
	for (const count of counts.values()) {
		const p = count / size;
		entropy -= p * Math.log2(p);
	}
	if (entropy < 3.6) return;
	const start = text.length - text.trimStart().length;
	return {
		start,
		end: start + length,
		value,
		kind: "high-entropy",
		secretKind: "highEntropy",
		label: SECRET_KIND_LABEL.highEntropy,
	};
}

function isHexDigest(value: string): boolean {
	const length = value.length;
	return (
		(length === 32 || length === 40 || length === 64) &&
		/^[a-f0-9]+$/i.test(value)
	);
}

/**
 * 标识符、slug 或文件名（`PrayStation_POEM_6_DOME_v2.mp4`、带扩展名的摘要）：主干每段都是词、数字或标签，
 * 且至少一段含小写词；全大写加数字的码（`ABCD-1234-EFGH`）仍可疑。
 */
function isReadableName(value: string): boolean {
	const extension = FILE_EXTENSION_RE.exec(value);
	const stem = extension ? value.slice(0, extension.index) : value;
	if (extension && isHexDigest(stem)) return true;
	let worded = false;
	for (const segment of stem.split(NAME_SEPARATOR_RE)) {
		if (segment === "") continue;
		if (!NAME_SEGMENT_RE.test(segment)) return false;
		worded ||= NAME_WORD_RE.test(segment);
	}
	return worded;
}

/** 重叠的命中只留一个：凭据形状优先于 URL 密码、赋值，同级取更长的。 */
function deduplicateSpans(spans: DetectedSecretSpan[]): DetectedSecretSpan[] {
	spans.sort((a, b) => a.start - b.start);
	const result: DetectedSecretSpan[] = [];
	for (let i = 0; i < spans.length; ) {
		const first = spans[i] as DetectedSecretSpan;
		let end = first.end;
		let next = i + 1;
		while (
			next < spans.length &&
			(spans[next] as DetectedSecretSpan).start < end
		) {
			end = Math.max(end, (spans[next++] as DetectedSecretSpan).end);
		}
		if (next === i + 1) {
			result.push(first);
		} else {
			const group = spans
				.slice(i, next)
				.sort(
					(a, b) =>
						PRIORITY[a.kind] - PRIORITY[b.kind] ||
						b.end - b.start - (a.end - a.start),
				);
			const accepted: DetectedSecretSpan[] = [];
			for (const span of group) {
				if (
					!accepted.some(
						(other) => span.start < other.end && span.end > other.start,
					)
				)
					accepted.push(span);
			}
			for (const span of accepted.sort((a, b) => a.start - b.start))
				result.push(span);
		}
		i = next;
	}
	return result;
}

/** 拒绝像凭据、或把值本身编进去的名字（同 omp）。 */
export function isUnsafeSecretName(
	rawName: string,
	secretValue: string,
): boolean {
	if (detectPastedSecrets(rawName).length > 0) return true;
	const name = rawName.toLowerCase().replace(/[^a-z0-9]/g, "");
	if (name.length < 8) return false;
	const value = secretValue.toLowerCase().replace(/[^a-z0-9]/g, "");
	return value.length > 0 && (value.includes(name) || name.includes(value));
}
