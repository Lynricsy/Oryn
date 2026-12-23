/**
 * 主人新建事项（M49）：图标与标题（都必填）、怎样算完成、说明、一开始的状态（计划中 / 在做）。建好后由调用方打开它的对话框；
 * Bot 会收到一条「你建了 #N」的自动消息（服务端发）。图标是引用 chip 与右栏行里事项的 Nerd Font 字形（服务端只收 Nerd 字形），
 * 先预选一个通用的，可换不可清空；Bot 建的事项由 Bot 指定。关闭规则见 `lib/dialog-draft.ts`；建好时表单又改过就留着，
 * 再保存改的是刚建的这一条（图标与状态随新建定下）。
 */
import { type FormEvent, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	useCreateWorkItem,
	useUpdateWorkItem,
	type WorkItem,
} from "../../api/workitem-queries";
import { useDialogDraft } from "../../lib/dialog-draft";
import { PROJECT_GLYPHS } from "../../lib/glyphs";
import {
	type FeaturedGlyphs,
	GlyphPicker,
	type GlyphTab,
} from "../settings/GlyphPicker";
import {
	Button,
	Dialog,
	ErrorText,
	Field,
	Select,
	TextArea,
	TextInput,
} from "../ui/primitives";

/** 标题上限（同服务端）。 */
export const TITLE_LIMIT = 200;

/** 图标的「常用」精选：同项目图标（开发相关的 Nerd 字形）；只有 Nerd 一页。 */
const ITEM_FEATURED: FeaturedGlyphs = { icons: PROJECT_GLYPHS, emoji: [] };
const ITEM_TABS: readonly GlyphTab[] = ["icons"];

/** 预选的图标：nf-md-target（与没有图标时的通用事项图标同形）。 */
export const DEFAULT_ITEM_ICON = "\u{F04FE}";

export function WorkItemCreateDialog({
	botId,
	onClose,
	onCreated,
}: {
	botId: string;
	onClose: () => void;
	onCreated: (item: WorkItem) => void;
}): ReactNode {
	const { t } = useTranslation();
	const create = useCreateWorkItem();
	const [title, setTitle] = useState("");
	const [icon, setIcon] = useState(DEFAULT_ITEM_ICON);
	const [doneMeans, setDoneMeans] = useState("");
	const [description, setDescription] = useState("");
	const [status, setStatus] = useState<"planned" | "working">("working");
	const draft = { title, doneMeans, description };
	const [saved, setSaved] = useState(draft);
	const { dirty, leave, settle } = useDialogDraft(draft, saved, onClose);
	const [created, setCreated] = useState<WorkItem | null>(null);
	const update = useUpdateWorkItem(created?.number ?? "");
	const busy = create.isPending || update.isPending;
	const ready = title.trim() !== "" && !busy;
	const submit = (e?: FormEvent) => {
		e?.preventDefault();
		if (!ready) return;
		const onSuccess = (item: WorkItem) => {
			if (settle(draft, () => onCreated(item))) return;
			setSaved(draft);
			setCreated(item);
		};
		if (created) {
			update.mutate(
				{
					expectedVersion: created.version,
					title: title.trim(),
					doneMeans: doneMeans.trim(),
					description: description.trim(),
				},
				{ onSuccess },
			);
			return;
		}
		create.mutate(
			{
				botId,
				title: title.trim(),
				icon,
				...(doneMeans.trim() ? { doneMeans: doneMeans.trim() } : {}),
				...(description.trim() ? { description: description.trim() } : {}),
				status,
			},
			{ onSuccess },
		);
	};
	return (
		<Dialog
			open
			unsaved={dirty || busy}
			onClose={leave}
			title={t("workItems.create.title")}
			footer={
				<>
					<Button onClick={leave}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						disabled={!ready}
						data-testid="work-item-create-submit"
						onClick={() => submit()}
					>
						{created ? t("common.save") : t("workItems.create.submit")}
					</Button>
				</>
			}
		>
			<form className="flex flex-col gap-4" onSubmit={submit}>
				<Field label={t("workItems.field.title")}>
					<div className="flex items-center gap-2">
						<GlyphPicker
							value={icon}
							featured={ITEM_FEATURED}
							tabs={ITEM_TABS}
							label={t("workItems.field.icon")}
							disabled={busy || created !== null}
							onPick={setIcon}
							triggerClassName="grid h-9 w-9 place-items-center rounded-md border border-border text-base transition-colors duration-150 hover:bg-hover aria-expanded:bg-hover"
						>
							<span data-work-item-icon={icon}>{icon}</span>
						</GlyphPicker>
						<TextInput
							autoFocus
							required
							maxLength={TITLE_LIMIT}
							value={title}
							placeholder={t("workItems.create.titlePlaceholder")}
							onChange={(e) => setTitle(e.target.value)}
						/>
					</div>
				</Field>
				<Field
					label={t("workItems.field.doneMeans")}
					hint={t("workItems.create.doneMeansHint")}
				>
					<TextArea
						mono={false}
						rows={2}
						value={doneMeans}
						onChange={(e) => setDoneMeans(e.target.value)}
					/>
				</Field>
				<Field label={t("workItems.field.description")}>
					<TextArea
						mono={false}
						rows={3}
						value={description}
						onChange={(e) => setDescription(e.target.value)}
					/>
				</Field>
				<Field label={t("workItems.field.status")}>
					<Select
						value={status}
						disabled={busy || created !== null}
						onChange={setStatus}
						options={[
							{ value: "working", label: t("workItems.status.working") },
							{ value: "planned", label: t("workItems.status.planned") },
						]}
					/>
				</Field>
				<ErrorText error={create.error ?? update.error} />
				{/* 回车提交 */}
				<button type="submit" hidden />
			</form>
		</Dialog>
	);
}
