/**
 * 两种询问，都不影响服务端发往主人所配置服务的请求：
 *
 * - IosConsentDialog：只在 iOS App 里出现（App Store 审核指南 5.1.2(i)：把个人数据发给第三方 AI 之前要说明去向并征得
 *   明确同意）。整页拦住，不能用 Esc 或点遮罩关闭；按用途列出每个接收方（名称 + 主机），说明发送什么、为什么，数据从主人的
 *   Oryn 服务器直接发出、Oryn 的开发者收不到，并链接隐私政策。同意只记在这台设备上，同意一次后不再问（新增服务商也不问）；
 *   不同意就只能更换服务器。拿不到接收方清单时同样拦住并给出重试。健康数据（M57）是框里单独的一项，缺省不勾，不勾也能
 *   继续；勾了才另记一份同意，接着弹系统授权页。
 * - WebAccessDialog：助手联网开着、服务器上还没有同意时，各端都会问（`required`）。目标是任意公网网站，不是主人配置的服务；
 *   选「暂不允许」就关掉助手联网、不再问，在设置里重新打开时再问。
 */
import { type UseQueryResult, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type AiDataConsent,
	type AiDataPurpose,
	type AiDataRecipient,
	agreeWebAccess,
	aiDataConsentKey,
	earlierConsentAt,
	inIosApp,
	saveIosConsent,
	useAiDataConsent,
	useAiDataConsentInvalidation,
	useIosConsentAt,
	WEB_RECIPIENT_ID,
} from "../../api/ai-consent-queries";
import { usePatchAssistantSettings } from "../../api/assistant-queries";
import { setHealthConsent, syncHealthDevice } from "../../api/health-queries";
import { changeServerFn } from "../../lib/change-server";
import { privacyPolicyUrl } from "../../lib/privacy";
import { showToast } from "../../state/toasts";
import { useAsync } from "../settings/useAsync";
import {
	Button,
	Checkbox,
	Dialog,
	describeError,
	ErrorText,
} from "../ui/primitives";

const PURPOSES: readonly AiDataPurpose[] = ["chat", "memory", "web"];

/** 按用途分组的接收方列表（同意框与设置页共用）。 */
export function RecipientGroups({
	recipients,
}: {
	recipients: readonly AiDataRecipient[];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex flex-col gap-3">
			{PURPOSES.map((p) => {
				const list = recipients.filter((r) => r.purposes.includes(p));
				if (list.length === 0) return null;
				return (
					<section
						key={p}
						data-purpose={p}
						className="rounded-md border border-border bg-raised px-3 py-2.5"
					>
						<h3 className="font-medium text-fg text-sm">
							{t(`aiConsent.purpose.${p}.title`)}
						</h3>
						<p className="mt-0.5 text-muted text-xs">
							{t(`aiConsent.purpose.${p}.data`)}
						</p>
						<ul className="mt-2 flex flex-col gap-1">
							{list.map((r) => (
								<li
									key={r.id}
									className="flex flex-wrap items-baseline gap-x-2 text-sm"
								>
									{/* 联网的接收方是公网网站：名字随界面语言；其余用服务端给的名字 */}
									<span className="text-fg">
										{r.id === WEB_RECIPIENT_ID
											? t("aiConsent.webRecipient")
											: r.name}
									</span>
									{r.host && (
										<span className="break-all font-mono text-faint text-xs">
											{r.host}
										</span>
									)}
								</li>
							))}
						</ul>
					</section>
				);
			})}
		</div>
	);
}

/** 隐私政策链接（按当前界面语言）。 */
export function PrivacyPolicyLink(): ReactNode {
	const { t, i18n } = useTranslation();
	return (
		<a
			href={privacyPolicyUrl(i18n.language)}
			target="_blank"
			rel="noopener noreferrer"
			className="text-accent underline-offset-2 hover:underline"
		>
			{t("aiConsent.policy")}
		</a>
	);
}

export function AiDataConsentGate(): ReactNode {
	const qc = useQueryClient();
	useAiDataConsentInvalidation();
	const consent = useAiDataConsent();
	const iosAt = useIosConsentAt();
	const data = consent.data;
	const earlier =
		inIosApp() && iosAt === null && data ? earlierConsentAt(data) : null;
	useEffect(() => {
		if (earlier !== null) saveIosConsent(qc, earlier);
	}, [qc, earlier]);

	if (inIosApp() && iosAt === null && earlier === null)
		return <IosConsentDialog consent={consent} />;
	return data?.required ? <WebAccessDialog data={data} /> : null;
}

