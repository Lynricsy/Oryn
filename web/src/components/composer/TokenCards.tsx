/**
 * 附件条上的占位卡片（`<li>`，放进 `AttachmentStrip` 的列表里）：折叠粘贴（首行预览、行数，可展开为可编辑文本、可删除）
 * 与密钥（只显示打码与长度、可删除）。删除卡片即删掉输入框里的占位，反之亦然（卡片按输入框里出现的占位生成）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ComposerToken } from "../../lib/composer-tokens";
import { Icon } from "../ui/icons";

type CardToken = Extract<ComposerToken, { kind: "paste" | "secret" }>;

/** 卡片用的占位（输入框里出现的粘贴与密钥，按出现顺序）。 */
export function cardTokens(present: readonly ComposerToken[]): CardToken[] {
	return present.filter(
		(t): t is CardToken => t.kind === "paste" || t.kind === "secret",
	);
}

const CHIP =
	"attachment-chip-in relative flex max-w-60 items-center gap-2 rounded-lg border border-border bg-panel py-1 pr-2.5 pl-1 text-xs shadow-xs";

export function TokenCards({
	tokens,
	onExpand,
	onRemove,
}: {
	tokens: readonly CardToken[];
	/** 折叠粘贴展开为可编辑文本。 */
	onExpand: (token: CardToken) => void;
	onRemove: (token: CardToken) => void;
}): ReactNode {
	const { t } = useTranslation();
	return tokens.map((tok) => {
		const name = tok.display.slice(
			String.fromCodePoint(tok.display.codePointAt(0) ?? 0).length,
		);
		const paste = tok.kind === "paste";
		const preview = paste
			? (tok.text.split("\n").find((l) => l.trim() !== "") ?? "").trim()
			: "";
		return (
			<li
				key={tok.display}
				data-testid={paste ? "paste-card" : "secret-card"}
				className={CHIP}
				title={paste ? tok.text.slice(0, 600) : undefined}
			>
				<span className="relative flex h-10 w-10 shrink-0 items-center justify-center rounded-md bg-inset text-faint">
					<Icon name={paste ? "clipboard" : "key"} size={20} />
				</span>
				<span className="flex min-w-0 flex-col gap-1">
					<span className="block truncate font-medium text-fg">
						{paste ? name : t("composerPaste.card.secret", { name })}
					</span>
					<span className="flex min-w-0 items-center gap-1.5 text-2xs text-faint">
						{paste ? (
							<>
								<span className="min-w-0 truncate">{preview}</span>
								<button
									type="button"
									className="shrink-0 rounded px-1 text-accent-ink hover:bg-hover"
									onClick={() => onExpand(tok)}
								>
									{t("composerPaste.card.expand")}
								</button>
							</>
						) : (
							<span className="font-mono tracking-widest" aria-hidden>
								••••••••
							</span>
						)}
					</span>
				</span>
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
