/**
 * 设置 → Bots › 某个 Bot 的技能（M41 D4 / M44）：Bot 在对话里用 `write_skill` 自己写、按版本保存的技能，各 Bot 互不可见。
 * - 列表只列现行技能（名字、描述、作者 Bot / 主人、版本号、更新时间）；没有技能时说明它们从哪来。
 * - 「查看」打开对话框：缺省现行版本，版本选择器可切到任一保留的历史版本（墓碑版标「已删除」，没有正文）。
 *   正文是 Bot 写的 Markdown：按第三方正文渲染（不加载外部图片，尖括号原样显示）。
 * - 删除先确认，成功后列表失效重拉（技能没有 WS 推送）。历史版本服务端仍保留。
 * 新写、修改、删除都只在下一段对话生效。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type BotSkillSummary,
	useBotSkill,
	useBotSkills,
	useDeleteBotSkill,
} from "../../api/bot-queries";
import { Markdown } from "../../components/markdown/Markdown";
import {
	EmptyPanel,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { Badge } from "../../components/ui/data";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Select,
	Spinner,
} from "../../components/ui/primitives";
import { QueryState, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { formatDateTime, formatRelative } from "../../lib/format";

/** 作者、版本号与时间的一行说明（列表行与查看对话框共用）。 */
function SkillFacts({ skill }: { skill: BotSkillSummary }): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<Badge tone={skill.createdBy === "bot" ? "accent" : "neutral"}>
				{t(`botSkills.by.${skill.createdBy}`)}
			</Badge>
			<span className="tabular-nums">
				{t("botSkills.version", { n: skill.version })}
			</span>
			<span aria-hidden className="text-faint">
				·
			</span>
			<time
				dateTime={new Date(skill.createdAt).toISOString()}
				title={formatDateTime(skill.createdAt)}
			>
				{t("botSkills.updated", { when: formatRelative(skill.createdAt) })}
			</time>
		</>
	);
}

export function BotSkillsCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotSkills(botId);
	const [viewing, setViewing] = useState<string | null>(null);
	const [deleting, setDeleting] = useState<string | null>(null);
	return (
		<Group title={t("botSkills.title")} action={q.isFetching && <Spinner />}>
			<div data-testid="bot-skills" className="contents">
				<QueryState
					query={q}
					skeleton={<Skeleton count={1} />}
					isEmpty={(d) => d.skills.length === 0}
					empty={<EmptyPanel>{t("botSkills.empty")}</EmptyPanel>}
				>
					{(d) => (
						<GroupList>
							{d.skills.map((s) => (
								<GroupRow
									key={s.name}
									icon="sparkle"
									title={
										<span
											data-bot-skill={s.name}
											className="truncate font-mono"
										>
											{s.name}
										</span>
									}
									meta={
										<>
											{s.description && (
												<span className="line-clamp-2 w-full min-w-0">
													{s.description}
												</span>
											)}
											<SkillFacts skill={s} />
										</>
									}
									trailing={
										<>
											<Button
												size="sm"
												variant="ghost"
												aria-label={t("botSkills.viewNamed", { name: s.name })}
												onClick={() => setViewing(s.name)}
											>
												{t("botSkills.view")}
											</Button>
											<IconButton
												icon="trash"
												box="sm"
												size={14}
												label={t("botSkills.deleteNamed", { name: s.name })}
												onClick={() => setDeleting(s.name)}
											/>
										</>
									}
								/>
							))}
						</GroupList>
					)}
				</QueryState>
			</div>
			<GroupNote>{t("botSkills.hint")}</GroupNote>
			{viewing && (
				<SkillDialog
					botId={botId}
					name={viewing}
					onClose={() => setViewing(null)}
				/>
			)}
			{deleting && (
				<DeleteSkillDialog
					botId={botId}
					name={deleting}
					onClose={() => setDeleting(null)}
				/>
			)}
		</Group>
	);
}

/** 查看一个技能：缺省现行版本，可切到任一保留的版本。 */
function SkillDialog({
	botId,
	name,
	onClose,
}: {
	botId: string;
	name: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	// undefined = 现行版本
	const [version, setVersion] = useState<number | undefined>(undefined);
	const q = useBotSkill(botId, name, version);
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			// 字符串标题：对话框的可读名称就是技能名；关闭用对话框自带的按钮
			title={name}
		>
			<QueryState
				query={q}
				skeleton={<Skeleton variant="block" height={240} />}
			>
				{(d) => (
					<div data-testid="bot-skill-view" className="flex flex-col gap-3">
						<div className="flex flex-wrap items-center gap-x-1.5 gap-y-2 text-xs/normal text-muted">
							<Select
								size="sm"
								className="w-auto min-w-56"
								aria-label={t("botSkills.versionPick")}
								value={String(d.skill.version)}
								options={d.versions.map((v) => ({
									value: String(v.version),
									label: v.deleted
										? t("botSkills.versionDeleted", { n: v.version })
										: t("botSkills.version", { n: v.version }),
									hint: formatDateTime(v.createdAt),
								}))}
								onChange={(v) => setVersion(Number(v))}
							/>
							{q.isFetching && <Spinner size={12} />}
							<SkillFacts skill={d.skill} />
							{d.skill.deleted && (
								<Badge tone="warn">{t("botSkills.deleted")}</Badge>
							)}
						</div>
						{d.skill.description && (
							<p className="text-fg text-sm">{d.skill.description}</p>
						)}
						{d.skill.deleted ? (
							<p className="text-muted text-sm">{t("botSkills.tombstone")}</p>
						) : (
							<div className="rounded-[14px] bg-inset px-3.5 py-2.5">
								<Markdown text={d.content} />
							</div>
						)}
					</div>
				)}
			</QueryState>
		</Dialog>
	);
}

/** 删除确认：成功后关闭（列表已失效重拉）。 */
function DeleteSkillDialog({
	botId,
	name,
	onClose,
}: {
	botId: string;
	name: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const del = useDeleteBotSkill(botId);
	return (
		<Dialog
			open
			wrapTitle
			onClose={onClose}
			title={t("botSkills.deleteTitle", { name })}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="danger"
						busy={del.isPending}
						onClick={() => del.mutate(name, { onSuccess: onClose })}
					>
						{t("common.delete")}
					</Button>
				</>
			}
		>
			<p className="text-muted text-sm">{t("botSkills.deleteBody")}</p>
			<ErrorText error={del.error} />
		</Dialog>
	);
}
