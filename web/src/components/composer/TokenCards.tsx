/**
 * 附件条上的占位卡片（`<li>`，放进 `AttachmentStrip` 的列表里）：折叠粘贴与密钥，和文件卡片一样高（图标 + 两行字）。
 * 删除卡片即删掉输入框里的占位，反之亦然（卡片按输入框里出现的占位生成）。输入框里的占位只有图标与编号，
 * 额外信息在卡片上：粘贴是编号、行数（或字数）、包成块时的标记与首行预览，点一下在输入框上方打开发送方式面板
 * （`PastePrompt`）；密钥是名字或编号与打码。卡片的图标与编号用占位同一色调。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type ComposerToken, tokenLabel } from "../../lib/composer-tokens";
import { TOKEN_WEIGHT, tokenTone } from "../../lib/token-style";
import { Icon } from "../ui/icons";
import { pasteSize } from "./PastePrompt";

type CardToken = Extract<ComposerToken, { kind: "paste" | "secret" }>;

/** 卡片用的占位（输入框里出现的粘贴与密钥，按出现顺序）。 */
export function cardTokens(present: readonly ComposerToken[]): CardToken[] {
	return present.filter(
		(t): t is CardToken => t.kind === "paste" || t.kind === "secret",
	);
}

const CHIP =
	"attachment-chip-in relative flex max-w-72 items-center rounded-lg border border-border bg-panel text-xs shadow-xs";
const BODY = "flex min-w-0 items-center gap-2 py-1 pr-2.5 pl-1 text-left";

export function TokenCards({
	tokens,
	onOpen,
	onRemove,
}: {
	tokens: readonly CardToken[];
	/** 打开粘贴的发送方式面板。 */
	onOpen: (token: Extract<CardToken, { kind: "paste" }>) => void;
	onRemove: (token: CardToken) => void;
}): ReactNode {
	const { t } = useTranslation();
	return tokens.map((tok) => {
		const tone = tokenTone(tok.kind);
		const name = tokenLabel(tok.display);
		const paste = tok.kind === "paste" ? tok : null;
		const body = (
			<>
				<span
					className={`relative flex h-10 w-10 shrink-0 items-center justify-center rounded-md ${tone.bg} ${tone.glyph}`}
				>
					<Icon name={paste ? "clipboard" : "key"} size={20} />
				</span>
				<span className="flex min-w-0 flex-col gap-0.5">
					<span className="flex min-w-0 items-baseline gap-1.5">
						<span className={`truncate ${TOKEN_WEIGHT} ${tone.ink}`}>
							{name}
						</span>
						<span className="shrink-0 text-2xs text-faint">
							{paste
								? paste.wrapped
									? `${pasteSize(paste.text, t)} · ${t("composerPaste.card.wrap")}`
									: pasteSize(paste.text, t)
								: t("composerPaste.card.secret")}
						</span>
					</span>
					{paste ? (
						<span className="block truncate text-2xs text-faint">
							{(
								paste.text.split("\n").find((l) => l.trim() !== "") ?? ""
							).trim()}
						</span>
					) : (
						<span
							className="font-mono text-2xs text-faint tracking-widest"
							aria-hidden
						>
							••••••••
						</span>
					)}
				</span>
			</>
		);
		return (
			<li
				key={tok.display}
				data-testid={paste ? "paste-card" : "secret-card"}
				className={CHIP}
			>
				{paste ? (
					<button
						type="button"
						title={t("composerPaste.card.change")}
						className={`${BODY} rounded-lg transition-colors hover:bg-hover`}
						onClick={() => onOpen(paste)}
					>
						{body}
					</button>
				) : (
					<div className={BODY}>{body}</div>
				)}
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
