/**
 * 附件条上的占位卡片（`<li>`，放进 `AttachmentStrip` 的列表里）：折叠粘贴与密钥（只显示打码，可删除）。
 * 删除卡片即删掉输入框里的占位，反之亦然（卡片按输入框里出现的占位生成）。
 * 粘贴卡片带首行预览与发送方式（同 omp 的大段粘贴菜单，但不弹窗、随时可改）：折叠（缺省）/ 包成 `<ATT>` 块 /
 * 存为文件附件（上传成 `paste-N.md`；粘贴里有密钥占位、或没有附件入口时没有这一项）/ 展开为可编辑文本。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type ComposerToken, tokenLabel } from "../../lib/composer-tokens";
import { tokenTone } from "../../lib/token-style";
import { Icon } from "../ui/icons";
import { TokenLabel } from "../ui/TokenPill";

type CardToken = Extract<ComposerToken, { kind: "paste" | "secret" }>;
type PasteToken = Extract<ComposerToken, { kind: "paste" }>;

/** 卡片用的占位（输入框里出现的粘贴与密钥，按出现顺序）。 */
export function cardTokens(present: readonly ComposerToken[]): CardToken[] {
	return present.filter(
		(t): t is CardToken => t.kind === "paste" || t.kind === "secret",
	);
}

const CHIP =
	"attachment-chip-in relative flex max-w-72 items-center gap-2 rounded-lg border border-border bg-panel py-1 pr-2.5 pl-1 text-xs shadow-xs";
const ACTION =
	"shrink-0 rounded px-1 transition-colors hover:bg-hover hover:text-fg";

/** 当前发送方式（折叠 / 包成块）的高亮。 */
const ACTIVE = "bg-accent/12 font-medium text-accent-ink";
export function TokenCards({
	tokens,
	onExpand,
	onWrap,
	onToFile,
	canToFile,
	onRemove,
}: {
	tokens: readonly CardToken[];
	/** 折叠粘贴展开为可编辑文本。 */
	onExpand: (token: PasteToken) => void;
	/** 折叠 ⇄ 包成 `<ATT>` 块。 */
	onWrap: (token: PasteToken, wrapped: boolean) => void;
	/** 改为文件附件上传。 */
	onToFile: (token: PasteToken) => void;
	/** 这段粘贴能否存为文件（没有密钥占位、有附件入口）。 */
	canToFile: (token: PasteToken) => boolean;
	onRemove: (token: CardToken) => void;
}): ReactNode {
	const { t } = useTranslation();
	const glyph = tokenTone("paste").glyph;
	return tokens.map((tok) => {
		const name = tokenLabel(tok.display);
		const paste = tok.kind === "paste" ? tok : null;
		const preview = paste
			? (paste.text.split("\n").find((l) => l.trim() !== "") ?? "").trim()
			: "";
		return (
			<li
				key={tok.display}
				data-testid={paste ? "paste-card" : "secret-card"}
				className={CHIP}
				title={paste ? paste.text.slice(0, 600) : undefined}
			>
				<span className="relative flex h-10 w-10 shrink-0 items-center justify-center rounded-md bg-inset text-faint">
					<Icon name={paste ? "clipboard" : "key"} size={20} />
				</span>
				<div className="flex min-w-0 flex-col gap-0.5">
					<span className="block truncate font-medium text-fg">
						{paste ? (
							<TokenLabel label={name} glyphClass={glyph} />
						) : (
							t("composerPaste.card.secret", { name })
						)}
					</span>
					{paste ? (
						<>
							<span className="block truncate text-2xs text-faint">
								{preview}
							</span>
							<fieldset
								aria-label={t("composerPaste.card.sendAs")}
								className="m-0 flex min-w-0 items-center gap-0.5 border-0 p-0 text-2xs"
							>
								<button
									type="button"
									aria-pressed={!paste.wrapped}
									title={t("composerPaste.card.foldHint")}
									className={`${ACTION} ${paste.wrapped ? "text-faint" : ACTIVE}`}
									onClick={() => onWrap(paste, false)}
								>
									{t("composerPaste.card.fold")}
								</button>
								<button
									type="button"
									aria-pressed={paste.wrapped}
									title={t("composerPaste.card.wrapHint")}
									className={`${ACTION} ${paste.wrapped ? ACTIVE : "text-faint"}`}
									onClick={() => onWrap(paste, true)}
								>
									{t("composerPaste.card.wrap")}
								</button>
								{canToFile(paste) && (
									<button
										type="button"
										title={t("composerPaste.card.fileHint", {
											name: `paste-${paste.n}.md`,
										})}
										className={`${ACTION} text-faint`}
										onClick={() => onToFile(paste)}
									>
										{t("composerPaste.card.file")}
									</button>
								)}
								<button
									type="button"
									title={t("composerPaste.card.expandHint")}
									className={`${ACTION} text-faint`}
									onClick={() => onExpand(paste)}
								>
									{t("composerPaste.card.expand")}
								</button>
							</fieldset>
						</>
					) : (
						<span
							className="font-mono text-2xs text-faint tracking-widest"
							aria-hidden
						>
							••••••••
						</span>
					)}
				</div>
				<button
					type="button"
					aria-label={t("attachments.remove", { name: tok.display })}
					className="absolute -top-1.5 -right-1.5 flex h-5 w-5 items-center justify-center rounded-full bg-ink text-ink-fg shadow-xs transition-[scale] duration-150 hover:scale-110"
					onClick={() => onRemove(tok)}
				>
					<Icon name="close" size={11} weight="bold" />
				</button>
			</li>
		);
	});
}
