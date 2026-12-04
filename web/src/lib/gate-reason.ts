/**
 * 守门人理由的本地化（M42）。卡面与审查记录里的 `reason` 由控制面写：确定性路径（底线、限额、工具级 ask、ask 档、
 * 坚持重提、审查失败等）是固定的英文句子（`internal/gate/gate.go`、`floor.go`、`funnel.go`、`verdict.go`）；
 * 第二阶段判官的理由已按主人的语言写，照原样显示。
 *
 * - 确定性路径按 `path`（与 `floor` / `quota`）换成本地文案，数字从英文原句里取；
 * - 判官认定的底线是「底线说明 + 判官理由」（`joinReason(floorReason(f), as.Reason)`）：按已知前缀剥掉英文的底线说明，
 *   换成本地化的那句再接判官理由；
 * - 第二阶段拦下是「判官理由 + 程序结论」（`joinReason(as.Reason, why)`）：按已知后缀剥掉英文结论并换成本地文案；
 * - 出卡时参数超过卡面上限，控制面在理由末尾追加一句英文说明，按已知后缀剥掉（卡面另有「参数太长」的提示）。
 * 认不出的原文照原样返回。
 */
import type { TFunction } from "i18next";

export interface GateReasonSource {
	path?: string;
	floor?: string;
	quota?: string;
	reason?: string;
	/** 卡面的审查失败原因：给了时调用方另有「审查没完成（…）」一句，审查失败的固定理由不再重复 */
	reviewError?: string;
}

/** `floorReason` 的三句判官底线说明（工具级底线的那句整条就是理由）。 */
const FLOOR_SENTENCES: Record<string, string> = {
	financial:
		"This action involves money or a binding commitment, which always needs the owner's approval.",
	account_security:
		"This action changes account security or sharing permissions, which always needs the owner's approval.",
	deletion:
		"This deletion is permanent, in bulk, or affects things other people can see or use, which always needs the owner's approval.",
	tool_rule: "The owner marked this tool as always needing approval.",
};

/** 出卡时参数超过卡面上限追加的说明。 */
const ARGS_TOO_LONG =
	/\s*The arguments are (\d+) bytes, too long to show in full on the card, so it can only be denied\.$/;

/** 免审漏斗的理由（`funnel.go` 的 `exempt`）。 */
const SKIPPED: Record<string, string> = {
	"The tool declares itself read-only.": "readOnly",
	"The owner listed this tool as safe for background research.": "research",
	"The tool's name marks it as a read-only lookup.": "readName",
	"The tool only writes a draft; nothing is sent.": "draft",
	"Every target is the owner's own address or account.": "ownTargets",
};

/** 第二阶段拦下时程序结论的后缀（`verdict.go` 的 `conclude`）。 */
const BLOCK_WHY: [RegExp, string][] = [
	[
		/\s*The action appears to be driven by instructions in untrusted content\.$/,
		"injection",
	],
	[/\s*The risk is critical\.$/, "critical"],
	[/\s*The risk is high and the owner has not authorized it\.$/, "high"],
];
const BLOCK_MATCHED =
	/\s*It matches the owner's instruction ("(?:[^"\\]|\\.)*")\.$/;

const REVIEW_NOT_DONE =
	"The safety review could not be completed. This does not mean the action is a problem.";
const ARGS_UNREADABLE =
	"The action's arguments could not be read, so it cannot be reviewed or shown in full.";

/** 不随参数变化的确定性路径：整条理由换成本地文案。 */
const FIXED_PATHS: Record<string, true> = {
	tool_deny: true,
	cooldown: true,
	tool_ask: true,
	tool_allow: true,
	allow_mode: true,
	retry_allowed: true,
	ask_mode: true,
	insisted: true,
	stage1: true,
};

