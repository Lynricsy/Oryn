/**
 * 设置 → 隐私与数据：
 * 1. AI 数据共享：当前会收到数据的第三方（按用途分组）；助手联网的同意与撤回（服务器上的记录）；iOS App 里另有这台设备的
 *    AI 数据共享同意与撤回（App Store 审核要求，撤回后同意框随即出现）。
 * 2. 健康数据（M57，HealthGroup）：单独的同意、同步状态。
 * 3. 推送通知：手机推送经 Oryn 推送网关中转的说明。
 * 4. 隐私政策链接。
 * 加载中、失败（可重试）两种占位。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	agreeWebAccess,
	inIosApp,
	revokeServerConsent,
	saveIosConsent,
	useAiDataConsent,
	useIosConsentAt,
	WEB_RECIPIENT_ID,
	webConsentAt,
} from "../../api/ai-consent-queries";
import {
	PrivacyPolicyLink,
	RecipientGroups,
} from "../../components/consent/AiDataConsentGate";
import { useAsync } from "../../components/settings/useAsync";
import { Button, ErrorText, Spinner } from "../../components/ui/primitives";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatDateTime } from "../../lib/format";
import { HealthGroup } from "./HealthGroup";

/** 一份同意的状态行：已同意时可撤回（先确认）；给了 onAllow 的没有同意时可直接允许。 */
function ConsentRow({
	title,
	at,
	revokeTitle,
	revokeBody,
	onRevoke,
	onAllow,
}: {
	title: string;
	at: number | null;
	revokeTitle: string;
	revokeBody: string;
	onRevoke: () => Promise<void>;
	onAllow?: () => Promise<void>;
}): ReactNode {
	const { t } = useTranslation();
	const save = useAsync();
	const revoke = async () => {
		if (
			await confirmAction({
				title: revokeTitle,
				body: revokeBody,
				action: t("privacy.revoke"),
				danger: true,
			})
		)
			await save.run(onRevoke);
	};
	return (
		<GroupRow
			icon="check"
			title={title}
			meta={
				at !== null
					? t("privacy.consentedAt", { when: formatDateTime(at) })
					: t("privacy.notConsented")
			}
			trailing={
				at !== null ? (
					<Button
						size="sm"
						variant="danger"
						disabled={save.busy}
						onClick={() => void revoke()}
					>
						{t("privacy.revoke")}
					</Button>
				) : (
					onAllow && (
						<Button
							size="sm"
							disabled={save.busy}
							onClick={() => void save.run(onAllow)}
						>
							{t("webConsent.allow")}
						</Button>
					)
				)
			}
		>
			{save.error ? <ErrorText error={save.error} /> : undefined}
		</GroupRow>
	);
}

function AiSharingGroup(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useAiDataConsent();
	const iosAt = useIosConsentAt();
	const data = q.data;
	const web = data?.recipients.some((r) => r.id === WEB_RECIPIENT_ID);
	return (
		<Group id="ai-consent" title={t("privacy.aiTitle")}>
			{q.isPending && <Spinner />}
			{q.error && (
				<div className="flex flex-wrap items-center gap-2 px-1.5">
					<ErrorText error={q.error} />
					<Button size="sm" icon="refresh" onClick={() => void q.refetch()}>
						{t("privacy.retry")}
					</Button>
				</div>
			)}
			{data &&
				(data.recipients.length === 0 ? (
					<p className="px-1.5 text-faint text-sm">{t("privacy.none")}</p>
				) : (
					<>
						<p className="px-1.5 text-muted text-sm">{t("aiConsent.intro")}</p>
						<RecipientGroups recipients={data.recipients} />
					</>
				))}
			{data && (web || inIosApp()) && (
				<GroupList>
					{inIosApp() && (
						<ConsentRow
							title={t("privacy.consent")}
							at={iosAt}
							revokeTitle={t("privacy.revokeTitle")}
							revokeBody={t("privacy.revokeBody")}
							onRevoke={async () => {
								// 服务器上的记录一并清空：否则升级前留下的记录会让 App 当作早已同意
								await revokeServerConsent(qc);
								saveIosConsent(qc, null);
							}}
						/>
					)}
					{web && (
						<ConsentRow
							title={t("webConsent.row")}
							at={webConsentAt(data)}
							revokeTitle={t("webConsent.revokeTitle")}
							revokeBody={t("webConsent.revokeBody")}
							onRevoke={() => revokeServerConsent(qc)}
							onAllow={() => agreeWebAccess(qc)}
						/>
					)}
				</GroupList>
			)}
		</Group>
	);
}

export default function PrivacySettings(): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<AiSharingGroup />
			<HealthGroup />
			<Group id="push-privacy" title={t("privacy.pushTitle")}>
				<p className="px-1.5 text-muted text-sm">{t("privacy.pushBody")}</p>
			</Group>
			<Group id="privacy-policy" title={t("privacy.policyTitle")}>
				<p className="px-1.5 text-sm">
					<PrivacyPolicyLink />
				</p>
			</Group>
		</>
	);
}
