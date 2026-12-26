/**
 * 设置 → 桌面应用（M6 计划 6.3，仅桌面壳内可见），一个设置一行：
 * 1. 更新：版本与更新（检查 / 下载进度 / 重启以更新）、下载后自动安装。
 * 2. 窗口：关闭到托盘、全局快捷键（对话框里修改）。
 * 3. 本机 Agent（壳 bridge ≥ 18）：在这台电脑上运行线程的开关与状态。
 * 4. 安全：令牌存储位置（存在文件里时给警告）。
 * 更换服务器在「账户与设备」。数据全部来自壳（`host.desktop`）；壳推来 `update` 事件后重新取一次。
 */

import {
	type FormEvent,
	type ReactNode,
	useEffect,
	useId,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Callout } from "../../components/ui/data";
import {
	Button,
	Dialog,
	ErrorText,
	Kbd,
	Select,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupRow,
} from "../../components/ui/workbench";
import { useMounted } from "../../lib/dialog-draft";
import {
	type DesktopInfo,
	host,
	type DesktopSettings as Settings,
} from "../../lib/host";
import { useLocalAgent } from "../../lib/local-agent";

/** 「本机 Agent」一组：开关与状态；壳是旧版（没有本机 Agent）时不出现。 */
function LocalAgentGroup() {
	const { t } = useTranslation();
	const agent = useLocalAgent();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	if (!agent) return null;
	const info = agent.info;
	const toggle = async (on: boolean) => {
		setBusy(true);
		setError(null);
		try {
			await agent.setEnabled(on);
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};
	return (
		<Group title={t("desktop.groups.localAgent")}>
			<GroupList>
				<GroupRow
					id="local-agent"
					icon="laptop"
					title={t("desktop.localAgent")}
					meta={
						!info ? undefined : info.state === "unsupported" ? (
							t(`desktop.localAgentUnsupported.${info.reason ?? "platform"}`)
						) : info.state === "starting" ? (
							<span className="inline-flex items-center gap-1.5">
								<Spinner size={12} />
								{t("desktop.localAgentState.starting")}
							</span>
						) : (
							t(`desktop.localAgentState.${info.state}`)
						)
					}
					trailing={
						<Toggle
							hideLabel
							checked={info?.enabled === true}
							disabled={!info || info.state === "unsupported"}
							busy={busy}
							onChange={(v) => void toggle(v)}
							label={t("desktop.localAgent")}
						/>
					}
				>
					{info?.state === "failed" && info.message && (
						<Callout tone="warn">{info.message}</Callout>
					)}
				</GroupRow>
			</GroupList>
			<ErrorText error={error} />
		</Group>
	);
}

/** 「版本与更新」一行：行说明是更新状态，行尾是当下能做的事（检查 / 重启以更新）。 */
function UpdateRow({
	info,
	onChanged,
}: {
	info: DesktopInfo;
	onChanged: () => void;
}) {
	const { t } = useTranslation();
	const desktop = host.desktop;
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	/** 最近一次手动检查的结论：没有新版本时显示「已是最新」。 */
	const [upToDate, setUpToDate] = useState(false);
	if (!desktop) return null;
	const { state, version, error: updateError } = info.update;

	const act = async (fn: () => Promise<unknown>) => {
		setBusy(true);
		setError(null);
		try {
			await fn();
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};

	const check = () =>
		act(async () => {
			const found = await desktop.checkUpdate();
			setUpToDate(!found);
			onChanged();
		});

	const meta =
		state === "available" || state === "downloading" ? (
			<span className="inline-flex items-center gap-1.5">
				<Spinner size={12} />
				{t(
					state === "available" ? "desktop.available" : "desktop.downloading",
					{ version: version ?? "" },
				)}
			</span>
		) : state === "error" && updateError ? (
			<span className="text-err">
				{t("desktop.updateError", { error: updateError })}
			</span>
		) : state === "none" && upToDate && !busy ? (
			t("desktop.upToDate")
		) : undefined;

	const trailing =
		state === "ready" ? (
			<Button
				size="sm"
				variant="primary"
				busy={busy}
				onClick={() => void act(() => desktop.installUpdate())}
			>
				{t("desktop.restartToUpdate", { version: version ?? "" })}
			</Button>
		) : state === "available" || state === "downloading" ? undefined : (
			<Button size="sm" busy={busy} onClick={() => void check()}>
				{t("desktop.checkUpdate")}
			</Button>
		);

	return (
		<GroupRow
			icon="download"
			title={
				<>
					<span>{t("desktop.version")}</span>
					<span className="font-mono font-normal text-muted">
						{info.version}
					</span>
				</>
			}
			meta={meta}
			trailing={trailing}
		>
			{error ? <ErrorText error={error} /> : null}
		</GroupRow>
	);
}

/** 一个快捷键设置：行上的文案、占位与壳报告的注册失败原因（主窗口与快速提问两行共用）。 */
interface ShortcutSpec {
	title: string;
	hint: string;
	placeholder: string;
	value: string;
	error?: string | null;
	busy: boolean;
	/** 提交；返回是否成功（对话框据此关闭）。 */
	onSave: (shortcut: string) => Promise<boolean>;
}

/** 修改快捷键的对话框：去掉首尾空白后提交，留空 = 关闭。 */
function ShortcutDialog({
	spec,
	onClose,
}: {
	spec: ShortcutSpec;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const mounted = useMounted();
	const [draft, setDraft] = useState(spec.value);
	const submit = (e: FormEvent) => {
		e.preventDefault();
		void spec.onSave(draft.trim()).then((ok) => {
			if (ok && mounted.current) onClose();
		});
	};
	const formId = useId();
	return (
		<Dialog
			open
			onClose={onClose}
			title={spec.title}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={spec.busy}
						disabled={draft.trim() === spec.value}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form id={formId} onSubmit={submit}>
				<FormField label={spec.title} aside={t("desktop.shortcutAside")}>
					{(p) => (
						<TextInput
							{...p}
							autoFocus
							className="font-mono"
							spellCheck={false}
							autoCapitalize="off"
							placeholder={spec.placeholder}
							value={draft}
							onChange={(e) => setDraft(e.target.value)}
						/>
					)}
				</FormField>
			</form>
		</Dialog>
	);
}

function ShortcutRow({ spec }: { spec: ShortcutSpec }) {
	const { t } = useTranslation();
	const [editing, setEditing] = useState(false);
	return (
		<GroupRow
			icon="keyboard"
			title={spec.title}
			meta={spec.hint}
			trailing={
				<>
					{spec.value ? (
						<Kbd>{spec.value}</Kbd>
					) : (
						<span className="text-xs/normal text-muted">
							{t("desktop.shortcutOff")}
						</span>
					)}
					<Button
						size="sm"
						aria-label={`${t("desktop.shortcutEdit")} ${spec.title}`}
						onClick={() => setEditing(true)}
					>
						{t("desktop.shortcutEdit")}
					</Button>
					{editing && (
						<ShortcutDialog spec={spec} onClose={() => setEditing(false)} />
					)}
				</>
			}
		>
			{spec.error && (
				<p role="alert" className="text-xs/normal text-err">
					{t("desktop.shortcutError", { error: spec.error })}
				</p>
			)}
		</GroupRow>
	);
}

/** 快速提问小窗空闲多久后回到输入条（0 = 从不）。 */
const QUICK_RESET_OPTIONS = ["5", "10", "30", "0"] as const;

export default function DesktopSettings(): ReactNode {
	const { t } = useTranslation();
	const desktop = host.desktop;
	const [info, setInfo] = useState<DesktopInfo | null>(null);
	const [error, setError] = useState<unknown>(null);
	const [saving, setSaving] = useState(false);

	useEffect(() => {
		const d = host.desktop;
		if (!d) return;
		let live = true;
		const refresh = () =>
			d.info().then(
				(r) => {
					if (live) setInfo(r);
				},
				(e) => {
					if (live) setError(e);
				},
			);
		void refresh();
		const off = host.onUpdate(() => void refresh());
		return () => {
			live = false;
			off();
		};
	}, []);

	if (!desktop) return null;

	const refresh = () => {
		void desktop.info().then(setInfo, setError);
	};

	if (!info)
		return error ? (
			<LoadError
				query={{
					error,
					isFetching: false,
					refetch: () => {
						setError(null);
						refresh();
					},
				}}
			/>
		) : (
			<Skeleton count={4} />
		);

	/** 提交一项设置；返回是否成功（快捷键对话框据此关闭）。 */
	const save = async (patch: Partial<Settings>): Promise<boolean> => {
		setSaving(true);
		setError(null);
		try {
			setInfo(await desktop.setSettings(patch));
			return true;
		} catch (e) {
			setError(e);
			return false;
		} finally {
			setSaving(false);
		}
	};

	return (
		<>
			<Group id="desktop-update" title={t("desktop.groups.update")}>
				<GroupList>
					<UpdateRow info={info} onChanged={refresh} />
					<GroupRow
						id="auto-update"
						icon="refresh"
						title={t("desktop.autoUpdate")}
						meta={t("desktop.autoUpdateHint")}
						trailing={
							<Toggle
								hideLabel
								checked={info.settings.autoUpdate}
								busy={saving}
								onChange={(v) => void save({ autoUpdate: v })}
								label={t("desktop.autoUpdate")}
							/>
						}
					/>
				</GroupList>
			</Group>
			<Group id="desktop-window" title={t("desktop.groups.window")}>
				<GroupList>
					{info.settings.autostart !== undefined && (
						<>
							<GroupRow
								id="autostart"
								icon="rocket"
								title={t("desktop.autostart")}
								meta={
									info.autostartError ? (
										<span className="text-err">{info.autostartError}</span>
									) : info.settings.autostart === null ? (
										t("desktop.autostartUnavailable")
									) : (
										t("desktop.autostartHint")
									)
								}
								trailing={
									<Toggle
										hideLabel
										checked={info.settings.autostart === true}
										disabled={info.settings.autostart === null}
										busy={saving}
										onChange={(v) => void save({ autostart: v })}
										label={t("desktop.autostart")}
									/>
								}
							/>
							<GroupRow
								id="start-hidden"
								icon="eye"
								title={t("desktop.startHidden")}
								meta={t("desktop.startHiddenHint")}
								trailing={
									<Toggle
										hideLabel
										checked={info.settings.startHidden === true}
										disabled={info.settings.autostart !== true}
										busy={saving}
										onChange={(v) => void save({ startHidden: v })}
										label={t("desktop.startHidden")}
									/>
								}
							/>
						</>
					)}
					<GroupRow
						id="close-to-tray"
						icon="tray"
						title={t("desktop.closeToTray")}
						meta={t("desktop.closeToTrayHint")}
						trailing={
							<Toggle
								hideLabel
								checked={info.settings.closeToTray}
								busy={saving}
								onChange={(v) => void save({ closeToTray: v })}
								label={t("desktop.closeToTray")}
							/>
						}
					/>
					<ShortcutRow
						spec={{
							title: t("desktop.shortcut"),
							hint: t("desktop.shortcutHint"),
							placeholder: "Control+Alt+Space",
							value: info.settings.shortcut,
							error: info.shortcutError,
							busy: saving,
							onSave: (shortcut) => save({ shortcut }),
						}}
					/>
					{info.settings.quickShortcut !== undefined && (
						<>
							<ShortcutRow
								spec={{
									title: t("desktop.quickShortcut"),
									hint: t("desktop.quickShortcutHint"),
									placeholder: "Alt+Space",
									value: info.settings.quickShortcut,
									error: info.quickShortcutError,
									busy: saving,
									onSave: (quickShortcut) => save({ quickShortcut }),
								}}
							/>
							<GroupRow
								id="quick-reset"
								icon="clock"
								title={t("desktop.quickReset")}
								meta={t("desktop.quickResetHint")}
								trailing={
									<Select
										size="sm"
										className="w-32"
										aria-label={t("desktop.quickReset")}
										value={String(info.settings.quickResetMinutes ?? 10)}
										disabled={saving}
										options={QUICK_RESET_OPTIONS.map((v) => ({
											value: v,
											label: t(
												`desktop.quickResetOption.${v === "0" ? "never" : v}`,
											),
										}))}
										onChange={(v) =>
											void save({ quickResetMinutes: Number(v) })
										}
									/>
								}
							/>
						</>
					)}
				</GroupList>
				<ErrorText error={error} />
			</Group>
			<LocalAgentGroup />
			<Group title={t("desktop.groups.security")}>
				<GroupList>
					<GroupRow
						id="token-store"
						icon="lock"
						title={t("desktop.tokenStore")}
						meta={t("desktop.tokenStoreHint")}
						trailing={
							<span className="text-xs/normal text-muted">
								{t(`desktop.tokenStoreKind.${info.tokenStore}`)}
							</span>
						}
					>
						{info.tokenStore === "file" && (
							<Callout tone="warn">{t("desktop.fileStore")}</Callout>
						)}
					</GroupRow>
				</GroupList>
			</Group>
		</>
	);
}
