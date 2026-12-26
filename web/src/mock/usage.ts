/**
 * mock 的 `/usage`（`get_usage`、`list_reset_credits`、`redeem_reset_credit`）：三家供应商，覆盖正常、快用完、已用尽与
 * 没有限额几种窗口；兑换一次重置额度后 Anthropic 的窗口归零、额度少一个。
 */
import type {
	RpcResetCreditAccount,
	RpcResetCreditRedeemResult,
	RpcUsageResult,
} from "../omp/rpc-types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

export class MockUsage {
	private saved = 2;
	private reset = false;

	report(): RpcUsageResult {
		const now = Date.now();
		return {
			reports: [
				{
					provider: "anthropic",
					account: "owner@example.com",
					fetchedAt: now - 2 * MINUTE,
					resetCreditsAvailable: this.saved,
					limits: [
						{
							id: "anthropic:5h",
							label: "Claude 5 Hour",
							windowLabel: "5 Hour",
							usedFraction: this.reset ? 0 : 0.62,
							unit: "percent",
							resetsAt: now + 2 * HOUR + 10 * MINUTE,
						},
						{
							id: "anthropic:7d",
							label: "Claude 7 Day",
							windowLabel: "7 Day",
							usedFraction: this.reset ? 0 : 0.91,
							unit: "percent",
							resetsAt: now + 3 * DAY,
						},
					],
				},
				{
					provider: "openai-codex",
					account: "dev@example.com",
					fetchedAt: now - 5 * MINUTE,
					limits: [
						{
							id: "openai-codex:primary",
							label: "Codex 5 Hour",
							windowLabel: "5 Hour",
							used: 1_000,
							limit: 1_000,
							unit: "requests",
							status: "exhausted",
							resetsAt: now + 42 * MINUTE,
						},
						{
							id: "openai-codex:secondary",
							label: "Codex Weekly",
							windowLabel: "7 Day",
							used: 2_140,
							limit: 10_000,
							unit: "requests",
							resetsAt: now + 5 * DAY,
						},
					],
				},
				{
					provider: "openrouter",
					fetchedAt: now - MINUTE,
					limits: [
						{
							id: "openrouter:credits",
							label: "Credits",
							used: 12.4,
							unit: "usd",
						},
					],
				},
			],
			session: {
				input: 98_000,
				output: 4_200,
				cacheRead: 310_000,
				cacheWrite: 0,
				totalTokens: 412_200,
				orchestrationTokens: 0,
				premiumRequests: 0,
				cost: 0.2381,
			},
		};
	}

	credits(): { accounts: RpcResetCreditAccount[] } {
		return {
			accounts: [
				{
					label: "owner@example.com",
					provider: "anthropic",
					providerLabel: "Claude",
					availableCount: this.saved,
					redeemableCount: this.reset ? 0 : 1,
					target: { provider: "anthropic", credentialId: 7 },
					active: true,
					...(this.reset ? { unavailableReason: "限额没有用满" } : {}),
				},
			],
		};
	}

	redeem(): RpcResetCreditRedeemResult {
		if (this.reset)
			return {
				ok: false,
				code: "nothing_to_reset",
				message: "Nothing to reset",
			};
		this.reset = true;
		this.saved--;
		return { ok: true, code: "reset", message: "Reset applied" };
	}
}
