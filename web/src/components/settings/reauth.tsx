/**
 * 敏感操作前的重新验证（5 分钟内有效）：设置 → 账户的 Passkey / 密码 / 恢复码，以及设置 → 访问令牌共用。
 * 验证方式按可用的来：只有 Passkey → 先弹一次确认，用户点「用 Passkey 验证」后才发起系统提示（每次系统提示之前都有一次点击，
 * Safari 不会因缺少用户手势而拒绝）；已启用密码登录 → 弹对话框收密码与验证码，同时有可用的 Passkey 时对话框里也能改用 Passkey。
 * 用户在系统提示里取消（`NotAllowedError`）或关掉验证对话框都不算错误。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { passkeyKeys, passwordReauth, reauth } from "../../api/auth-queries";
import type { Schemas } from "../../api/client";
import { qk } from "../../api/queries";
import { confirmAction } from "../../lib/confirm";
import { isTotpCode, TotpCodeInput } from "../PasswordTotp";
import { Button, Dialog, ErrorText, Field, TextInput } from "../ui/primitives";

/** 缓存里的验证有效期至少还要剩这么久才直接放行，免得请求到达服务端时恰好过期。 */
const REAUTH_MARGIN_MS = 5_000;

/**
 * 确保当前会话在有效期内验证过；用户取消返回 false，验证失败照常抛错。
 * `force`：不看缓存里的有效期，直接验证（服务端刚回了 `reauth_required`，缓存已不可信）。
 */
export type EnsureVerified = (opts?: { force?: boolean }) => Promise<boolean>;

/** 设置类异步动作（同 `useAsync`），但用户在系统提示里取消时不记错误；`run` 返回是否成功完成。 */
export function useCeremony() {
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const run = async (fn: () => Promise<unknown>): Promise<boolean> => {
		setBusy(true);
		setError(null);
		try {
			await fn();
			return true;
		} catch (e) {
			// 用户在系统的 Passkey 提示里取消或超时：浏览器抛 `NotAllowedError`，不当作错误显示
			if (!(e instanceof Error && e.name === "NotAllowedError")) setError(e);
			return false;
		} finally {
			setBusy(false);
		}
	};
	return { busy, error, run };
}

/**
 * 重新验证对话框（已启用密码登录时）：密码 + 验证码；`passkey` 时还可改用 Passkey。
 * 验证失败留在对话框里显示错误并清空验证码（同一个码只能用一次）；关掉对话框 = 取消。
 */
function VerifyDialog({
	passkey,
	onDone,
}: {
	passkey: boolean;
	onDone: (ok: boolean) => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const formId = useId();
	const [password, setPassword] = useState("");
	const [code, setCode] = useState("");
	const op = useCeremony();
	const valid = password !== "" && isTotpCode(code);
	const withPassword = async () => {
		if (!valid) return;
		if (await op.run(() => passwordReauth(qc, { password, code })))
			onDone(true);
		else setCode("");
	};
	const withPasskey = async () => {
		if (await op.run(() => reauth(qc))) onDone(true);
	};
	return (
		<Dialog
			open
			onClose={() => onDone(false)}
			title={t("account.passkeys.verifyTitle")}
			footer={
				<>
					<Button onClick={() => onDone(false)}>{t("common.cancel")}</Button>
					{passkey && (
						<Button pending={op.busy} onClick={() => void withPasskey()}>
							{t("account.passkeys.verifyAction")}
						</Button>
					)}
					<Button
						type="submit"
						form={formId}
						variant="primary"
						pending={op.busy}
						disabled={!valid}
					>
						{t("account.password.verifyAction")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-3"
				onSubmit={(e) => {
					e.preventDefault();
					void withPassword();
				}}
			>
				<p className="text-muted text-sm">{t("account.password.verifyBody")}</p>
				<Field label={t("auth.password")}>
					<TextInput
						type="password"
						autoFocus
						autoComplete="current-password"
						value={password}
						onChange={(e) => setPassword(e.target.value)}
					/>
				</Field>
				<TotpCodeInput value={code} onChange={setCode} />
				<ErrorText error={op.error} />
			</form>
		</Dialog>
	);
}

/**
 * 重新验证：缓存里还剩 5 秒以上直接放行（`force` 时不看缓存）；否则按可用方式验证——只有 Passkey 时先确认再发起系统提示，
 * 已启用密码登录时打开 `VerifyDialog`（能用 Passkey 时对话框里可改用 Passkey）。`dialog` 要渲染出来。
 */
export function useEnsureVerified(webauthn: boolean): {
	ensureVerified: EnsureVerified;
	dialog: ReactNode;
} {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const [pending, setPending] = useState<{
		passkey: boolean;
		resolve: (ok: boolean) => void;
	} | null>(null);
	const ensureVerified: EnsureVerified = async (opts) => {
		if (!opts?.force) {
			const until =
				qc.getQueryData<Schemas["PasskeyList"]>(passkeyKeys.list)
					?.reauthValidUntil ?? null;
			if (until !== null && until - Date.now() > REAUTH_MARGIN_MS) return true;
		}
		const me = qc.getQueryData<Schemas["Me"]>(qk.me);
		if (me?.passwordEnabled) {
			const passkey = webauthn && me.passkeyCount !== 0;
			return new Promise((resolve) => setPending({ passkey, resolve }));
		}
		if (
			!(await confirmAction({
				title: t("account.passkeys.verifyTitle"),
				body: t("account.passkeys.verifyBody"),
				action: t("account.passkeys.verifyAction"),
			}))
		)
			return false;
		await reauth(qc);
		return true;
	};
	const dialog = pending && (
		<VerifyDialog
			passkey={pending.passkey}
			onDone={(ok) => {
				pending.resolve(ok);
				setPending(null);
			}}
		/>
	);
	return { ensureVerified, dialog };
}
