/**
 * 大段粘贴菜单（行数 ≥ 100，同 omp `presentLargePasteMenu`）：折叠为占位（缺省，Esc 也是它）/ 包成 `<ATT>` 块 /
 * 存为文件附件（上传成 `paste-N.md`）/ 原样插入可编辑文本。粘贴里有被保护的密钥时没有「存为文件」（文件里只会是占位）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Icon, type IconName } from "../ui/icons";
import { Dialog } from "../ui/primitives";

export type PasteChoice = "fold" | "wrap" | "file" | "editable";

const OPTIONS: { choice: PasteChoice; icon: IconName }[] = [
	{ choice: "fold", icon: "clipboard" },
	{ choice: "wrap", icon: "fileText" },
	{ choice: "file", icon: "attach" },
	{ choice: "editable", icon: "textT" },
];

export function PasteMenu({
	lines,
	allowFile,
	fileName,
	onChoose,
}: {
	lines: number;
	/** 可以存为文件（没有密钥占位、有附件入口）。 */
	allowFile: boolean;
	/** 存为文件时的文件名（`paste-N.md`）。 */
	fileName: string;
	onChoose: (choice: PasteChoice) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Dialog
			open
			title={t("composerPaste.menu.title", { n: lines })}
			onClose={() => onChoose("fold")}
		>
			<div
				role="menu"
				aria-label={t("composerPaste.menu.title", { n: lines })}
				className="flex flex-col gap-1"
				data-testid="paste-menu"
			>
				{OPTIONS.filter((o) => o.choice !== "file" || allowFile).map((o, i) => (
					<button
						key={o.choice}
						type="button"
						role="menuitem"
						data-choice={o.choice}
						// biome-ignore lint/a11y/noAutofocus: 缺省项（折叠）先获得焦点，回车即选
						autoFocus={i === 0}
						className="flex items-start gap-3 rounded-lg px-3 py-2 text-left transition-colors hover:bg-hover focus-visible:bg-hover focus-visible:outline-none"
						onClick={() => onChoose(o.choice)}
					>
						<Icon
							name={o.icon}
							size={16}
							aria-hidden
							className="mt-0.5 shrink-0 text-faint"
						/>
						<span className="flex min-w-0 flex-col">
							<span className="text-fg text-sm">
								{t(`composerPaste.menu.${o.choice}`)}
							</span>
							<span className="text-faint text-xs">
								{t(`composerPaste.menu.${o.choice}Hint`, { name: fileName })}
							</span>
						</span>
					</button>
				))}
			</div>
			<p className="mt-3 text-faint text-xs">
				{t("composerPaste.menu.escHint")}
			</p>
		</Dialog>
	);
}
