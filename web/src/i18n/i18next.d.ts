import type { DefaultNamespace, Namespace, TOptions } from "i18next";
import type zhCN from "./locales/zh-CN.json";

// 以 zh-CN 为基准为 t() 提供 key 类型检查
declare module "i18next" {
	interface CustomTypeOptions {
		defaultNS: "translation";
		resources: { translation: typeof zhCN };
	}

	// 给了 defaultValue 的调用本来就接受任意键（多是运行时拼出来的），这里直接认作 string。
	// 走 i18next 自带的重载时，拼出来的键对不上，每处调用都要把全部一万多个键的返回类型推一遍，
	// 实例化次数会多出两倍、占满 Node 默认约 4 GB 的堆。没给 defaultValue 的调用不受影响，照常核对键
	interface TFunctionNonStrict<
		Ns extends Namespace = DefaultNamespace,
		KPrefix = undefined,
	> {
		// biome-ignore lint/style/useShorthandFunctionType: 要与 i18next 的同名接口合并，不能写成 type
		(
			key: string | string[],
			options: TOptions & {
				defaultValue: string;
				// 这两种返回的不是字符串，仍走自带的重载
				returnObjects?: false;
				returnDetails?: false;
			},
		): string;
	}
}
