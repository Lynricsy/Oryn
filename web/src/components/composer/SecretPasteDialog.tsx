/**
 * 密钥对话框（两种用法共用一个组件）：
 * - `paste`：粘贴里检测到密钥，对每个不同的值依次询问（只显示种类与长度，不显示明文）：仅本线程（缺省，Esc 也是它）/
 *   起名保存到全局或当前项目 / 不保护按原文粘贴。
 * - `manual`：主动插入密钥（回形针菜单「插入密钥…」、`/secret`、选中文字后 Ctrl/Cmd+Shift+K）：掩码输入框（可切换显示，
 *   不进浏览器 / 密码管理器自动填充）、作用域、可选名字。
 * 保存经调用方的 `save`（`POST /api/v1/chat-secrets`，同名冲突时问是否覆盖）；失败时错误留在对话框里，值不进错误文本。
 * 明文只在本组件的局部状态里，关闭即丢。
 */
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	isUnsafeSecretName,
	normalizeSecretId,
	type SecretKind,
} from "../../lib/secret-detect";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	describeError,
	FIELD,
	IconButton,
	Radio,
} from "../ui/primitives";

export type ChatSecret = Schemas["ChatSecret"];
export type SecretScope = Schemas["ChatSecretScope"];

/** 用户的选择：保护（作用域 + 命名时的名字）。 */
export interface SecretChoice {
	scope: SecretScope;
	/** `global` / `project` 时的名字（已规范化）。 */
	name?: string;
}

export type SecretOutcome =
	| { kind: "saved"; secret: ChatSecret; reused: boolean }
	| { kind: "raw" };

export type SecretRequest =
	| {
			mode: "paste";
			/** 这个值本身（只用来检查名字是否把值编了进去，不显示）。 */
			value: string;
			/** 检测器给的种类与英文名（ENV 赋值是变量名）。 */
			secretKind: SecretKind;
			label: string;
			suggestedName?: string;
			index: number;
			total: number;
	  }
	| { mode: "manual"; prefill?: string; name?: string };

/** 保存被用户撤回（例如同名冲突时没同意覆盖）：对话框保持打开，不显示错误。 */
export class SecretSaveCancelled extends Error {}

const RESERVED_RE = /^e-[0-9a-z]{6}$/;

/** 名字的问题（i18n 键）；没问题返回 null。 */
function nameProblem(
	raw: string,
	value: string,
):
	| "composerPaste.secret.nameInvalid"
	| "composerPaste.secret.nameReserved"
	| "composerPaste.secret.nameUnsafe"
	| null {
	const id = normalizeSecretId(raw);
	if (!id) return "composerPaste.secret.nameInvalid";
	if (RESERVED_RE.test(id)) return "composerPaste.secret.nameReserved";
	if (value && isUnsafeSecretName(raw, value))
		return "composerPaste.secret.nameUnsafe";
	return null;
}

