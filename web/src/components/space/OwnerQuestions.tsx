/**
 * Space 协调对话的提问卡：协调者用 `ask_owner` 挂出的问题，停在输入坞里等主人回答，不占协调者的回合。
 * 每张卡自己提交，提交时带卡片 id；在输入框里打字不会结掉任何一张。推荐项只加标记，不预选。
 * 问题与选项由协调者写，可能转述它读到的不可信内容：一律作文本节点显示，不解析 Markdown、不生成链接与图片。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type OwnerQuestion,
	useOwnerQuestions,
	useSettleOwnerQuestion,
} from "../../api/owner-question-queries";
import { formatDateTime } from "../../lib/format";
import { OPTION, OPTION_IDLE, OPTION_ON } from "../thread/AskBody";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Checkbox, Radio, TextArea } from "../ui/primitives";

export function OwnerQuestions({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const questions = useOwnerQuestions().filter((q) => q.threadId === threadId);
	const [open, setOpen] = useState(true);
	const body = useId();
	if (questions.length === 0) return null;
	return (
		<section data-testid="owner-questions" className="px-3.5 py-2.5">
			<button
				type="button"
				aria-expanded={open}
				aria-controls={body}
				onClick={() => setOpen((v) => !v)}
				className="flex w-full items-center gap-1.5 text-left font-medium text-fg text-xs"
			>
				<Icon
					name={open ? "chevronDown" : "chevronRight"}
					size={12}
					className="shrink-0 text-faint"
				/>
				<span className="min-w-0 flex-1">
					{t("space.questions.title", { count: questions.length })}
				</span>
			</button>
			{/* 收起只是隐藏：写到一半的回答留着 */}
			<ul
				id={body}
				hidden={!open}
				className="mt-2 max-h-[45dvh] divide-y divide-border overflow-y-auto overscroll-contain"
			>
				{questions.map((q) => (
					<li key={q.id} className="py-3 first:pt-0 last:pb-0">
						<QuestionCard q={q} />
					</li>
				))}
			</ul>
		</section>
	);
}

function QuestionCard({ q }: { q: OwnerQuestion }): ReactNode {
	const { t } = useTranslation();
	const group = useId();
	const [selected, setSelected] = useState<number[]>([]);
	const [text, setText] = useState("");
	const settle = useSettleOwnerQuestion(q);
	// 成功后到清单刷新之前也不能再点
	const busy = settle.isPending || settle.isSuccess;
	const Control = q.multi ? Checkbox : Radio;
	const toggle = (i: number) =>
		setSelected((prev) => {
			if (!q.multi) return [i];
			return prev.includes(i) ? prev.filter((x) => x !== i) : [...prev, i];
		});
	return (
		<fieldset
			disabled={busy}
			data-question-id={q.id}
			className="m-0 flex min-w-0 flex-col gap-1.5 border-0 p-0"
		>
			<legend className="mb-1.5 max-w-full whitespace-pre-wrap break-words font-medium text-fg text-sm leading-snug">
				{q.question}
			</legend>
			{q.options.map((o, i) => {
				const checked = selected.includes(i);
				return (
					// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox / Radio 组件（内含原生 input）
					<label
						key={o.label}
						className={`flex cursor-pointer items-start gap-2.5 ${OPTION} ${checked ? OPTION_ON : OPTION_IDLE}`}
					>
						<Control
							name={group}
							className="mt-0.5"
							checked={checked}
							onChange={() => toggle(i)}
						/>
						<span className="min-w-0 flex-1 break-words">
							<span className="text-fg text-sm">{o.label}</span>
							{q.recommended === i && (
								<span className="ml-2 inline-flex align-middle">
									<Badge tone="accent">{t("ui.recommended")}</Badge>
								</span>
							)}
							{o.description && (
								<span className="mt-0.5 block text-muted text-xs leading-relaxed">
									{o.description}
								</span>
							)}
						</span>
					</label>
				);
			})}
			<TextArea
				rows={q.options.length ? 1 : 2}
				maxLength={4000}
				value={text}
				aria-label={t(
					q.options.length ? "ui.otherAnswer" : "space.questions.placeholder",
				)}
				placeholder={t(
					q.options.length ? "ui.otherAnswer" : "space.questions.placeholder",
				)}
				onChange={(e) => setText(e.target.value)}
			/>
			<div className="mt-1 flex flex-wrap items-center justify-end gap-2">
				<span className="min-w-0 flex-1 text-2xs text-faint">
					{t("space.questions.expires", {
						time: formatDateTime(q.expiresAt),
					})}
				</span>
				<Button
					size="sm"
					variant="ghost"
					onClick={() => settle.mutate("dismiss")}
				>
					{t("space.questions.dismiss")}
				</Button>
				<Button
					size="sm"
					variant="accent"
					disabled={selected.length === 0 && !text.trim()}
					onClick={() => settle.mutate({ selected, text: text.trim() })}
				>
					{t("space.questions.submit")}
				</Button>
			</div>
		</fieldset>
	);
}
