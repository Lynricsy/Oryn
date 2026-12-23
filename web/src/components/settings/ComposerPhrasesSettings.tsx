/**
 * 设置 → 输入与快捷键 → 常用语与习惯（M47）：
 * 1. 「显示常用语」「从我发的消息里学习」两个开关（`PUT composer/settings`，乐观写入）与「清空学习记录」（应用内确认后
 *    `DELETE composer/habits`）。说明里写明习惯不进模型、只记主人亲手发的短句、90 天没再出现自动删除。
 * 2. 常用语列表：新增 / 改写在对话框里填（≤ 120 字，计数提示；关闭规则见 `lib/dialog-draft.ts`），⋯ 里编辑 / 删除；行尾上移 / 下移（键盘与读屏），整行可拖
 *    动重排（鼠标捷径）。上限 50 条；重复（409 `phrase_exists`）与已满（409 `phrase_limit`）给本地文案。
 * 查询随 WS `composer.changed` 失效（`useRealtimeComposerSync`），别的设备改了这里跟着变。
 */
import type { TFunction } from "i18next";
import { type FormEvent, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import {
	type ComposerPhrase,
	DEFAULT_COMPOSER_SETTINGS,
	MAX_PHRASE_CHARS,
	MAX_PHRASES,
	useClearComposerHabits,
	useComposerPhrases,
	useComposerSettings,
	useDeleteComposerPhrase,
	usePutComposerSettings,
	useReorderComposerPhrases,
	useSaveComposerPhrase,
} from "../../api/composer-queries";
import { confirmAction } from "../../lib/confirm";
import { useDialogDraft } from "../../lib/dialog-draft";
import { isImeKeyEvent } from "../../lib/ime";
import {
	Button,
	Dialog,
	describeError,
	ErrorText,
	IconButton,
	Menu,
	Spinner,
	TextArea,
	Toggle,
} from "../ui/primitives";
import {
	FormField,
	Group,
	GroupList,
	GroupRow,
	Reveal,
	Tile,
} from "../ui/workbench";
import { AvatarRow } from "./agent-config-ui";

export default function ComposerPhrasesSettings(): ReactNode {
	return (
		<>
			<LearningGroup />
			<PhrasesGroup />
		</>
	);
}

function LearningGroup(): ReactNode {
	const { t } = useTranslation();
	const settings = useComposerSettings();
	const put = usePutComposerSettings();
	const clear = useClearComposerHabits();
	const cur = settings.data ?? DEFAULT_COMPOSER_SETTINGS;
	const ready = settings.data !== undefined;
	const [cleared, setCleared] = useState(false);
	const set = (patch: Partial<typeof cur>) => put.mutate({ ...cur, ...patch });
	const onClear = async () => {
		if (
			!(await confirmAction({
				title: t("composerSettings.clearConfirm"),
				body: t("composerSettings.clearConfirmBody"),
				action: t("composerSettings.clearAction"),
				danger: true,
			}))
		)
			return;
		setCleared(false);
		clear.mutate(undefined, { onSuccess: () => setCleared(true) });
	};
	return (
		<Group
			id="phrases"
			title={t("composerSettings.title")}
			action={put.isPending || clear.isPending ? <Spinner /> : undefined}
		>
			<GroupList>
				<GroupRow
					icon="quote"
					title={t("composerSettings.phrases")}
					meta={t("composerSettings.phrasesHint")}
					trailing={
						<Toggle
							hideLabel
							label={t("composerSettings.phrases")}
							checked={cur.phrases}
							disabled={!ready}
							onChange={(on) => set({ phrases: on })}
						/>
					}
				/>
				<GroupRow
					icon="brain"
					title={t("composerSettings.learning")}
					meta={t("composerSettings.learningHint")}
					trailing={
						<Toggle
							hideLabel
							label={t("composerSettings.learning")}
							checked={cur.learning}
							disabled={!ready}
							onChange={(on) => set({ learning: on })}
						/>
					}
				/>
				<GroupRow
					icon="eraser"
					title={t("composerSettings.clear")}
					meta={
						cleared
							? t("composerSettings.cleared")
							: t("composerSettings.clearHint")
					}
					trailing={
						<Button
							size="sm"
							variant="danger"
							disabled={clear.isPending}
							onClick={() => void onClear()}
						>
							{t("composerSettings.clearAction")}
						</Button>
					}
				/>
			</GroupList>
			<ErrorText error={settings.error ?? put.error ?? clear.error} />
		</Group>
	);
}

/** 常用语写入失败的文案：重复与已满用本地文案（服务端原文只有中文）。 */
function phraseError(e: unknown, t: TFunction): string | null {
	if (e instanceof ApiError && e.code === "phrase_exists")
		return t("composerSettings.errors.exists");
	if (e instanceof ApiError && e.code === "phrase_limit")
		return t("composerSettings.errors.limit", { max: MAX_PHRASES });
	return null;
}

/** 打开对话框时的常用语；`id` 省略 = 新增。 */
interface Draft {
	id?: string;
	text: string;
}

function PhrasesGroup(): ReactNode {
	const { t } = useTranslation();
	const q = useComposerPhrases();
	const del = useDeleteComposerPhrase();
	const reorder = useReorderComposerPhrases();
	const phrases = q.data ?? [];
	const full = phrases.length >= MAX_PHRASES;
	const pending = del.isPending || reorder.isPending;
	const [draft, setDraft] = useState<Draft | null>(null);
	const [dragging, setDragging] = useState<string | null>(null);

	const moveTo = (id: string, to: number) => {
		const from = phrases.findIndex((p) => p.id === id);
		if (from < 0 || to < 0 || to >= phrases.length || from === to) return;
		const ids = phrases.map((p) => p.id);
		ids.splice(from, 1);
		ids.splice(to, 0, id);
		reorder.mutate(ids);
	};
	const remove = async (p: ComposerPhrase) => {
		if (
			!(await confirmAction({
				title: t("composerSettings.deleteConfirm", { text: p.text }),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		del.mutate(p.id);
	};

	return (
		<Group
			title={t("composerSettings.phraseList")}
			meta={t("composerSettings.count", {
				n: phrases.length,
				max: MAX_PHRASES,
			})}
			action={
				<>
					{pending && <Spinner />}
					<Button
						size="sm"
						icon="plus"
						disabled={full || !q.data}
						title={
							full
								? t("composerSettings.errors.limit", { max: MAX_PHRASES })
								: undefined
						}
						onClick={() => setDraft({ text: "" })}
					>
						{t("composerSettings.add")}
					</Button>
				</>
			}
		>
			{q.error ? (
				<ErrorText error={q.error} />
			) : !q.data ? (
				<Spinner />
			) : phrases.length === 0 ? (
				<p className="px-1.5 text-faint text-sm">
					{t("composerSettings.empty")}
				</p>
			) : (
				<GroupList>
					{phrases.map((p, i) => (
						// 整行可拖（拖动是鼠标捷径，键盘与读屏用行尾的上移 / 下移按钮）
						<AvatarRow
							key={p.id}
							data-testid="composer-phrase-row"
							draggable={!pending}
							onDragStart={(e) => {
								e.dataTransfer?.setData("text/plain", p.id);
								if (e.dataTransfer) e.dataTransfer.effectAllowed = "move";
								setDragging(p.id);
							}}
							onDragEnd={() => setDragging(null)}
							onDragOver={(e) => {
								if (dragging) e.preventDefault();
							}}
							onDrop={(e) => {
								if (!dragging) return;
								e.preventDefault();
								moveTo(dragging, i);
								setDragging(null);
							}}
							className={`${pending ? "" : "cursor-grab"} ${dragging === p.id ? "opacity-50" : ""}`}
							leading={<Tile icon="quote" />}
							title={
								<span className="min-w-0 truncate font-normal" title={p.text}>
									{p.text}
								</span>
							}
							trailing={
								<>
									<Reveal>
										<IconButton
											icon="chevronUp"
											box="sm"
											label={t("composerSettings.moveUp")}
											disabled={pending || i === 0}
											onClick={() => moveTo(p.id, i - 1)}
										/>
										<IconButton
											icon="chevronDown"
											box="sm"
											label={t("composerSettings.moveDown")}
											disabled={pending || i === phrases.length - 1}
											onClick={() => moveTo(p.id, i + 1)}
										/>
									</Reveal>
									<Menu
										trigger={(tp) => (
											<IconButton
												icon="more"
												box="sm"
												label={t("composerSettings.more")}
												{...tp}
											/>
										)}
										items={[
											{
												key: "edit",
												icon: "edit",
												label: t("common.edit"),
												disabled: pending,
												onSelect: () => setDraft({ id: p.id, text: p.text }),
											},
											{
												key: "delete",
												icon: "trash",
												label: t("common.delete"),
												danger: true,
												disabled: pending,
												onSelect: () => void remove(p),
											},
										]}
									/>
								</>
							}
						/>
					))}
				</GroupList>
			)}
			<p className="px-1.5 text-faint text-xs">
				{t("composerSettings.phraseListHint", {
					max: MAX_PHRASES,
					chars: MAX_PHRASE_CHARS,
				})}
			</p>
			<ErrorText error={del.error ?? reorder.error} />
			{draft && <PhraseDialog initial={draft} onClose={() => setDraft(null)} />}
		</Group>
	);
}

function PhraseDialog({
	initial,
	onClose,
}: {
	initial: Draft;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const save = useSaveComposerPhrase();
	/** 新增的存下之后就有了 id：接着改的是这一条 */
	const [id, setId] = useState(initial.id);
	const [text, setText] = useState(initial.text);
	const [saved, setSaved] = useState(initial.text);
	const { dirty, leave, settle } = useDialogDraft(text, saved, onClose);
	const chars = [...text.trim()].length;
	const valid = chars > 0 && chars <= MAX_PHRASE_CHARS;
	const submit = (e: FormEvent) => {
		e.preventDefault();
		if (!valid || save.isPending) return;
		save.mutate(
			{ id, text: text.trim() },
			{
				onSuccess: (phrase) => {
					if (settle(text)) return;
					setSaved(text);
					setId(phrase.id);
				},
			},
		);
	};
	const saveError = save.error
		? (phraseError(save.error, t) ?? describeError(save.error, t))
		: null;
	return (
		<Dialog
			open
			unsaved={dirty || save.isPending}
			onClose={leave}
			title={
				initial.id === undefined
					? t("composerSettings.add")
					: t("composerSettings.editTitle")
			}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form="composer-phrase-form"
						variant="primary"
						disabled={!valid || save.isPending}
					>
						{save.isPending && <Spinner size={12} />}
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id="composer-phrase-form"
				className="flex flex-col gap-3"
				onSubmit={submit}
			>
				<FormField
					label={t("composerSettings.phraseText")}
					aside={t("composerSettings.charCount", {
						n: chars,
						max: MAX_PHRASE_CHARS,
					})}
				>
					{(fp) => (
						<TextArea
							{...fp}
							autoFocus
							mono={false}
							rows={3}
							value={text}
							aria-invalid={chars > MAX_PHRASE_CHARS || undefined}
							onChange={(e) => setText(e.target.value)}
							onKeyDown={(e) => {
								// Enter 保存，Shift+Enter 换行（常用语多是一句话）
								if (
									e.key === "Enter" &&
									!e.shiftKey &&
									!isImeKeyEvent(e.nativeEvent)
								) {
									e.preventDefault();
									e.currentTarget.form?.requestSubmit();
								}
							}}
						/>
					)}
				</FormField>
				{chars > MAX_PHRASE_CHARS && (
					<p role="alert" className="text-err text-sm">
						{t("composerSettings.errors.tooLong", {
							max: MAX_PHRASE_CHARS,
						})}
					</p>
				)}
				{saveError && (
					<p role="alert" className="text-err text-sm">
						{saveError}
					</p>
				)}
			</form>
		</Dialog>
	);
}
