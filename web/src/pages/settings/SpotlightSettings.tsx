import { useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	agentConfigKeys,
	isModifiedError,
	OMP_CONFIG_PATH,
	type OmpConfig,
	useOmpConfig,
} from "../../api/agent-config-queries";
import { useAiDataConsent } from "../../api/ai-consent-queries";
import { useProviderLogins } from "../../api/provider-login-queries";
import {
	AgentPageHead,
	EditConflict,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { Callout } from "../../components/ui/data";
import {
	Button,
	buttonClass,
	Select,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { useUnsaved } from "../../lib/leave-page";
import {
	parseSpotlight,
	readSpotlight,
	SPOTLIGHT_DEFAULTS,
	SPOTLIGHT_MODELS,
	SPOTLIGHT_THINKING,
	type SpotlightOptions,
	STENCIL_HOST,
	writeSpotlight,
} from "../../lib/spotlight-config";

/** 登录、密钥与配额只在统一的供应商页面管理。这里只展示能否使用该登录和共享授权。 */
function StencilStatus() {
	const { t } = useTranslation();
	const logins = useProviderLogins();
	const consent = useAiDataConsent();
	const provider = logins.data?.providers.find((p) => p.provider === "stencil");
	const recipient = `model:stencil@${STENCIL_HOST}`;
	const granted = consent.data?.consentedRecipientIds.includes(recipient);
	const listed = consent.data?.recipients.some((r) => r.id === recipient);
	const active = provider?.accounts.some((a) => !a.disabled);
	return (
		<Group title={t("spotlightSettings.stencil")}>
			<GroupList>
				<GroupRow
					icon="key"
					title={STENCIL_HOST}
					meta={
						logins.isPending ? (
							<Spinner />
						) : logins.error || !provider ? (
							t("spotlightSettings.loadError")
						) : provider.shadowed ? (
							t("providerLogins.shadowed", { provider: "stencil" })
						) : active ? (
							t("spotlightSettings.connected")
						) : (
							t("spotlightSettings.disconnected")
						)
					}
					trailing={
						<Link
							className={buttonClass("secondary", "sm")}
							to="/settings/provider-logins?provider=stencil"
						>
							{t("settings.provider-logins")}
						</Link>
					}
				/>
				<GroupRow
					icon="shield"
					title={t("spotlightSettings.consent")}
					meta={
						consent.isPending ? (
							<Spinner />
						) : consent.error ? (
							t("spotlightSettings.loadError")
						) : !listed ? (
							t("spotlightSettings.unlisted")
						) : granted ? (
							t("spotlightSettings.granted")
						) : (
							t("spotlightSettings.pending")
						)
					}
					trailing={
						<Link
							className={buttonClass("secondary", "sm")}
							to="/settings/privacy"
						>
							{t("settings.privacy")}
						</Link>
					}
				/>
			</GroupList>
		</Group>
	);
}

export default function SpotlightSettings() {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const config = useOmpConfig();
	const settings = useMemo(
		() => config.doc && readSpotlight(config.doc),
		[config.doc],
	);
	const [switchError, setSwitchError] = useState(false);
	if (config.error)
		return (
			<Callout
				tone="warn"
				actions={
					<Button
						size="sm"
						onClick={() =>
							void qc.invalidateQueries({
								queryKey: agentConfigKeys.text(OMP_CONFIG_PATH),
							})
						}
					>
						{t("privacy.retry")}
					</Button>
				}
			>
				{t("spotlightSettings.loadError")}
			</Callout>
		);
	if (settings === undefined) return <Spinner />;
	if (!settings)
		return (
			<Callout
				tone="warn"
				actions={
					<Link
						className={buttonClass("secondary", "sm")}
						to="/settings/agent-config"
					>
						{t("settings.agent-config")}
					</Link>
				}
			>
				{t("spotlightSettings.configInvalid")}
			</Callout>
		);
	const toggle = async (enabled: boolean) => {
		setSwitchError(false);
		const ok = await config.mutate((doc) => {
			const current = readSpotlight(doc);
			if (!current || (enabled && current.customUrl)) return false;
			writeSpotlight(doc, { enabled });
			return true;
		});
		setSwitchError(!ok);
	};
	return (
		<>
			<AgentPageHead reachesAssistant>
				{t("spotlightSettings.restart")}
			</AgentPageHead>
			<Group
				title={t("spotlightSettings.title")}
				action={config.pending && <Spinner />}
			>
				<GroupList>
					<GroupRow
						id="spotlight-enabled"
						icon="target"
						title={t("spotlightSettings.enabled")}
						meta={t("spotlightSettings.description")}
						trailing={
							<Toggle
								hideLabel
								label={t("spotlightSettings.enabled")}
								checked={settings.enabled}
								disabled={
									config.pending || (!settings.enabled && settings.customUrl)
								}
								onChange={(on) => void toggle(on)}
							/>
						}
					/>
				</GroupList>
				<GroupNote>
					{t("spotlightSettings.disclosure")} {t("spotlightSettings.fallback")}
				</GroupNote>
				{settings.customUrl && (
					<Callout
						tone="warn"
						actions={
							<Link
								className={buttonClass("secondary", "sm")}
								to="/settings/agent-config"
							>
								{t("settings.agent-config")}
							</Link>
						}
					>
						{t("spotlightSettings.custom")}
					</Callout>
				)}
				{settings.restricted && (
					<Callout tone="warn">{t("spotlightSettings.restricted")}</Callout>
				)}
				{switchError && (
					<Callout tone="warn" role="alert">
						{isModifiedError(config.mutateError)
							? t("agentPages.errors.modified")
							: t("spotlightSettings.saveError")}
					</Callout>
				)}
			</Group>
			<StencilStatus />
			<OptionsForm options={settings.options} config={config} />
		</>
	);
}

const fields = ["tools", "holdout", "scoreFree", "timeoutMs"] as const;
const hints = {
	tools: "toolsHint",
	holdout: "holdoutHint",
	scoreFree: "scoreFreeHint",
} as const;
const errorKeys = {
	tools: "toolsError",
	holdout: "shareError",
	scoreFree: "shareError",
	timeoutMs: "timeoutError",
} as const;
const optionKeys = [...fields, "model", "thinking"] as const;

function OptionsForm({
	options,
	config,
}: {
	options: SpotlightOptions;
	config: OmpConfig;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const [draft, setDraft] = useState<{
		base: SpotlightOptions;
		values: SpotlightOptions;
	}>();
	const [result, setResult] = useState<
		"invalid" | "conflict" | "failed" | "saved"
	>();
	const values = draft?.values ?? options;
	const base = draft?.base ?? options;
	const changed = optionKeys.some((key) => values[key] !== base[key]);
	useUnsaved(changed);
	const conflict =
		(result === "failed" && isModifiedError(config.mutateError)) ||
		result === "conflict" ||
		optionKeys.some((key) => base[key] !== options[key]);
	const parsed = parseSpotlight(values);
	const update = (next: Partial<SpotlightOptions>) => {
		setDraft({ base, values: { ...values, ...next } });
		if (!conflict && result !== "invalid") setResult(undefined);
	};
	const save = async (event: FormEvent<HTMLFormElement>) => {
		event.preventDefault();
		if (config.pending || conflict || !changed) return;
		const invalid = fields.find((field) => parsed.errors[field]);
		if (invalid) {
			setResult("invalid");
			event.currentTarget
				.querySelector<HTMLInputElement>(`[name="${invalid}"]`)
				?.focus();
			return;
		}
		let newer = false;
		const ok = await config.mutate((doc) => {
			const current = readSpotlight(doc);
			if (
				!current ||
				optionKeys.some((key) => current.options[key] !== base[key])
			) {
				newer = true;
				return false;
			}
			writeSpotlight(doc, parsed.values, base);
			return true;
		});
		if (ok) setDraft(undefined);
		setResult(ok ? "saved" : newer ? "conflict" : "failed");
	};
	const models = SPOTLIGHT_MODELS.some((model) => model === base.model)
		? SPOTLIGHT_MODELS
		: [...SPOTLIGHT_MODELS, base.model];
	return (
		<Group id="spotlight-options" title={t("spotlightSettings.options")}>
			<GroupPanel>
				<form
					className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2"
					data-draft-kept=""
					onSubmit={save}
					noValidate
				>
					{fields.map((key) => {
						const invalid = result === "invalid" && parsed.errors[key];
						return (
							<div
								className={key === "tools" ? "col-span-full" : "min-w-0"}
								key={key}
							>
								<FormField label={t(`spotlightSettings.${key}`)}>
									{(props) => (
										<>
											<TextInput
												{...props}
												name={key}
												value={values[key]}
												disabled={config.pending}
												spellCheck={false}
												type={key === "tools" ? "text" : "number"}
												inputMode={
													key === "tools"
														? "text"
														: key === "timeoutMs"
															? "numeric"
															: "decimal"
												}
												step={key === "timeoutMs" ? 1 : "any"}
												aria-invalid={invalid}
												aria-describedby={
													invalid || key !== "timeoutMs"
														? `${props.id}-hint`
														: undefined
												}
												onChange={(event) =>
													update({ [key]: event.target.value })
												}
											/>
											{invalid ? (
												<span
													role="alert"
													id={`${props.id}-hint`}
													className="text-err text-xs"
												>
													{t(`spotlightSettings.${errorKeys[key]}`)}
												</span>
											) : (
												key !== "timeoutMs" && (
													<span
														id={`${props.id}-hint`}
														className="text-muted text-xs"
													>
														{t(`spotlightSettings.${hints[key]}`)}
													</span>
												)
											)}
										</>
									)}
								</FormField>
							</div>
						);
					})}
					{(["model", "thinking"] as const).map((key) => (
						<FormField key={key} label={t(`spotlightSettings.${key}`)}>
							{(props) => (
								<Select
									{...props}
									disabled={config.pending}
									value={values[key]}
									options={(key === "model" ? models : SPOTLIGHT_THINKING).map(
										(value) => ({ value, label: value }),
									)}
									onChange={(value) => update({ [key]: value })}
								/>
							)}
						</FormField>
					))}
					<div className="col-span-full flex flex-wrap items-center justify-end gap-2">
						{result === "saved" && (
							<span role="status" className="mr-auto text-muted text-xs">
								{t("spotlightSettings.saved")}
							</span>
						)}
						<Button
							disabled={config.pending || conflict}
							variant="ghost"
							onClick={() => update(SPOTLIGHT_DEFAULTS)}
						>
							{t("spotlightSettings.reset")}
						</Button>
						<Button
							type="submit"
							disabled={!changed || config.pending || conflict}
							variant="primary"
						>
							{t("common.save")}
						</Button>
					</div>
				</form>
				{conflict ? (
					<EditConflict
						onReload={() => {
							void qc.invalidateQueries({
								queryKey: agentConfigKeys.text(OMP_CONFIG_PATH),
							});
							setDraft(undefined);
							setResult(undefined);
						}}
					/>
				) : (
					result === "failed" && (
						<Callout tone="warn" role="alert">
							{t("spotlightSettings.saveError")}
						</Callout>
					)
				)}
			</GroupPanel>
		</Group>
	);
}
