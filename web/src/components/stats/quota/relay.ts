/**
 * 反代读来的额度：换成和直接登录同一种账号，以及「这份额度给哪些模型用」。
 * 账号名、套餐、窗口名都是对方写的文字，只当纯文本显示。
 */
import type { Schemas } from "../../../api/client";
import type { CatalogModel } from "../../../api/model-catalog-queries";
import type {
	RelayQuota,
	RelayQuotaAccount,
	RelayQuotaReading,
} from "../../../api/relay-quota-queries";
import { type Brand, modelBrand } from "../../../lib/model-brand";
import type { QuotaAccount } from "./quota";

interface Vendor {
	name: string;
	/** ModelLogo 的供应商名；模型属于这个品牌的归它 */
	brand: Brand | "stencil";
	/** 直接登录同一家时的供应商键 */
	login?: string;
	/** 一份额度管几家模型，不能按厂家对 */
	many?: true;
}

const VENDORS: Record<string, Vendor> = {
	claude: { name: "Claude Code", brand: "anthropic", login: "anthropic" },
	chatgpt: { name: "Codex", brand: "openai", login: "openai-codex" },
	gemini: { name: "Gemini", brand: "gemini" },
	antigravity: {
		name: "Antigravity",
		brand: "gemini",
		login: "antigravity",
		many: true,
	},
	stencil: { name: "Stencil", brand: "stencil", login: "stencil", many: true },
	grok: { name: "Grok", brand: "xai" },
	kimi: { name: "Kimi", brand: "moonshot" },
	glm: { name: "GLM", brand: "zhipu" },
};

/** 设置里那个供应商的额度弹窗 */
export const relaySettingsUrl = (provider: string): string =>
	`/settings/provider-logins?provider=custom&quota=${encodeURIComponent(provider)}`;

/** 一个供应商读到的账号；没认出厂家的用对方写的名字当标题。 */
export function relayAccounts(
	provider: string,
	reading: RelayQuotaReading,
): QuotaAccount[] {
	return reading.accounts.map((a, i) => {
		const vendor = a.vendor ? VENDORS[a.vendor] : undefined;
		const stale =
			Boolean(reading.error) || (a.error !== undefined && !expired(a));
		return {
			// 同名的账号键相同，靠序号分开
			key: `relay:${provider}:${a.key}:${i}`,
			// 账本里的供应商名
			provider,
			name: vendor?.name ?? a.name,
			logo: vendor?.brand ?? "",
			who: vendor ? a.name : "",
			plan: a.plan,
			at: a.seenAt ?? reading.readAt,
			disabled: expired(a),
			stale,
			// 这个供应商的用量全算它的，才拿账本对；反代常常几家混用，只有 codex-lb 说得准
			sole: reading.source === "codex_lb" && reading.accounts.length === 1,
			settings: relaySettingsUrl(provider),
			relay: { provider, key: a.key },
			windows: a.windows.map((w, j) => ({
				key: `${j}`,
				ms: w.windowMs,
				label: w.label ?? "",
				named: !vendor,
				scope: w.model ?? "",
				used: w.usedFraction,
				resetsAt: w.resetsAt,
				amount:
					w.used === undefined
						? undefined
						: { used: w.used, limit: w.limit, unit: w.unit ?? "" },
			})),
		};
	});
}

const expired = (a: RelayQuotaAccount) => a.error === "login_expired";

/** 直接登录的那份也能读：厂家相同、邮箱相同就是同一个账号，额度页只留直接登录的。登录失效的不算，两份都列。 */
export function alsoSignedIn(
	a: RelayQuotaAccount,
	logins: Schemas["ProviderLoginList"] | undefined,
	antigravityEmail?: string,
): boolean {
	const login = a.vendor && VENDORS[a.vendor]?.login;
	if (!login || !a.name.includes("@")) return false;
	const name = a.name.toLowerCase();
	if (login === "antigravity") return antigravityEmail?.toLowerCase() === name;
	return Boolean(
		logins?.providers
			.find((p) => p.provider === login)
			?.accounts.some((x) => !x.disabled && x.email?.toLowerCase() === name),
	);
}

// ---------------------------------------------------------------- 给哪些模型用

const BRAND_NAMES: Partial<Record<Brand, string>> = {
	anthropic: "Claude",
	openai: "GPT",
	gemini: "Gemini",
	xai: "Grok",
	deepseek: "DeepSeek",
	qwen: "Qwen",
	moonshot: "Kimi",
	zhipu: "GLM",
	mistral: "Mistral",
	meta: "Llama",
	minimax: "MiniMax",
	doubao: "Doubao",
	wenxin: "ERNIE",
	hunyuan: "Hunyuan",
	ibm: "Granite",
	ai21: "Jamba",
};

export interface Family {
	brand: Brand;
	name: string;
	count: number;
}

/** 一个供应商的对话模型，按厂家分；看不出厂家的单列 id。 */
export interface ProviderModels {
	total: number;
	families: Family[];
	odd: string[];
}

export function providerModels(
	models: readonly CatalogModel[],
	provider: string,
): ProviderModels {
	const families = new Map<Brand, number>();
	const odd: string[] = [];
	let total = 0;
	for (const m of models) {
		if (m.provider !== provider || m.kind !== "chat") continue;
		total++;
		const brand = modelBrand(m.id);
		if (brand) families.set(brand, (families.get(brand) ?? 0) + 1);
		else odd.push(m.id);
	}
	return {
		total,
		families: [...families]
			.map(([brand, count]) => ({
				brand,
				count,
				name:
					BRAND_NAMES[brand] ??
					`${brand.slice(0, 1).toUpperCase()}${brand.slice(1)}`,
			}))
			.sort((a, b) => b.count - a.count || a.name.localeCompare(b.name)),
		odd: odd.sort(),
	};
}

/** 不用主人动手就能对上的：账号和模型是同一家；或只有一个账号、模型也只有一家。猜不准时 undefined。 */
export function autoBinding(
	account: RelayQuotaAccount,
	siblings: number,
	models: ProviderModels,
): string[] | undefined {
	const vendor = account.vendor ? VENDORS[account.vendor] : undefined;
	const brand =
		vendor && !vendor.many
			? models.families.find((f) => f.brand === vendor.brand)?.brand
			: undefined;
	if (brand) return [`brand:${brand}`];
	const [only, ...rest] = models.families;
	return siblings === 1 && only && rest.length === 0 && models.odd.length === 0
		? [`brand:${only.brand}`]
		: undefined;
}

/** 这份额度现在给哪些模型用；单独地址可能管着别处的账号，没确认过不自动对。 */
export function bindingOf(
	quota: Pick<RelayQuota, "mode" | "bindings" | "reading">,
	account: RelayQuotaAccount,
	models: ProviderModels,
): { list: string[]; auto: boolean } {
	const own = quota.bindings[account.key];
	if (own) return { list: own, auto: false };
	const list =
		quota.mode === "url"
			? undefined
			: autoBinding(account, quota.reading.accounts.length, models);
	return { list: list ?? [], auto: true };
}

export function bindingCovers(list: readonly string[], model: string): boolean {
	const brand = modelBrand(model);
	return list.some(
		(v) =>
			v === "*" ||
			v === `model:${model}` ||
			(brand !== null && v === `brand:${brand}`),
	);
}
