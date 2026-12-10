/**
 * 长文本粘贴的发送方式（停靠在输入框上方，`ComposerPrompt`，与密钥询问同一外观）：粘贴一折叠就打开，附件条上的
 * 粘贴卡片点一下也能再打开。不挡输入也不挡发送：占位已经按缺省的「折叠」落进输入框，这里只是换一种发法。
 * 选项：折叠（缺省）/ 包成 `<ATT>` 块 / 存为文件附件（上传成 `paste-N.md`；有密钥占位或没有附件入口时没有）/
 * 展开为可编辑文本；选了就关。正文是前几行预览。
 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type ComposerToken, lineCount } from "../../lib/composer-tokens";
import { TOKEN_WEIGHT, tokenTone } from "../../lib/token-style";
import {
	ComposerPrompt,
	PROMPT_OPTION,
	PROMPT_OPTION_IDLE,
	PROMPT_OPTION_ON,
} from "./ComposerPrompt";

type PasteToken = Extract<ComposerToken, { kind: "paste" }>;

export type PasteChoice = "fold" | "wrap" | "file" | "expand";

/** 预览最多这么多行。 */
const PREVIEW_LINES = 6;

/** 粘贴的大小：多行按行数，单行按字数。 */
export function pasteSize(text: string, t: TFunction): string {
	const lines = lineCount(text);
	return lines > 1
		? t("composerPaste.lines", { n: lines })
		: t("composerPaste.chars", { n: text.length });
}

export function PastePrompt({
	token,
	canToFile,
	onChoose,
	onClose,
}: {
	token: PasteToken;
	/** 能否存为文件（没有密钥占位、有附件入口）。 */
	canToFile: boolean;
	onChoose: (choice: PasteChoice) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const current: PasteChoice = token.wrapped ? "wrap" : "fold";
	const choices: PasteChoice[] = canToFile
		? ["fold", "wrap", "file", "expand"]
		: ["fold", "wrap", "expand"];
	const preview = token.text.split("\n").slice(0, PREVIEW_LINES).join("\n");
	const tone = tokenTone("paste");
	return (
		<ComposerPrompt
			icon="clipboard"
			testId="paste-prompt"
			title={
				<>
					<span className={`${TOKEN_WEIGHT} ${tone.ink}`}>#{token.n}</span>{" "}
					<span className="font-normal text-muted">
						{t("composerPaste.prompt.title", {
							size: pasteSize(token.text, t),
						})}
					</span>
				</>
			}
			dismissLabel={t("common.close")}
			onDismiss={onClose}
		>
			<pre
				data-testid="paste-prompt-preview"
				className="mb-3 max-h-28 overflow-hidden whitespace-pre-wrap break-all rounded-md bg-inset px-2.5 py-1.5 font-mono text-2xs text-muted [mask-image:linear-gradient(to_bottom,black_70%,transparent)]"
			>
				{preview}
			</pre>
			<fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0">
				<legend className="mb-1.5 font-medium text-[13.5px] text-fg">
					{t("composerPaste.card.sendAs")}
				</legend>
				{choices.map((c) => (
					<button
						key={c}
						type="button"
						data-choice={c}
						aria-pressed={c === current}
						className={`${PROMPT_OPTION} ${c === current ? PROMPT_OPTION_ON : PROMPT_OPTION_IDLE}`}
						onClick={() => onChoose(c)}
					>
						<span className="text-[13.5px] text-fg">
							{t(`composerPaste.card.${c}`)}
						</span>
						<span className="mt-0.5 block text-muted text-xs leading-relaxed">
							{c === "file"
								? t("composerPaste.card.fileHint", {
										name: `paste-${token.n}.md`,
									})
								: t(`composerPaste.card.${c}Hint`)}
						</span>
					</button>
				))}
			</fieldset>
		</ComposerPrompt>
	);
}
