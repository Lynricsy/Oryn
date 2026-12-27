/**
 * 设置 → 输入与快捷键 → 选区快捷动作（M22）：自定义的右键菜单动作，名称 + 提示词，选中文字后连同选区交给模型。
 * D 分组列表：每条一行（名称 + 提示词首行），行尾悬停出现上移 / 下移，⋯ 里编辑 / 删除（删除先经应用内确认
 * `confirmAction`）；新增与编辑在对话框里填（关闭规则见 `lib/dialog-draft.ts`）。每次改动都整体 PUT（`saveSelectionActions`，成功后写回查询缓存，
 * 菜单读的副本由 AppShell 的 `useSelectionActionsSync` 跟上）。
 * 名称 ≤ 24 字、提示词 ≤ 2000 字，与服务端校验一致。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type FormEvent, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	saveSelectionActions,
	useSelectionActions,
} from "../../api/selection-actions-queries";
import { confirmAction } from "../../lib/confirm";
import { useDialogDraft } from "../../lib/dialog-draft";
import type { SelectionAction } from "../../state/selection-actions";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Menu,
	Spinner,
	TextArea,
	TextInput,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { FormField, Group, GroupList, GroupRow, Reveal } from "../ui/workbench";
import { EmptyPanel, GroupNote } from "./agent-config-ui";

const ID_CHARS = "abcdefghijklmnopqrstuvwxyz0123456789";

/** 8 位 `[a-z0-9]` 的新 id，避开已有的。 */
function newActionId(taken: readonly string[]): string {
	for (;;) {
		const bytes = crypto.getRandomValues(new Uint8Array(8));
		const id = Array.from(bytes, (b) => ID_CHARS[b % ID_CHARS.length]).join("");
		if (!taken.includes(id)) return id;
	}
}

/** 打开对话框时的条目；`id` 为 null 表示新增。 */
interface Draft {
	id: string | null;
	name: string;
	prompt: string;
}

