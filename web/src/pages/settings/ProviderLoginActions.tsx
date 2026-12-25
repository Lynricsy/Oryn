import { useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useEffect,
	useEffectEvent,
	useId,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import {
	type LoginFlow,
	loginRequests,
	providerCredentialsChanged,
} from "../../api/provider-login-queries";
import { CopyButton } from "../../components/ui/CopyButton";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	Spinner,
	TextInput,
} from "../../components/ui/primitives";
import { FormField } from "../../components/ui/workbench";
import { formatDateTime } from "../../lib/format";

type Mode = "stencil" | "openai-codex" | "anthropic";
type DialogState =
	| { kind: "key" }
	| { kind: "starting" }
	| { kind: "failed" }
	| { kind: "oauth"; flow: LoginFlow };

/** 授权页只在用户点击时打开，避免弹窗拦截；回调与密钥不离开本地表单和 POST 正文。 */
export default function ProviderLoginActions({
	provider,
	name,
	disabled,
}: {
	provider: Mode;
	name: string;
	disabled: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const formId = useId();
	const [dialog, setDialog] = useState<DialogState | null>(null);
	const [input, setInput] = useState("");
	const [working, setWorking] = useState(false);
	const [error, setError] = useState<
		"busy" | "failed" | "error" | "pollError" | null
	>(null);
	const session = useRef<{ id?: string } | null>(null);
	const flow = dialog?.kind === "oauth" ? dialog.flow : undefined;
	const key = dialog?.kind === "key";
	const showInput = key || (flow && !flow.deviceCode);

	function close() {
		session.current = null;
		setInput("");
		setError(null);
		setDialog(null);
	}
	function complete() {
		providerCredentialsChanged(qc);
		close();
	}
	function receive(result: LoginFlow) {
		if (result.state === "complete") return complete();
		if (result.state === "failed" || result.expiresAt <= Date.now()) {
			session.current = null;
			setInput("");
			setError("failed");
			setDialog({ kind: "failed" });
			return;
		}
		setDialog({ kind: "oauth", flow: result });
	}
	async function begin(method: string) {
		const attempt: { id?: string } = {};
		session.current = attempt;
		setDialog({ kind: "starting" });
		try {
			const result = await loginRequests.begin(method);
			if (session.current !== attempt) {
				if (result.state === "pending") await loginRequests.cancel(result.id);
				if (result.state === "complete") providerCredentialsChanged(qc);
				return;
			}
			attempt.id = result.id;
			receive(result);
		} catch (e) {
			if (session.current !== attempt) return;
			setError(e instanceof ApiError && e.status === 409 ? "busy" : "error");
			setDialog({ kind: "failed" });
		}
	}

	// 离开页面也释放登录占位，包括点击后、登录 id 尚未返回就离开的情况。
	useEffect(
		() => () => {
			const id = session.current?.id;
			session.current = null;
			if (id)
				void loginRequests
					.cancel(id)
					.catch(() => qc.invalidateQueries({ queryKey: ["provider-logins"] }));
		},
		[qc],
	);

	const onPoll = useEffectEvent((next: LoginFlow) => {
		if (working || session.current?.id !== next.id) return;
		setError((prev) => (prev === "pollError" ? null : prev));
		receive(next);
	});
	useEffect(() => {
		if (!flow || working) return;
		const controller = new AbortController();
		const { signal } = controller;
		async function poll(current: LoginFlow) {
			try {
				const next = await loginRequests.poll(current.id, signal);
				if (!signal.aborted) onPoll(next);
			} catch (e) {
				if (signal.aborted) return;
				if (
					current.expiresAt <= Date.now() ||
					(e instanceof ApiError && e.status === 404)
				) {
					onPoll({ ...current, state: "failed" });
					return;
				}
				setError("pollError");
				timer = window.setTimeout(poll, 3000, current);
			}
		}
		let timer = window.setTimeout(poll, 2000, flow);
		return () => {
			controller.abort();
			window.clearTimeout(timer);
		};
	}, [flow, working]);

	async function cancel() {
		if (!flow) return close();
		setWorking(true);
		try {
			await loginRequests.cancel(flow.id);
			close();
		} catch (e) {
			if (e instanceof ApiError && e.status === 404) close();
			else setError("error");
		} finally {
			setWorking(false);
		}
	}
	async function submit() {
		const value = input.trim();
		if (working || !value || !showInput) return;
		setWorking(true);
		setError(null);
		try {
			if (key) {
				await loginRequests.saveKey(value);
				complete();
			} else if (flow) {
				const next = await loginRequests.submit(flow.id, value);
				setInput("");
				receive(next);
			}
		} catch {
			setError("error");
		} finally {
			setWorking(false);
		}
	}
	return (
		<div className="flex flex-wrap items-center gap-2">
			<Button
				variant="primary"
				disabled={disabled}
				onClick={() => begin(provider)}
			>
				{t("providerLogins.oauth")}
			</Button>
			{provider === "stencil" ? (
				<Button disabled={disabled} onClick={() => setDialog({ kind: "key" })}>
					{t("providerLogins.useKey")}
				</Button>
			) : provider === "openai-codex" ? (
				<Button
					disabled={disabled}
					onClick={() => begin("openai-codex-device")}
				>
					{t("providerLogins.device")}
				</Button>
			) : (
				<Button
					disabled={disabled}
					onClick={() => begin("anthropic-long-lived")}
				>
					{t("providerLogins.longLived")}
				</Button>
			)}
			<Dialog
				open={dialog !== null}
				title={key ? "Stencil API Key" : t("providerLogins.signIn", { name })}
				onClose={working ? undefined : cancel}
				footer={
					<>
						<Button variant="ghost" disabled={working} onClick={cancel}>
							{t("common.cancel")}
						</Button>
						{showInput && (
							<Button
								type="submit"
								form={formId}
								variant="primary"
								busy={working}
								disabled={!input.trim()}
							>
								{key ? t("common.save") : t("providerLogins.submit")}
							</Button>
						)}
					</>
				}
			>
				<form
					id={formId}
					className="flex flex-col gap-3 text-[13px] text-muted"
					onSubmit={(e) => {
						e.preventDefault();
						void submit();
					}}
				>
					{(working || dialog?.kind === "starting") && <Spinner size={15} />}
					{key && <p>{t("providerLogins.keyHint")}</p>}
					{flow && (
						<>
							{flow.url?.startsWith("https://") && (
								<div className="flex flex-wrap items-center gap-2">
									<a
										href={flow.url}
										target="_blank"
										rel="noopener noreferrer"
										className="inline-flex min-h-8 items-center gap-1 font-medium text-accent-ink underline underline-offset-2"
									>
										{t("providerLogins.open")}
										<Icon name="external" size={13} aria-hidden />
									</a>
									<CopyButton
										text={flow.url}
										label={t("providerLogins.copyLink")}
									/>
								</div>
							)}
							{flow.deviceCode ? (
								<>
									<p>{t("providerLogins.deviceStep")}</p>
									<div className="flex flex-wrap items-center gap-2">
										<code className="select-all break-all text-fg text-lg">
											{flow.deviceCode}
										</code>
										<CopyButton text={flow.deviceCode} />
									</div>
								</>
							) : (
								<p>
									{t("providerLogins.step")}{" "}
									{provider === "anthropic" && t("providerLogins.claudeStep")}
								</p>
							)}
							<p className="text-xs">
								{t("providerLogins.expires", {
									at: formatDateTime(flow.expiresAt),
								})}
							</p>
						</>
					)}
					{showInput && (
						<FormField
							label={
								key
									? "Stencil API Key"
									: t(
											provider === "anthropic"
												? "providerLogins.claudeCallback"
												: "providerLogins.callback",
										)
							}
						>
							{(p) => (
								<TextInput
									{...p}
									type="password"
									value={input}
									autoComplete="off"
									autoCapitalize="none"
									spellCheck={false}
									disabled={working}
									onChange={(e) => setInput(e.target.value)}
								/>
							)}
						</FormField>
					)}
					{error && (
						<p role="alert" className="text-err">
							{t(`providerLogins.${error}`)}
						</p>
					)}
				</form>
			</Dialog>
		</div>
	);
}
