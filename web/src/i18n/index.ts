import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import zhCN from "./locales/zh-CN.json";

export type Locale = "zh-CN" | "en";

export const fallbackLocale: Locale = "zh-CN";

/** 按系统语言偏好挑选第一个受支持的界面语言；都不匹配时回退到 zh-CN。 */
export function detectLocale(preferred: readonly string[]): Locale {
	for (const tag of preferred) {
		const lower = tag.toLowerCase();
		if (lower.startsWith("zh")) return "zh-CN";
		if (lower.startsWith("en")) return "en";
	}
	return fallbackLocale;
}

function systemLanguages(): readonly string[] {
	if (typeof navigator === "undefined") return [];
	if (navigator.languages?.length) return navigator.languages;
	// Bun 的 navigator 没有语言（截图等脚本经 mock 间接导入本模块）
	return navigator.language ? [navigator.language] : [];
}

const LANGUAGE_STORAGE_KEY = "oryn.language";

function isLocale(value: string | null | undefined): value is Locale {
	return value === "zh-CN" || value === "en";
}

function readStoredLocale(): Locale | null {
	if (typeof localStorage === "undefined") return null;
	try {
		const v = localStorage.getItem(LANGUAGE_STORAGE_KEY);
		return isLocale(v) ? v : null;
	} catch {
		return null;
	}
}

function writeStoredLocale(lng: string): void {
	if (typeof localStorage === "undefined" || !isLocale(lng)) return;
	try {
		localStorage.setItem(LANGUAGE_STORAGE_KEY, lng);
	} catch {
		// 隐私模式或存储受限时忽略本地缓存
	}
}

const initialLocale = readStoredLocale() ?? detectLocale(systemLanguages());

let enLoading: Promise<void> | null = null;

/** 英文词典按需加载，避免中文首屏白白下载解析 370KB 英文 JSON。 */
function ensureLocaleBundle(lng: string | undefined): Promise<void> | null {
	if (lng !== "en" || i18n.hasResourceBundle("en", "translation")) return null;
	enLoading ??= import("./locales/en.json")
		.then((mod) => {
			i18n.addResourceBundle("en", "translation", mod.default, true, true);
		})
		.catch((err) => {
			enLoading = null;
			throw err;
		});
	return enLoading;
}

void i18n.use(initReactI18next).init({
	resources: {
		"zh-CN": { translation: zhCN },
	},
	partialBundledLanguages: true,
	lng: initialLocale,
	fallbackLng: fallbackLocale,
	interpolation: { escapeValue: false },
});

const rawChangeLanguage = i18n.changeLanguage.bind(i18n);
i18n.changeLanguage = ((
	lng?: string,
	callback?: Parameters<typeof rawChangeLanguage>[1],
) => {
	const loading = ensureLocaleBundle(lng);
	if (!loading) return rawChangeLanguage(lng, callback);
	return loading.then(() => rawChangeLanguage(lng, callback));
}) as typeof i18n.changeLanguage;

const initialReady =
	initialLocale === "en"
		? ensureLocaleBundle("en")?.then(() => {
				if (i18n.language === "en") return rawChangeLanguage("en");
				return undefined;
			})
		: null;

/** 入口挂载前等待初始语言词典就绪（中文立即返回，英文无闪烁）。 */
export async function ensureInitialLocale(): Promise<void> {
	if (initialReady) await initialReady;
}

if (typeof document !== "undefined") {
	document.documentElement.lang = initialLocale;
}

i18n.on("languageChanged", (lng) => {
	if (typeof document !== "undefined") {
		document.documentElement.lang = lng;
	}
	writeStoredLocale(lng);
});

export default i18n;
