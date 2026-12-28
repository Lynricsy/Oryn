/**
 * 审批卡里的参数全文（守门人、助手确认卡）：短的直接显示；长的收着，看过全文才能批准（`useParams`）。
 */
import { type ReactNode, use, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { foldSource } from "../../lib/tool-approval";
import { CodeBlock } from "../markdown/Markdown";
import { Icon } from "../ui/icons";
import { OutsideContext } from "./ApprovalFooter";

export interface Params {
	open: boolean;
	setOpen: (open: boolean) => void;
	/** 长、又没点开过：还不能批准 */
	unread: boolean;
}

export function useParams(text: string | undefined): Params {
	const long = text !== undefined && foldSource(text).hidden > 0;
	const [open, setOpen] = useState(!long);
	const [read, setRead] = useState(!long);
	return {
		open,
		setOpen: (next) => {
			setOpen(next);
			if (next) setRead(true);
		},
		unread: !read,
	};
}

export function ApprovalParams({
	text,
	lang = null,
	label,
	params,
	testId,
}: {
	text: string;
	lang?: string | null;
	label: string;
	params: Params;
	testId?: string;
}): ReactNode {
	const root = useRef<HTMLDetailsElement>(null);
	const was = useRef(params.open);
	useLayoutEffect(() => {
		const opened = params.open && !was.current;
		was.current = params.open;
		const el = root.current;
		const scroll = el?.closest<HTMLElement>("[data-card-scroll]");
		// 参数在卡片最下面：点开后滚到眼前。只滚卡片自己（页内跳转不用 `scrollIntoView`）
		if (opened && el && scroll)
			scroll.scrollTop +=
				el.getBoundingClientRect().top - scroll.getBoundingClientRect().top - 8;
	}, [params.open]);
	return (
		<details
			ref={root}
			data-testid={testId}
			open={params.open}
			onToggle={(e) => params.setOpen(e.currentTarget.open)}
			className="group text-xs"
		>
			<summary className="flex cursor-pointer list-none items-center gap-1 text-muted hover:text-fg">
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="transition-transform duration-150 group-open:rotate-90"
				/>
				{label}
			</summary>
			<div className="[&_.md-code]:mb-0 [&_pre]:whitespace-pre-wrap [&_pre]:[overflow-wrap:anywhere]">
				<CodeBlock code={text} lang={lang} whole />
			</div>
		</details>
	);
}

/**
 * 内容不完整时的说明。`denyOnly`：在对话里也看不到全文，只能拒绝；`inThread`：打开对话能看到全文，对话以外给链接。
 */
export function Incomplete({
	denyOnly = false,
	inThread = false,
}: {
	denyOnly?: boolean;
	inThread?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const href = use(OutsideContext);
	return (
		<p
			data-approval-truncated=""
			className="m-0 flex items-start gap-1.5 text-warn-ink text-xs"
		>
			<Icon name="alert" size={13} aria-hidden className="mt-px shrink-0" />
			<span>
				{t(
					denyOnly
						? "ui.approval.truncated"
						: inThread
							? "ui.approval.partial"
							: "ui.approval.incomplete",
				)}
				{inThread && href && (
					<Link
						to={href}
						className="ml-1.5 underline underline-offset-2 hover:text-fg"
					>
						{t("ui.approval.openThread")}
					</Link>
				)}
			</span>
		</p>
	);
}
