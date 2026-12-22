/**
 * 设置 → 隐私与数据 → 健康数据（M57）：同意开关（撤回即删除服务器上的数据）、同步状态，以及在 iPhone 壳里开启 / 立即同步。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	setHealthConsent,
	syncHealthDevice,
	useHealthDevice,
	useHealthSettings,
} from "../../api/health-queries";
import { useAsync } from "../../components/settings/useAsync";
import {
	Button,
	ErrorText,
	Spinner,
	Toggle,
} from "../../components/ui/primitives";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { formatDateTime } from "../../lib/format";

/** 壳的错误串里可能出现的错误码（`src-tauri/src/health.rs` 与 HealthReader.swift）。 */
const DEVICE_ERRORS = [
	"locked",
	"not_determined",
	"not_connected",
	"health_consent_required",
] as const;

export function HealthGroup(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useHealthSettings();
	const device = useHealthDevice().data;
	const save = useAsync();
	const sync = useAsync();
	const data = q.data;
	const on = data?.consentedAt != null;
	const toggle = async (next: boolean) => {
		if (
			!next &&
			!(await confirmAction({
				title: t("healthData.revokeTitle"),
				body: t("healthData.revokeBody"),
				action: t("healthData.revoke"),
				danger: true,
			}))
		)
			return;
		if (
			(await save.run(() => setHealthConsent(qc, next))) &&
			next &&
			device?.available
		)
			void sync.run(() => syncHealthDevice(qc, "enable"));
	};
	const code = DEVICE_ERRORS.find((c) => String(sync.error).includes(c));
	return (
		<Group id="health-data" title={t("healthData.title")}>
			{q.isPending && <Spinner />}
			{q.error && (
				<div className="flex flex-wrap items-center gap-2 px-1.5">
					<ErrorText error={q.error} />
					<Button size="sm" icon="refresh" onClick={() => void q.refetch()}>
						{t("privacy.retry")}
					</Button>
				</div>
			)}
			<p className="px-1.5 text-muted text-sm">{t("healthData.terms")}</p>
			{data && (
				<GroupList>
					<GroupRow
						icon="heartbeat"
						title={t("healthData.allow")}
						meta={
							data.consentedAt != null
								? t("privacy.consentedAt", {
										when: formatDateTime(data.consentedAt),
									})
								: t("privacy.notConsented")
						}
						trailing={
							<Toggle
								hideLabel
								label={t("healthData.allow")}
								checked={on}
								disabled={save.busy}
								onChange={(v) => void toggle(v)}
							/>
						}
					>
						{save.error ? <ErrorText error={save.error} /> : undefined}
					</GroupRow>
					{on && (
						<GroupRow
							icon="phone"
							title={t("healthData.sync")}
							meta={
								data.lastSyncAt == null
									? device?.enabled
										? t("healthData.neverSynced")
										: t("healthData.openOnPhone")
									: data.metrics.length > 0
										? t("healthData.synced", {
												when: formatDateTime(data.lastSyncAt),
												metrics: data.metrics
													.map((m) => t(`healthCard.metric.${m}`))
													.join(t("healthData.separator")),
											})
										: t("healthData.syncedEmpty", {
												when: formatDateTime(data.lastSyncAt),
											})
							}
							trailing={
								device?.available && (
									<Button
										size="sm"
										disabled={sync.busy}
										onClick={() =>
											void sync.run(() =>
												syncHealthDevice(
													qc,
													device.enabled ? "sync" : "enable",
												),
											)
										}
									>
										{device.enabled
											? t("healthData.syncNow")
											: t("healthData.enableHere")}
									</Button>
								)
							}
						>
							{sync.error ? (
								<p role="alert" className="text-danger text-xs">
									{t(`healthData.error.${code ?? "failed"}`)}
								</p>
							) : undefined}
						</GroupRow>
					)}
				</GroupList>
			)}
		</Group>
	);
}