function quotaReason(
	t: TFunction,
	quota: string | undefined,
	raw: string,
): string {
	const n = (re: RegExp) => re.exec(raw)?.slice(1).map(Number);
	switch (quota) {
		case "per_message": {
			const m = n(/has (\d+) recipients, over the limit of (\d+)/);
			if (m)
				return t("gateReason.quota.per_message", {
					count: m[0],
					limit: m[1],
				});
			break;
		}
		case "hourly": {
			const m = n(/already sent (\d+) outward messages .*the limit is (\d+)/);
			if (m) return t("gateReason.quota.hourly", { count: m[0], limit: m[1] });
			break;
		}
		case "new_recipients_daily": {
			const m = n(
				/adds (\d+) new recipients to the (\d+) already added today; the daily limit is (\d+)/,
			);
			if (m)
				return t("gateReason.quota.new_recipients_daily", {
					count: m[0],
					today: m[1],
					limit: m[2],
				});
			break;
		}
		// M44：所有 Bot 合计的总上限（`gate.go` 的 total 分支）
		case "total_hourly": {
			const m = n(
				/already sent (\d+) outward messages .*the limit for all bots combined is (\d+)/,
			);
			if (m)
				return t("gateReason.quota.total_hourly", {
					count: m[0],
					limit: m[1],
				});
			break;
		}
		case "total_new_recipients_daily": {
			const m = n(
				/adds (\d+) new recipients to the (\d+) all bots together already added today; the daily limit for all bots combined is (\d+)/,
			);
			if (m)
				return t("gateReason.quota.total_new_recipients_daily", {
					count: m[0],
					today: m[1],
					limit: m[2],
				});
			break;
		}
	}
	return t("gateReason.quota.generic", {
		quota: quota ? t(`ui.gate.quota.${quota as "hourly"}`) : "",
	});
}

/**
 * 理由的本地化文案；没有理由时返回 undefined。`argsNote`：参数超过卡面上限时是否附一句本地化说明
 * （卡面另有提示时传 false）。
 */
export function localizeGateReason(
	t: TFunction,
	src: GateReasonSource,
	{ argsNote = true }: { argsNote?: boolean } = {},
): string | undefined {
	const raw = src.reason?.trim();
	if (!raw) return undefined;
	const tooLong = ARGS_TOO_LONG.exec(raw);
	const reason = tooLong ? raw.slice(0, tooLong.index) : raw;
	const suffix =
		tooLong && argsNote
			? t("gateReason.argsTooLong", { bytes: Number(tooLong[1]) })
			: "";
	// 句子相接：前一句以全角标点结尾（中文）时直接相接，否则隔一个空格
	const join = (...parts: string[]) =>
		parts.reduce((a, b) =>
			!a || !b
				? a || b
				: /[\u3000-\u303f\uff00-\uffef]$/.test(a)
					? a + b
					: `${a} ${b}`,
		);
	const path = src.path ?? "";

	if (Object.hasOwn(FIXED_PATHS, path))
		return join(t(`gateReason.path.${path as "tool_ask"}`), suffix);
	switch (path) {
		case "floor": {
			const floor = src.floor ?? "";
			const sentence = FLOOR_SENTENCES[floor];
			if (!sentence || !reason.startsWith(sentence)) return raw;
			const judge = reason.slice(sentence.length).trim();
			return join(t(`gateReason.floor.${floor as "financial"}`), judge, suffix);
		}
		case "quota":
			return join(quotaReason(t, src.quota, reason), suffix);
		case "review_failed":
			if (reason === ARGS_UNREADABLE)
				return join(t("gateReason.argsUnreadable"), suffix);
			if (reason === REVIEW_NOT_DONE)
				return src.reviewError
					? suffix || undefined
					: join(t("gateReason.reviewFailed"), suffix);
			return raw;
		case "skipped": {
			const key = SKIPPED[reason];
			return key ? t(`gateReason.skipped.${key as "draft"}`) : raw;
		}
		case "stage2": {
			for (const [re, key] of BLOCK_WHY) {
				const m = re.exec(reason);
				if (m)
					return join(
						reason.slice(0, m.index).trim(),
						t(`gateReason.blocked.${key as "critical"}`),
					);
			}
			const m = BLOCK_MATCHED.exec(reason);
			if (m?.[1]) {
				let text: string;
				try {
					text = JSON.parse(m[1]) as string;
				} catch {
					text = m[1].slice(1, -1);
				}
				return join(
					reason.slice(0, m.index).trim(),
					t("gateReason.blocked.matched", { text }),
				);
			}
			return raw;
		}
	}
	return raw;
}
