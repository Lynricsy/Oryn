/**
 * 项目设置「关联项目」（M53）：本项目可以挂载哪些项目的仓库。每行是一条关联：对方项目名（链到它的主页）、仓库、
 * 挂载名与说明（失焦保存；存成之前都算没保存，离开先问）、「新线程缺省挂载」开关、删除（确认后只删这一个方向）；
 * 对方已归档或没有仓库的行置灰。
 * 「添加关联」对话框按服务端同一规则预览缺省挂载名（没改就不发，由服务端算），缺省勾选缺省挂载与反向关联。
 * 页底只读列出关联了本项目的项目。
 */
import {
	type ChangeEvent,
	type FormEvent,
	type ReactNode,
	useId,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import {
	linkErrorText,
	MAX_PROJECT_LINKS,
	type ProjectLink,
	type ProjectLinkRef,
	type PutProjectLinkRequest,
	useDeleteProjectLink,
	useProjectLinks,
	usePutProjectLink,
} from "../../../api/project-links-queries";
import { useProjects } from "../../../api/queries";
import { Badge, Card } from "../../../components/ui/data";
import {
	Button,
	Checkbox,
	Dialog,
	EmptyState,
	Field,
	IconButton,
	Select,
	TextInput,
	Toggle,
} from "../../../components/ui/primitives";
import {
	EmptyLine,
	LoadError,
	Skeleton,
} from "../../../components/ui/QueryState";
import { confirmAction } from "../../../lib/confirm";
import { clearSent, useDialogDraft } from "../../../lib/dialog-draft";
import { useUnsaved } from "../../../lib/leave-page";
import {
	defaultMountName,
	uniqueMountName,
	validMountName,
} from "../../../lib/mount-name";
import { useDropSavedDraft } from "../../../state/kept-drafts";

const MAX_NOTE = 500;

/**
 * 失焦保存的单行文字：与服务端值不同就算没保存，校验没过、保存在途、保存失败都算。
 * `commit` 返回是否存成；存成时没再改过才换回显示服务端的值。
 */
function useBlurText(saved: string, commit: (v: string) => Promise<boolean>) {
	const [draft, setDraft] = useState<string | null>(null);
	useUnsaved(draft !== null && draft.trim() !== saved);
	useDropSavedDraft(draft, saved, setDraft);
	return {
		value: draft ?? saved,
		"data-draft-kept": "",
		onChange: (e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value),
		onBlur: () => {
			if (draft === null) return;
			const v = draft.trim();
			if (v === saved) {
				setDraft(null);
				return;
			}
			void commit(v).then((ok) => {
				if (ok) setDraft(clearSent<string | null>(draft, null));
			});
		},
	};
}

/** 一条关联：两行，上面是对方项目与操作，下面是可编辑的挂载名、说明与缺省挂载开关。 */
function LinkRow({
	projectId,
	link: l,
}: {
	projectId: string;
	link: ProjectLink;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutProjectLink();
	const del = useDeleteProjectLink();
	/** 最近一次失败与出错的那一项：别的项存成了不清掉它 */
	const [err, setErr] = useState<{ at: string; text: string } | null>(null);
	const clearErr = (at: string) =>
		setErr((now) => (now?.at === at ? null : now));
	const target = { projectId, linkedProjectId: l.linkedProjectId };
	const save = async (
		at: keyof PutProjectLinkRequest,
		body: PutProjectLinkRequest,
	): Promise<boolean> => {
		clearErr(at);
		try {
			// 不用 `mutate` 的回调：同一行接着又存了别的，前一次的回调就不执行了
			await put.mutateAsync({ ...target, body });
			return true;
		} catch (e) {
			setErr({ at, text: linkErrorText(e, t) });
			return false;
		}
	};
	const mount = useBlurText(l.mountName, async (mountName) => {
		if (validMountName(mountName)) return save("mountName", { mountName });
		setErr({ at: "mountName", text: t("projectLinks.mountNameRule") });
		return false;
	});
	const note = useBlurText(l.note, (v) => save("note", { note: v }));
	const remove = async () => {
		const ok = await confirmAction({
			title: t("projectLinks.deleteConfirm", { name: l.linkedProjectName }),
			body: t("projectLinks.deleteBody"),
			action: t("common.delete"),
			danger: true,
		});
		if (!ok) return;
		clearErr("delete");
		del.mutate(target, {
			onError: (e) => setErr({ at: "delete", text: linkErrorText(e, t) }),
		});
	};
	return (
		<li
			data-testid="project-link-row"
			data-mount={l.mountName}
			className="flex flex-col gap-2 py-3 first:pt-1 last:pb-1"
		>
			<div
				className={`flex min-w-0 items-center gap-2 ${l.available ? "" : "opacity-60"}`}
			>
				<Link
					to={`/projects/${l.linkedProjectId}`}
					className="min-w-0 truncate font-medium text-fg text-sm hover:underline"
				>
					{l.linkedProjectName}
				</Link>
				<span className="min-w-0 truncate font-mono text-faint text-xs">
					{l.repo ?? (l.hosted ? t("projectLinks.hosted") : "")}
				</span>
				{!l.available && (
					<Badge tone="warn" icon="alert">
						{t("projectLinks.unavailable")}
					</Badge>
				)}
				<span className="ml-auto" />
				<IconButton
					icon="trash"
					box="sm"
					label={t("projectLinks.deleteLabel", { name: l.linkedProjectName })}
					pending={del.isPending}
					onClick={() => void remove()}
				/>
			</div>
			<div
				className={`flex flex-wrap items-center gap-2 ${l.available ? "" : "opacity-60"}`}
			>
				{/* 失败时保留输入，再失焦就重试 */}
				<TextInput
					{...mount}
					aria-label={t("projectLinks.mountNameFor", {
						name: l.linkedProjectName,
					})}
					className="w-44 font-mono"
					maxLength={40}
					autoComplete="off"
					spellCheck={false}
				/>
				<TextInput
					{...note}
					aria-label={t("projectLinks.noteFor", { name: l.linkedProjectName })}
					className="min-w-48 flex-1"
					maxLength={MAX_NOTE}
					placeholder={t("projectLinks.notePlaceholder")}
				/>
				<Toggle
					checked={l.autoMount}
					onChange={(v) => void save("autoMount", { autoMount: v })}
					label={t("projectLinks.autoMount")}
				/>
			</div>
			{err && (
				<p role="alert" className="text-err text-xs">
					{err.text}
				</p>
			)}
		</li>
	);
}

/** 「添加关联」对话框。`links` 是本项目现有的关联（排除已关联的项目、预览去重后的挂载名）。 */
function AddDialog({
	project,
	links,
	onClose,
}: {
	project: Project;
	links: readonly ProjectLink[];
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const put = usePutProjectLink();
	const projects = useProjects();
	const all = projects.data?.projects;
	const linked = new Set(links.map((l) => l.linkedProjectId));
	const candidates = (all ?? []).filter(
		(p) =>
			p.id !== project.id &&
			!linked.has(p.id) &&
			!p.archivedAt &&
			(p.hosted || Boolean(p.repoUrl)),
	);
	const [pick, setPick] = useState("");
	/** 用户改过的挂载名；null = 用预览的缺省名（不发给服务端，由服务端按同一规则算） */
	const [mount, setMount] = useState<string | null>(null);
	const [autoMount, setAutoMount] = useState(true);
	const [note, setNote] = useState("");
	const [reverse, setReverse] = useState(true);
	const [err, setErr] = useState<string | null>(null);
	const { dirty, leave } = useDialogDraft(
		{ mount: mount ?? "", note },
		{ mount: "", note: "" },
		onClose,
	);
	const chosen = candidates.find((p) => p.id === pick);
	const preview = chosen
		? uniqueMountName(
				defaultMountName(chosen),
				links.map((l) => l.mountName),
			)
		: "";
	const name = mount ?? preview;
	const nameOk = validMountName(name);

	const submit = (e: FormEvent) => {
		e.preventDefault();
		if (!chosen || !nameOk) return;
		setErr(null);
		put.mutate(
			{
				projectId: project.id,
				linkedProjectId: chosen.id,
				body: {
					...(mount !== null && mount !== preview ? { mountName: mount } : {}),
					autoMount,
					...(note.trim() ? { note: note.trim() } : {}),
					reverse,
				},
			},
			{ onSuccess: onClose, onError: (e) => setErr(linkErrorText(e, t)) },
		);
	};

	return (
		<Dialog
			open
			unsaved={dirty || put.isPending}
			onClose={leave}
			title={t("projectLinks.add")}
			bodyTestId="project-link-add"
			footer={
				<>
					<Button onClick={leave}>{t("common.cancel")}</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={put.isPending}
						disabled={!chosen || !nameOk}
					>
						{t("projectLinks.add")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-4"
				// 加好后这个项目就不在候选里了，等结果期间不能再改
				inert={put.isPending}
				onSubmit={submit}
			>
				<LoadError query={projects} />
				{all && candidates.length === 0 ? (
					<EmptyLine>{t("projectLinks.noCandidates")}</EmptyLine>
				) : (
					<Field label={t("projectLinks.project")}>
						<Select
							value={pick}
							placeholder={t("projectLinks.pickProject")}
							onChange={(v) => {
								setPick(v);
								setMount(null);
								setErr(null);
							}}
							options={candidates.map((p) => ({ value: p.id, label: p.name }))}
						/>
					</Field>
				)}
				<Field
					label={t("projectLinks.mountName")}
					hint={
						nameOk || !name
							? t("projectLinks.mountNameHint", { name: name || "…" })
							: t("projectLinks.mountNameRule")
					}
				>
					<TextInput
						className="font-mono"
						value={name}
						disabled={!chosen}
						readOnly={put.isPending}
						maxLength={40}
						autoComplete="off"
						spellCheck={false}
						onChange={(e) => setMount(e.target.value)}
					/>
				</Field>
				<Field label={t("projectLinks.note")}>
					<TextInput
						value={note}
						readOnly={put.isPending}
						maxLength={MAX_NOTE}
						placeholder={t("projectLinks.notePlaceholder")}
						onChange={(e) => setNote(e.target.value)}
					/>
				</Field>
				<div className="flex flex-col gap-2">
					{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input） */}
					<label className="inline-flex items-center gap-2 self-start text-sm">
						<Checkbox
							checked={autoMount}
							onChange={(e) => setAutoMount(e.target.checked)}
						/>
						{t("projectLinks.autoMount")}
					</label>
					{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input） */}
					<label className="inline-flex items-center gap-2 self-start text-sm">
						<Checkbox
							checked={reverse}
							onChange={(e) => setReverse(e.target.checked)}
						/>
						{t("projectLinks.reverse")}
					</label>
				</div>
				{err && (
					<p role="alert" className="text-err text-sm">
						{err}
					</p>
				)}
			</form>
		</Dialog>
	);
}

/** 关联了本项目的项目（只读）。 */
function LinkedByCard({
	refs,
}: {
	refs: readonly ProjectLinkRef[];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Card title={t("projectLinks.linkedBy")} icon="link">
			<ul data-testid="project-linked-by" className="flex flex-col gap-1.5">
				{refs.map((r) => (
					<li key={r.projectId} className="flex min-w-0 items-center gap-2">
						<Link
							to={`/projects/${r.projectId}`}
							className="min-w-0 truncate text-fg text-sm hover:underline"
						>
							{r.projectName}
						</Link>
						<span className="min-w-0 truncate text-faint text-xs">
							{t("projectLinks.mountedAs")}{" "}
							<span className="font-mono">{r.mountName}</span>
						</span>
					</li>
				))}
			</ul>
		</Card>
	);
}

export function LinkedTab({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const list = useProjectLinks(project.id);
	const [adding, setAdding] = useState(false);
	const links = list.data?.links;
	const full = (links?.length ?? 0) >= MAX_PROJECT_LINKS;
	return (
		<div data-testid="project-links" className="flex flex-col gap-4">
			<p className="text-muted text-sm">{t("projectLinks.intro")}</p>
			<Card
				title={t("projectLinks.title")}
				icon="link"
				action={
					<Button
						size="sm"
						icon="plus"
						disabled={!links || full}
						disabledReason={full ? t("projectLinks.limit") : undefined}
						onClick={() => setAdding(true)}
					>
						{t("projectLinks.add")}
					</Button>
				}
			>
				<div className="flex flex-col gap-2">
					{list.isPending && <Skeleton variant="rows" count={2} />}
					<LoadError query={list} />
					{links && links.length > 0 && (
						<ul className="flex flex-col divide-y divide-border">
							{links.map((l) => (
								<LinkRow
									key={l.linkedProjectId}
									projectId={project.id}
									link={l}
								/>
							))}
						</ul>
					)}
					{links?.length === 0 && (
						<EmptyState icon="link" title={t("projectLinks.empty")} />
					)}
					{full && (
						<p className="text-faint text-xs">{t("projectLinks.limit")}</p>
					)}
				</div>
			</Card>
			{list.data && list.data.linkedBy.length > 0 && (
				<LinkedByCard refs={list.data.linkedBy} />
			)}
			{adding && links && (
				<AddDialog
					project={project}
					links={links}
					onClose={() => setAdding(false)}
				/>
			)}
		</div>
	);
}