/** 助手联网的询问；选「暂不允许」就把助手联网关掉，不再问。 */
function WebAccessDialog({ data }: { data: AiDataConsent }): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const [open, setOpen] = useState(true);
	const agree = useAsync();
	const settings = usePatchAssistantSettings();
	// 暂不允许就关掉助手联网：没有同意本来也连不出去，记在服务器上，各端都不再问；想用时在设置里打开，那时再问
	const decline = () => {
		setOpen(false);
		settings.mutate(
			{ webAccess: false },
			{
				// 当场记下不用再问：以后重新打开联网时，状态变回「要问」才会再弹
				onSuccess: () => {
					qc.setQueryData<AiDataConsent>(
						aiDataConsentKey,
						(old) => old && { ...old, required: false },
					);
					void qc.invalidateQueries({ queryKey: aiDataConsentKey });
				},
				onError: (e) => showToast({ tone: "err", text: describeError(e, t) }),
			},
		);
	};
	return (
		<Dialog
			open={open}
			onClose={decline}
			wrapTitle
			title={t("webConsent.title")}
			footer={
				<>
					<Button onClick={decline}>{t("webConsent.later")}</Button>
					<Button
						variant="primary"
						busy={agree.busy}
						onClick={() => void agree.run(() => agreeWebAccess(qc))}
					>
						{t("webConsent.allow")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3 text-sm">
				<p className="text-muted">{t("webConsent.intro")}</p>
				<RecipientGroups
					recipients={data.recipients.filter((r) => r.id === WEB_RECIPIENT_ID)}
				/>
				<p>
					<PrivacyPolicyLink />
				</p>
				<ErrorText error={agree.error} />
			</div>
		</Dialog>
	);
}

/** iOS App 的 AI 数据共享同意框；没有任何接收方时没有可说明的，不出现。 */
function IosConsentDialog({
	consent,
}: {
	consent: UseQueryResult<AiDataConsent>;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const [declined, setDeclined] = useState(false);
	const [health, setHealth] = useState(false);
	const healthId = useId();
	const agree = useAsync();
	const data = consent.data;
	const leave = (
		<Button variant="danger" onClick={() => changeServerFn()?.()}>
			{t("account.changeServer")}
		</Button>
	);

	// 还没有拿到过接收方清单：说明不了去向，不能当作同意放行。加载中不渲染，免得闪一下。
	if (!data) {
		if (!consent.isError) return null;
		return (
			<Dialog
				open
				gate
				wrapTitle
				title={t("aiConsent.loadErrorTitle")}
				footer={
					<>
						{leave}
						<Button
							variant="primary"
							busy={consent.isFetching}
							onClick={() => void consent.refetch()}
						>
							{t("aiConsent.retry")}
						</Button>
					</>
				}
			>
				<p className="text-muted text-sm">{t("aiConsent.loadErrorBody")}</p>
				<ErrorText error={consent.error} />
			</Dialog>
		);
	}
	if (data.recipients.length === 0) return null;

	if (declined)
		return (
			<Dialog
				open
				gate
				wrapTitle
				title={t("aiConsent.declinedTitle")}
				footer={
					<>
						<Button onClick={() => setDeclined(false)}>
							{t("aiConsent.back")}
						</Button>
						{leave}
					</>
				}
			>
				<p className="text-muted text-sm">{t("aiConsent.declinedBody")}</p>
			</Dialog>
		);

	return (
		<Dialog
			open
			gate
			wide
			wrapTitle
			title={t("aiConsent.title")}
			bodyTestId="ai-consent-body"
			footer={
				<>
					<Button pending={agree.busy} onClick={() => setDeclined(true)}>
						{t("aiConsent.decline")}
					</Button>
					<Button
						variant="primary"
						pending={agree.busy}
						onClick={() =>
							void agree
								.run(async () => {
									// 先记健康数据的同意：AI 的同意一记下，这个框就关了，失败没有地方显示
									if (health) await setHealthConsent(qc, true);
									saveIosConsent(qc, Date.now());
									// 清单里含助手联网时一并同意；没记上时 WebAccessDialog 会接着问
									if (data.required)
										await agreeWebAccess(qc).catch(() => undefined);
								})
								.then((ok) => {
									// iPhone 上接着弹系统授权页；失败时在「设置 → 隐私与数据」里能看到并重试
									if (ok && health)
										syncHealthDevice(qc, "enable").catch(() => undefined);
								})
						}
					>
						{t("aiConsent.agree")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3 text-sm">
				<p className="text-muted">{t("aiConsent.intro")}</p>
				<RecipientGroups recipients={data.recipients} />
				<label
					htmlFor={healthId}
					className="flex cursor-pointer items-start gap-2.5 rounded-md border border-border bg-raised px-3 py-2.5"
				>
					<Checkbox
						id={healthId}
						className="mt-0.5"
						checked={health}
						disabled={agree.busy}
						onChange={(e) => setHealth(e.target.checked)}
					/>
					<span className="flex min-w-0 flex-col gap-0.5">
						<span className="font-medium text-fg">{t("healthData.optIn")}</span>
						<span className="text-muted text-xs">{t("healthData.terms")}</span>
					</span>
				</label>
				<p className="text-muted">{t("aiConsent.terms")}</p>
				<p>
					<PrivacyPolicyLink />
				</p>
				<ErrorText error={agree.error} />
			</div>
		</Dialog>
	);
}