export function SecretPasteDialog({
	request,
	projectAvailable,
	save,
	finish,
}: {
	request: SecretRequest;
	/** 有当前项目（可存到项目作用域）。 */
	projectAvailable: boolean;
	save: (
		value: string,
		choice: SecretChoice,
		label: string | undefined,
	) => Promise<{ secret: ChatSecret; reused: boolean }>;
	/** 结束这次询问：结果，或 null（手动插入时取消）。 */
	finish: (outcome: SecretOutcome | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const paste = request.mode === "paste";
	const [value, setValue] = useState(paste ? "" : (request.prefill ?? ""));
	const [shown, setShown] = useState(false);
	// 带了名字（提及调色板的「新建密钥…」）时缺省存为全局命名密钥
	const [scope, setScope] = useState<SecretScope>(
		!paste && request.name ? "global" : "thread",
	);
	const [name, setName] = useState(
		(paste ? request.suggestedName : request.name) ?? "",
	);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const groupId = useId();
	const secretValue = paste ? request.value : value;
	const label = paste ? request.label : undefined;
	const named = scope !== "thread";
	const problem = named ? nameProblem(name, secretValue) : null;
	const canSave = !busy && secretValue !== "" && (!named || problem === null);

	const run = async (choice: SecretChoice) => {
		if (busy) return;
		setBusy(true);
		setError(null);
		try {
			const r = await save(secretValue, choice, label);
			finish({ kind: "saved", ...r });
		} catch (e) {
			if (!(e instanceof SecretSaveCancelled)) setError(e);
			setBusy(false);
		}
	};
	const submit = (e?: FormEvent) => {
		e?.preventDefault();
		if (!canSave) return;
		void run(
			named
				? { scope, name: normalizeSecretId(name) as string }
				: { scope: "thread" },
		);
	};

	const title = paste
		? t("composerPaste.secret.detectedTitle")
		: t("composerPaste.secret.insertTitle");
	return (
		<Dialog
			open
			title={title}
			// 粘贴时 Esc = 仅本线程（缺省的保护方式）；手动插入时 Esc = 取消
			onClose={
				busy
					? undefined
					: paste
						? () => void run({ scope: "thread" })
						: () => finish(null)
			}
			footer={
				<>
					{paste ? (
						<Button
							variant="ghost"
							disabled={busy}
							data-testid="secret-paste-raw"
							onClick={() => finish({ kind: "raw" })}
						>
							{t("composerPaste.secret.raw")}
						</Button>
					) : (
						<Button
							variant="ghost"
							disabled={busy}
							onClick={() => finish(null)}
						>
							{t("common.cancel")}
						</Button>
					)}
					<Button
						variant="primary"
						disabled={!canSave}
						data-testid="secret-dialog-confirm"
						onClick={() => submit()}
					>
						{paste
							? t("composerPaste.secret.protect")
							: t("composerPaste.secret.insert")}
					</Button>
				</>
			}
		>
			<form className="flex flex-col gap-4" onSubmit={submit}>
				{paste ? (
					<p
						className="flex items-start gap-2 text-muted text-sm"
						data-testid="secret-paste-info"
					>
						<Icon
							name="lock"
							size={15}
							aria-hidden
							className="mt-0.5 shrink-0 text-faint"
						/>
						<span>
							{t("composerPaste.secret.detected", {
								label:
									request.secretKind === "env"
										? request.label
										: t(`composerPaste.secret.kinds.${request.secretKind}`),
								length: request.value.length,
							})}
							{request.total > 1 && (
								<span className="ml-1.5 text-faint">
									{t("composerPaste.secret.progress", {
										i: request.index,
										total: request.total,
									})}
								</span>
							)}
						</span>
					</p>
				) : (
					<label className="flex flex-col gap-[7px]">
						<span className="font-[550] text-[13px] text-fg">
							{t("composerPaste.secret.value")}
						</span>
						<span className="relative flex items-center">
							<input
								// 掩码输入：不进浏览器与密码管理器的自动填充
								type={shown ? "text" : "password"}
								autoComplete="off"
								autoCorrect="off"
								autoCapitalize="off"
								spellCheck={false}
								data-1p-ignore=""
								data-lpignore="true"
								data-bwignore=""
								data-form-type="other"
								data-testid="secret-dialog-value"
								autoFocus
								value={value}
								onChange={(e) => setValue(e.target.value)}
								className={`${FIELD} py-[7px] pr-10 font-mono leading-5`}
							/>
							<IconButton
								icon="eye"
								active={shown}
								box="sm"
								size={14}
								label={
									shown
										? t("composerPaste.secret.hide")
										: t("composerPaste.secret.show")
								}
								className="absolute right-1"
								onClick={() => setShown((s) => !s)}
							/>
						</span>
					</label>
				)}
				<fieldset className="flex flex-col gap-2">
					<legend className="mb-1 font-[550] text-[13px] text-fg">
						{t("composerPaste.secret.scope")}
					</legend>
					{(["thread", "global", "project"] as const).map((s) => (
						// biome-ignore lint/a11y/noLabelWithoutControl: 单选框在 Radio 里（span 包着原生 input）
						<label
							key={s}
							className={`flex items-start gap-2.5 text-sm ${s === "project" && !projectAvailable ? "opacity-50" : "cursor-pointer"}`}
						>
							<Radio
								name={groupId}
								className="mt-0.5"
								checked={scope === s}
								disabled={busy || (s === "project" && !projectAvailable)}
								data-testid={`secret-scope-${s}`}
								onChange={() => setScope(s)}
							/>
							<span className="flex flex-col">
								<span className="text-fg">
									{t(`composerPaste.secret.scopes.${s}`)}
								</span>
								<span className="text-faint text-xs">
									{s === "project" && !projectAvailable
										? t("composerPaste.secret.noProject")
										: t(`composerPaste.secret.scopeHints.${s}`)}
								</span>
							</span>
						</label>
					))}
				</fieldset>
				{named && (
					<label className="flex flex-col gap-[7px]">
						<span className="font-[550] text-[13px] text-fg">
							{t("composerPaste.secret.name")}
						</span>
						<input
							autoComplete="off"
							spellCheck={false}
							data-1p-ignore=""
							data-lpignore="true"
							data-testid="secret-dialog-name"
							value={name}
							placeholder={t("composerPaste.secret.namePlaceholder")}
							onChange={(e) => setName(e.target.value)}
							className={`${FIELD} py-[7px] leading-5`}
						/>
						<span
							className={`text-xs ${problem && name !== "" ? "text-err" : "text-faint"}`}
						>
							{problem && name !== ""
								? t(problem)
								: t("composerPaste.secret.nameHint", {
										id: normalizeSecretId(name) ?? "…",
									})}
						</span>
					</label>
				)}
				{error !== null && (
					<p role="alert" className="text-err text-xs">
						{describeError(error, t)}
					</p>
				)}
				{/* 回车提交 */}
				<button type="submit" hidden aria-hidden tabIndex={-1} />
			</form>
		</Dialog>
	);
}
