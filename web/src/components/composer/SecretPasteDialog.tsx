/**
 * 密钥询问（两种用法共用一个组件），停靠在输入框上方（`ComposerPrompt`，与 Ask 卡片同一外观），不弹窗：
 * - `paste`：粘贴里检测到密钥，对每个不同的值依次询问（只显示种类与长度，不显示明文）：仅本线程（缺省，Esc 与
 *   标题栏按钮也是它）/ 起名保存到全局或当前项目 / 不保护按原文粘贴。焦点落在「保护」上，回车即确认。
 *   `threadAvailable` 为 false（房间：一条消息发给几个 Bot 的对话）时没有「仅本线程」，焦点落在名字上，关掉即取消。
 * - `manual`：主动插入密钥（附件菜单「插入密钥…」、`/secret`、选中文字后 Ctrl/Cmd+Shift+K）：掩码输入框（可切换显示，
 *   不进浏览器 / 密码管理器自动填充）、作用域、可选名字。
 * 保存经调用方的 `save`（`POST /api/v1/chat-secrets`，同名冲突时问是否覆盖）；失败时错误留在面板里，值不进错误文本。
 * 明文只在本组件的局部状态里，关闭即丢。
 */
import {
	type FormEvent,
	type ReactNode,
	type Ref,
	useId,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	isUnsafeSecretName,
	normalizeSecretId,
	type SecretKind,
} from "../../lib/secret-detect";
import {
	Button,
	describeError,
	FIELD,
	IconButton,
	Radio,
} from "../ui/primitives";
import {
	ComposerPrompt,
	PROMPT_OPTION,
	PROMPT_OPTION_IDLE,
	PROMPT_OPTION_ON,
} from "./ComposerPrompt";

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
	rootRef,
	request,
	threadAvailable = true,
	projectAvailable,
	save,
	finish,
}: {
	/** 面板根元素（把焦点交回面板时用） */
	rootRef?: Ref<HTMLElement>;
	request: SecretRequest;
	/** 有唯一的线程（可存成「仅本线程」）。 */
	threadAvailable?: boolean;
	/** 有当前项目（可存到项目作用域）。 */
	projectAvailable: boolean;
	save: (
		value: string,
		choice: SecretChoice,
		label: string | undefined,
	) => Promise<{ secret: ChatSecret; reused: boolean }>;
	/** 结束这次询问：结果，或 null（取消）。 */
	finish: (outcome: SecretOutcome | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const paste = request.mode === "paste";
	const [value, setValue] = useState(paste ? "" : (request.prefill ?? ""));
	const [shown, setShown] = useState(false);
	// 带了名字（提及调色板的「新建密钥…」）时缺省存为全局命名密钥
	const [scope, setScope] = useState<SecretScope>(
		!threadAvailable || (!paste && request.name) ? "global" : "thread",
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
		<ComposerPrompt
			icon="key"
			warn
			title={title}
			testId="secret-prompt"
			rootRef={rootRef}
			// 粘贴时标题栏按钮与 Esc = 仅本线程（缺省的保护方式）；手动插入时 = 取消
			dismissLabel={
				paste && threadAvailable
					? t("composerPaste.secret.scopes.thread")
					: t("common.cancel")
			}
			onDismiss={
				busy
					? undefined
					: paste && threadAvailable
						? () => void run({ scope: "thread" })
						: () => finish(null)
			}
			footer={
				<>
					{paste && (
						<Button
							size="sm"
							variant="ghost"
							disabled={busy}
							data-testid="secret-paste-raw"
							onClick={() => finish({ kind: "raw" })}
						>
							{t("composerPaste.secret.raw")}
						</Button>
					)}
					<Button
						size="sm"
						variant="primary"
						busy={busy}
						disabled={!canSave}
						data-testid="secret-dialog-confirm"
						// 粘贴时焦点落在这里：回车即按所选方式保护（文本框里的回车不会把消息先发出去）
						autoFocus={paste && threadAvailable}
						onClick={() => submit()}
					>
						{paste
							? t("composerPaste.secret.protect")
							: t("composerPaste.secret.insert")}
					</Button>
				</>
			}
		>
			<form className="flex flex-col gap-3" onSubmit={submit}>
				{paste ? (
					<p className="text-muted text-sm" data-testid="secret-paste-info">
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
								// biome-ignore lint/a11y/noAutofocus: 主动插入密钥时面板就是为输入这个值打开的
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
				<fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0">
					<legend className="mb-1.5 font-medium text-sm/normal text-fg">
						{t("composerPaste.secret.scope")}
					</legend>
					{(
						(threadAvailable
							? ["thread", "global", "project"]
							: ["global"]) as SecretScope[]
					).map((s) => {
						const off = s === "project" && !projectAvailable;
						return (
							// biome-ignore lint/a11y/noLabelWithoutControl: 单选框在 Radio 里（span 包着原生 input）
							<label
								key={s}
								className={`flex items-start gap-2.5 ${PROMPT_OPTION} ${scope === s ? PROMPT_OPTION_ON : PROMPT_OPTION_IDLE} ${off ? "opacity-50" : "cursor-pointer"}`}
							>
								<Radio
									name={groupId}
									className="mt-0.5"
									checked={scope === s}
									disabled={busy || off}
									data-testid={`secret-scope-${s}`}
									onChange={() => setScope(s)}
								/>
								<span className="min-w-0 flex-1">
									<span className="text-sm/normal text-fg">
										{t(`composerPaste.secret.scopes.${s}`)}
									</span>
									<span className="mt-0.5 block text-muted text-xs leading-relaxed">
										{off
											? t("composerPaste.secret.noProject")
											: t(`composerPaste.secret.scopeHints.${s}`)}
									</span>
								</span>
							</label>
						);
					})}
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
							// biome-ignore lint/a11y/noAutofocus: 必须起名才能保护，面板打开就等着填它
							autoFocus={paste && !threadAvailable}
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
		</ComposerPrompt>
	);
}
