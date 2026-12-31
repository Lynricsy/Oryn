/** 反代的额度为什么读不到：设置、额度页、输入框底部同一个说法。 */
import type { TFunction } from "i18next";
import type { RelayQuotaReading } from "../../../api/relay-quota-queries";

export type RelayFailure = Pick<RelayQuotaReading, "source" | "error">;

/** sub2api 填的是管理密钥，同样的状态码要说另一句 */
const SUB2API_OWN = ["unauthorized", "not_found", "no_key"] as const;

export const sub2apiOwn = (r: RelayFailure) =>
	r.source === "sub2api"
		? SUB2API_OWN.find((c) => c === r.error?.code)
		: undefined;

export function relayErrorName(r: RelayFailure, t: TFunction): string {
	const own = sub2apiOwn(r);
	if (own) return t(`relayQuota.sub2api.error.${own}`);
	return r.error ? t(`relayQuota.error.${r.error.code}`) : "";
}