export default function SelectionActionsSettings(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useSelectionActions();
	const actions = q.data?.actions ?? [];
	const [pending, setPending] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const [draft, setDraft] = useState<Draft | null>(null);

	/** 在服务端最新的列表上改；成功返回 true，失败把错误交给 `fail`。 */
	const save = async (
		change: (latest: SelectionAction[]) => SelectionAction[],
		fail: (e: unknown) => void,
	): Promise<boolean> => {
		setPending(true);
		try {
			await saveSelectionActions(qc, change);
			return true;
		} catch (e) {
			fail(e);
			return false;
		} finally {
			setPending(false);
		}
	};
	const saveList = (
		change: (latest: SelectionAction[]) => SelectionAction[],
	) => {
		setError(null);
		void save(change, setError);
	};
	const move = (i: number, by: -1 | 1) => {
		const id = actions[i]?.id;
		const otherId = actions[i + by]?.id;
		saveList((latest) => {
			const from = latest.findIndex((a) => a.id === id);
			const to = latest.findIndex((a) => a.id === otherId);
			const a = latest[from];
			const b = latest[to];
			return a && b ? latest.with(from, b).with(to, a) : latest;
		});
	};
	const remove = async (action: SelectionAction) => {
		if (
			!(await confirmAction({
				title: t("selectionActions.deleteConfirm", { name: action.name }),
				body: t("selectionActions.deleteConfirmBody"),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		saveList((latest) => latest.filter((a) => a.id !== action.id));
	};
	/** 已有的条目只写回 `changed` 里的字段：没动过的可能在别处改过了。 */
	const saveDraft = (
		action: SelectionAction,
		changed: Partial<SelectionAction>,
		fail: (e: unknown) => void,
	) =>
		save(
			(latest) =>
				latest.some((a) => a.id === action.id)
					? latest.map((a) => (a.id === action.id ? { ...a, ...changed } : a))
					: [...latest, action],
			fail,
		);

	return (
		<Group
			id="selection-actions"
			title={t("selectionActions.title")}
			tip={t("selectionActions.tip")}
			action={
				<>
					{pending && <Spinner />}
					<Button
						size="sm"
						icon="plus"
						pending={pending}
						disabled={!q.data}
						onClick={() => setDraft({ id: null, name: "", prompt: "" })}
					>
						{t("selectionActions.add")}
					</Button>
				</>
			}
		>
			<LoadError query={q} />
			{q.isPending ? (
				<Skeleton />
			) : !q.data ? null : actions.length === 0 ? (
				<EmptyPanel>{t("selectionActions.empty")}</EmptyPanel>
			) : (
				<GroupList>
					{actions.map((a, i) => (
						<GroupRow
							key={a.id}
							icon="bolt"
							title={<span className="truncate">{a.name}</span>}
							meta={
								<span className="min-w-0 truncate">
									{a.prompt.split("\n", 1)[0]}
								</span>
							}
							trailing={
								<>
									<Reveal>
										<IconButton
											icon="chevronUp"
											box="sm"
											label={t("selectionActions.moveUp")}
											pending={pending}
											disabled={i === 0}
											onClick={() => move(i, -1)}
										/>
										<IconButton
											icon="chevronDown"
											box="sm"
											label={t("selectionActions.moveDown")}
											pending={pending}
											disabled={i === actions.length - 1}
											onClick={() => move(i, 1)}
										/>
									</Reveal>
									<Menu
										trigger={(p) => (
											<IconButton
												icon="more"
												box="sm"
												label={t("selectionActions.more")}
												{...p}
											/>
										)}
										items={[
											{
												key: "edit",
												icon: "edit",
												label: t("common.edit"),
												disabled: pending,
												onSelect: () =>
													setDraft({
														id: a.id,
														name: a.name,
														prompt: a.prompt,
													}),
											},
											{
												key: "delete",
												icon: "trash",
												label: t("common.delete"),
												danger: true,
												disabled: pending,
												onSelect: () => void remove(a),
											},
										]}
									/>
								</>
							}
						/>
					))}
				</GroupList>
			)}
			<GroupNote>{t("selectionActions.hint")}</GroupNote>
			<ErrorText error={error} />
			{draft && (
				<ActionDialog
					initial={draft}
					taken={actions.map((a) => a.id)}
					pending={pending}
					onSave={saveDraft}
					onClose={() => setDraft(null)}
				/>
			)}
		</Group>
	);
}

function ActionDialog({
	initial,
	taken,
	pending,
	onSave,
	onClose,
}: {
	initial: Draft;
	/** 已有条目的 id */
	taken: readonly string[];
	pending: boolean;
	/** `changed` 是其中改过的字段；成功返回 true，失败把错误交给 `fail` */
	onSave: (
		action: SelectionAction,
		changed: Partial<SelectionAction>,
		fail: (e: unknown) => void,
	) => Promise<boolean>;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState(initial);
	const [saved, setSaved] = useState(initial);
	const [error, setError] = useState<unknown>(null);
	const { dirty, leave, settle } = useDialogDraft(draft, saved, onClose);
	const valid = draft.name.trim() !== "" && draft.prompt.trim() !== "";
	const submit = async (e: FormEvent) => {
		e.preventDefault();
		if (!valid || pending) return;
		setError(null);
		const id = draft.id ?? newActionId(taken);
		const name = draft.name.trim();
		const prompt = draft.prompt.trim();
		const ok = await onSave(
			{ id, name, prompt },
			{
				...(name !== saved.name ? { name } : {}),
				...(prompt !== saved.prompt ? { prompt } : {}),
			},
			setError,
		);
		if (!ok || settle(draft)) return;
		// 新增的已经存下：接着改的是这一条
		setSaved({ ...draft, id });
		setDraft((d) => ({ ...d, id }));
	};
	return (
		<Dialog
			open
			unsaved={dirty || pending}
			onClose={leave}
			title={initial.id === null ? t("selectionActions.add") : t("common.edit")}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form="selection-action-form"
						variant="primary"
						busy={pending}
						disabled={!valid}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id="selection-action-form"
				className="flex flex-col gap-3"
				onSubmit={(e) => void submit(e)}
			>
				<FormField label={t("selectionActions.name")}>
					{(p) => (
						<TextInput
							{...p}
							autoFocus
							maxLength={24}
							value={draft.name}
							onChange={(e) => setDraft({ ...draft, name: e.target.value })}
						/>
					)}
				</FormField>
				<FormField
					label={t("selectionActions.prompt")}
					aside={t("selectionActions.promptHint")}
				>
					{(p) => (
						<TextArea
							{...p}
							mono={false}
							rows={6}
							maxLength={2000}
							value={draft.prompt}
							onChange={(e) => setDraft({ ...draft, prompt: e.target.value })}
						/>
					)}
				</FormField>
				<ErrorText error={error} />
			</form>
		</Dialog>
	);
}
