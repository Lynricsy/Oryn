/**
 * 新建 / 编辑 Space：名称、图标、目标、项目（含「无项目」）。新建需要协调宿主可用：不可用时禁用提交并给出原因；
 * 服务端 409 `coordinator_unavailable` 显示其 `message`，`space_name_taken` 标在名称框上。新建成功后跳到 Space 页。
 * 改动过就拦下后退（`useBackGuard`）、Esc、右上角关闭、点遮罩与「取消」，确认放弃才关；编辑始终写回打开时的那个 Space。
 * 保存途中又改过就不关，改过的仍算没保存；新建的已经建好时，接着改的是它。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useNavigationType } from "react-router";
import { ApiError } from "../../api/client";
import { useCoordinatorStatus } from "../../api/coordinator-queries";
import { useProjects } from "../../api/queries";
import {
	type Space,
	useCreateSpace,
	useUpdateSpace,
} from "../../api/space-queries";
import { useBackGuard } from "../../lib/back-guard";
import { confirmAction } from "../../lib/confirm";
import {
	confirmDiscard,
	sameDraft,
	useMounted,
	useSettle,
} from "../../lib/dialog-draft";
import { usePhone } from "../../lib/landscape";
import { showToast } from "../../state/toasts";
import { closeOnCompact } from "../layout/pane-parts";
import { BadgeIconPicker } from "../settings/BadgeIconPicker";
import { Callout } from "../ui/data";
import {
	Button,
	Dialog,
	ErrorText,
	Field,
	Select,
	TextArea,
	TextInput,
} from "../ui/primitives";
import { LoadError } from "../ui/QueryState";

export function SpaceDialog({
	space,
	away = false,
	onClose,
}: {
	/** 给出时为编辑；打开期间保持同一份，不随页面换 Space */
	space?: Space;
	/** 页面已经换到别的 Space */
	away?: boolean;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const projects = useProjects();
	const coordinator = useCoordinatorStatus();
	const create = useCreateSpace();
	const [created, setCreated] = useState<Space | null>(null);
	const target = space ?? created;
	const update = useUpdateSpace(target?.id ?? "");
	const [name, setName] = useState(space?.name ?? "");
	const [icon, setIcon] = useState(space?.icon ?? "");
	const [goal, setGoal] = useState(space?.goal ?? "");
	const [projectId, setProjectId] = useState(space?.projectId ?? "");
	const unavailable = !space && coordinator.data?.available === false;
	const busy = create.isPending || update.isPending;
	const error = create.error ?? update.error;
	const nameTaken =
		error instanceof ApiError && error.code === "space_name_taken";
	const draft = { name, icon, goal, projectId };
	/** 打开时或上次保存时的内容 */
	const [saved, setSaved] = useState(draft);
	const dirty = !sameDraft(draft, saved);
	const settle = useSettle(draft, onClose);
	const open = useMounted();
	// 改过就一直拦着后退：改回原样时不撤标记，否则接着再改会和异步的 history.back() 抢先后
	const [guarded, setGuarded] = useState(false);
	if (dirty && !guarded) setGuarded(true);
	const leave = async () => {
		if (busy) return;
		if (
			!dirty ||
			(await (space
				? confirmAction({
						title: t("space.discardTitle", { name: space.name }),
						body: t("space.discardBody"),
						action: t("space.discard"),
					})
				: confirmDiscard(t)))
		)
			onClose();
	};
	// 手机上由对话框自己接返回
	useBackGuard(!usePhone() && guarded, () => void leave());
	const navigation = useNavigationType();
	// 换到了别的 Space。一次后退多步会越过上面的标记，那时由 `leave` 去问，问完之前对话框留着；
	// 其余跳转离开前已经确认过（`lib/leave-page.ts`），或没有改动，直接关掉
	const asking = guarded && navigation === "POP";
	useEffect(() => {
		if (away && !asking) onClose();
	}, [away, asking, onClose]);
	const submit = async () => {
		const trimmed = name.trim();
		if (!trimmed) return;
		if (target) {
			await update.mutateAsync({
				...(trimmed !== saved.name.trim() ? { name: trimmed } : {}),
				...(icon !== saved.icon ? { icon } : {}),
				...(goal !== saved.goal ? { goal } : {}),
				...(projectId !== saved.projectId ? { projectId } : {}),
			});
			if (
				!settle(draft, () => {
					onClose();
					if (!created) return;
					closeOnCompact();
					navigate(`/space/${created.id}`);
				})
			)
				setSaved(draft);
			return;
		}
		const from = location.pathname;
		const made = await create.mutateAsync({
			name: trimmed,
			...(icon ? { icon } : {}),
			...(goal.trim() ? { goal: goal.trim() } : {}),
			...(projectId ? { projectId } : {}),
		});
		// 等的时候去了别处：不带走，给个入口
		if (!open.current || location.pathname !== from) {
			if (open.current) onClose();
			showToast({
				text: t("space.created", { name: made.name }),
				action: {
					label: t("space.openCreated"),
					run: () => navigate(`/space/${made.id}`),
					leaves: true,
				},
			});
			return;
		}
		if (
			settle(draft, () => {
				onClose();
				closeOnCompact();
				navigate(`/space/${made.id}`);
			})
		)
			return;
		setSaved(draft);
		setCreated(made);
	};
	return (
		<Dialog
			open
			unsaved={dirty || busy}
			onClose={() => void leave()}
			title={space ? t("space.edit") : t("space.new")}
			footer={
				<>
					<Button onClick={() => void leave()}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={busy}
						disabled={(unavailable && !created) || !name.trim()}
						onClick={() => void submit().catch(() => undefined)}
					>
						{target ? t("common.save") : t("common.create")}
					</Button>
				</>
			}
		>
			<form
				className="flex flex-col gap-3"
				onSubmit={(e) => {
					e.preventDefault();
					void submit().catch(() => undefined);
				}}
			>
				{unavailable && (
					<Callout tone="warn" title={t("coordinator.unavailableTitle")}>
						{coordinator.data?.reason}
					</Callout>
				)}
				<Field
					error={nameTaken && t("space.nameTaken")}
					label={t("space.name")}
					hint={t("space.nameHint")}
				>
					<TextInput
						autoFocus
						value={name}
						maxLength={80}
						aria-invalid={nameTaken || undefined}
						onChange={(e) => setName(e.target.value)}
					/>
				</Field>
				<BadgeIconPicker
					label={t("space.icon")}
					name={name}
					icon={icon || undefined}
					onChange={(v) => setIcon(v ?? "")}
				/>
				<Field label={t("space.goal")} hint={t("space.goalHint")}>
					<TextArea
						rows={3}
						className="font-sans"
						value={goal}
						onChange={(e) => setGoal(e.target.value)}
					/>
				</Field>
				<Field label={t("space.project")} hint={t("space.projectHint")}>
					<Select
						value={projectId}
						onChange={setProjectId}
						options={[
							{ value: "", label: t("sidebar.noProject") },
							...(projects.data?.projects ?? [])
								.filter((p) => !p.archivedAt || p.id === projectId)
								.map((p) => ({ value: p.id, label: p.name })),
						]}
					/>
				</Field>
				<LoadError query={projects} />
				{!nameTaken && <ErrorText error={error} />}
			</form>
		</Dialog>
	);
}
