/**
 * 主人新建事项（M49）：图标与标题（标题必填）、怎样算完成、说明、一开始的状态（计划中 / 在做）。建好后由调用方打开它的对话框；
 * Bot 会收到一条「你建了 #N」的自动消息（服务端发）。图标是引用 chip 与右栏行里事项的字形，Bot 建的事项由 Bot 指定。
 */
import { type FormEvent, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useCreateWorkItem, type WorkItem } from "../../api/workitem-queries";
import { PROJECT_GLYPHS } from "../../lib/glyphs";
import { type FeaturedGlyphs, GlyphPicker } from "../settings/GlyphPicker";
import { Icon } from "../ui/icons";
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

/** 图标的「常用」精选：同项目图标（开发相关的 Nerd 字形）。 */
const ITEM_FEATURED: FeaturedGlyphs = { icons: PROJECT_GLYPHS, emoji: [] };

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
	const [icon, setIcon] = useState<string>();
	const [doneMeans, setDoneMeans] = useState("");
	const [description, setDescription] = useState("");
	const [status, setStatus] = useState<"planned" | "working">("working");
	const ready = title.trim() !== "" && !create.isPending;
	const submit = (e?: FormEvent) => {
		e?.preventDefault();
		if (!ready) return;
		create.mutate(
			{
				botId,
				title: title.trim(),
				...(icon ? { icon } : {}),
				...(doneMeans.trim() ? { doneMeans: doneMeans.trim() } : {}),
				...(description.trim() ? { description: description.trim() } : {}),
				status,
			},
			{ onSuccess: onCreated },
		);
	};
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("workItems.create.title")}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						disabled={!ready}
						data-testid="work-item-create-submit"
						onClick={() => submit()}
					>
						{t("workItems.create.submit")}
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
							label={t("workItems.field.icon")}
							removeLabel={t("workItems.create.iconNone")}
							onRemove={() => setIcon(undefined)}
							onPick={setIcon}
							triggerClassName="grid h-9 w-9 place-items-center rounded-md border border-border text-base transition-colors duration-150 hover:bg-hover aria-expanded:bg-hover"
						>
							{icon ? (
								<span data-work-item-icon={icon}>{icon}</span>
							) : (
								<Icon name="target" size={16} className="text-faint" />
							)}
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
						onChange={setStatus}
						options={[
							{ value: "working", label: t("workItems.status.working") },
							{ value: "planned", label: t("workItems.status.planned") },
						]}
					/>
				</Field>
				<ErrorText error={create.error} />
				{/* 回车提交 */}
				<button type="submit" hidden />
			</form>
		</Dialog>
	);
}
