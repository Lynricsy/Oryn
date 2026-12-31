/**
 * 设备配对批准：所有者输入设备上显示的配对码 → `GET devices/pair/{code}` 查看发起设备（名称、IP、UA、时间）→
 * 确认后 `POST devices/pair/approve`。404 = 无效或已过期，409 = 已批准。
 * 在手机浏览器里批准移动设备后，给一个 `oryn://open` 链接回到 App（M7 计划 4.10）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, type Schemas, unwrap } from "../api/client";
import { qk } from "../api/queries";
import { formatDateTime, formatRelative } from "../lib/format";
import { useCoarsePointer } from "../lib/viewport";
import { Badge, Callout, Card, KeyValue } from "./ui/data";
import { Button, ErrorText, TextInput } from "./ui/primitives";

/** 统一配对码格式：去空白、大写、补上中间的连字符（ABCD-EFGH）。 */
export function normalizePairCode(raw: string): string {
	const s = raw.replace(/[\s-]/g, "").toUpperCase();
	return s.length === 8 ? `${s.slice(0, 4)}-${s.slice(4)}` : s;
}

export function PairApproval({
	initialCode = "",
}: {
	initialCode?: string;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const [code, setCode] = useState(initialCode);
	const [pairing, setPairing] = useState<Schemas["DevicePairing"] | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	/** 刚批准的设备；非空即显示成功提示。 */
	const [done, setDone] = useState<Schemas["Device"] | null>(null);
	const coarse = useCoarsePointer();

	const explain = (e: unknown): unknown => {
		if (e instanceof ApiError && e.status === 404)
			return new Error(t("pair.notFound"));
		if (e instanceof ApiError && e.status === 409)
			return new Error(t("pair.alreadyApproved"));
		return e;
	};

	const lookup = async () => {
		setBusy(true);
		setError(null);
		setDone(null);
		try {
			const c = normalizePairCode(code);
			setPairing(
				await unwrap(
					api.GET("/api/v1/devices/pair/{code}", {
						params: { path: { code: c } },
					}),
				),
			);
		} catch (e) {
			setPairing(null);
			setError(explain(e));
		} finally {
			setBusy(false);
		}
	};

	const approve = async () => {
		if (!pairing) return;
		setBusy(true);
		setError(null);
		try {
			setDone(
				await unwrap(
					api.POST("/api/v1/devices/pair/approve", {
						body: { code: pairing.code },
					}),
				),
			);
			setPairing(null);
			setCode("");
			await qc.invalidateQueries({ queryKey: qk.devices });
		} catch (e) {
			setError(explain(e));
		} finally {
			setBusy(false);
		}
	};

	return (
		<div className="flex flex-col gap-3">
			<form
				className="flex flex-wrap gap-2"
				onSubmit={(e) => {
					e.preventDefault();
					void lookup();
				}}
			>
				<TextInput
					aria-label={t("pair.code")}
					className="min-w-52 max-w-60 flex-1 font-mono uppercase tracking-widest placeholder:font-sans placeholder:normal-case placeholder:tracking-normal"
					placeholder={t("pair.placeholder")}
					autoComplete="off"
					value={code}
					onChange={(e) => {
						setCode(e.target.value);
						setPairing(null);
					}}
				/>
				<Button
					type="submit"
					busy={busy && !pairing}
					disabled={busy || normalizePairCode(code).length !== 9}
				>
					{t("pair.lookup")}
				</Button>
			</form>
			{pairing && (
				<Card>
					<KeyValue
						rows={[
							{
								key: "device",
								label: t("pair.device"),
								value: (
									<span className="flex flex-wrap items-center gap-1.5">
										<span className="font-medium">{pairing.name}</span>
										<Badge icon="device">
											{t(`devices.kind.${pairing.kind}`)}
										</Badge>
										<Badge>{pairing.platform}</Badge>
									</span>
								),
							},
							{
								key: "ip",
								label: t("pair.ip"),
								value: <span className="font-mono text-xs">{pairing.ip}</span>,
							},
							{
								key: "ua",
								label: t("pair.userAgent"),
								value: (
									<span className="break-all text-muted text-xs">
										{pairing.userAgent}
									</span>
								),
							},
							{
								key: "requested",
								label: t("pair.requestedAt"),
								value: (
									<span className="text-xs tabular-nums">
										{formatDateTime(pairing.createdAt)}
									</span>
								),
							},
							{
								key: "expires",
								label: t("pair.expires"),
								value: (
									<Badge tone="warn" icon="timer">
										{formatRelative(pairing.expiresAt)}
									</Badge>
								),
							},
						]}
					/>
					<div className="mt-3">
						<Callout tone="neutral">{t("pair.verifyHint")}</Callout>
					</div>
					{pairing.kind === "browser_extension" && (
						<div className="mt-2">
							<Callout tone="warn">
								{t("devices.browserRelay.pairRisk")}
							</Callout>
						</div>
					)}
					<div className="mt-3 flex gap-2">
						<Button
							variant="primary"
							busy={busy}
							onClick={() => void approve()}
						>
							{t("pair.approve")}
						</Button>
						<Button onClick={() => setPairing(null)}>
							{t("common.cancel")}
						</Button>
					</div>
				</Card>
			)}
			{done && (
				<Callout tone="ok" role="status">
					{t("pair.approved")}
				</Callout>
			)}
			{done?.kind === "mobile" && coarse && (
				<a
					href="oryn://open"
					data-testid="pair-back-to-app"
					className="inline-flex min-h-10 items-center self-start text-accent-ink text-sm underline-offset-2 hover:underline"
				>
					{t("pair.backToApp")}
				</a>
			)}
			<ErrorText error={error} />
		</div>
	);
}
