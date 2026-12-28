/**
 * 分享进来的落点选择页（M52 计划 2.2）：读 `shareIntakeStore.pending`（壳的新形状分享，或 S4 的 PWA 分享）。
 * - 顶部是分享内容的摘要：附言（iOS 扩展）、文字的前几行、文件名与大小、壳拒收的文件。
 * - 「新线程」固定第一项（可选项目），其后是 `GET intake/targets` 的落点（服务端已排好序）。
 * - 带 `target`（Android 直达、iOS 建议行）且该线程仍在列表里时不出选择页，直接进该线程。
 * 选定后：按落点的池导入文件 → 预填（新线程交给首屏输入框；已有对话进它的输入区）→ 跳过去 → `discard()`（壳删暂存）。
 * 扩展投递过、没等到结果的（`maybeSentAt`）：有落点线程的先用分享 id 核对，已经收到就不再预填；核对不出结果或是新线程的，
 * 预填时说明可能已经收到、重发可能会执行两遍。
 * 没传上去的文件逐个列在错误提示里，其余照常预填；取消同样 `discard()`。导入本身失败（壳报错、网络）时留在选择页，可重选或取消。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ensureBotMain } from "../../api/bot-queries";
import { type IntakeTarget, useIntakeTargets } from "../../api/intake-queries";
import { botPath, PRIMARY_BOT_ID } from "../../lib/bots";
import { formatBytes } from "../../lib/format";
import type { IntakeImport, IntakeSource } from "../../lib/intake";
import { intentGeneration, useIntentNavigation } from "../../lib/intent";
import { realtime } from "../../realtime/socket";
import {
	enqueueComposerRestore,
	insertIntoComposer,
} from "../../state/composer-drafts";
import { shareIntakeStore, useShareIntake } from "../../state/share-intake";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { TitleGlyph } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { Button, Dialog, ErrorText, Select, Spinner } from "../ui/primitives";
import { EmptyLine, LoadError } from "../ui/QueryState";

type Choice = { kind: "new"; projectId: string } | IntakeTarget;

const NO_FILES: IntakeImport = { attachments: [], files: [], failed: [] };

/** 预填进输入框的正文：附言（iOS 扩展里写下的话）在前，分享的文字或网址另起一段在后。 */
function intakeText(source: IntakeSource): string {
	return [source.note, source.text].filter(Boolean).join("\n\n");
}

/** 落点的站内地址：全局助手主线是 `/assistant/<线程>`，专职 Bot 的主线是它的落地页。 */
function targetPath(target: IntakeTarget, threadId: string): string {
	switch (target.kind) {
		case "thread":
			return `/t/${encodeURIComponent(threadId)}`;
		case "space":
			return `/space/${encodeURIComponent(target.spaceId ?? "")}`;
		case "bot":
			if (target.botId && target.botId !== PRIMARY_BOT_ID)
				return botPath(target.botId);
	}
	return `/assistant/${encodeURIComponent(threadId)}`;
}

export function IntakePicker(): ReactNode {
	const pending = useShareIntake((s) => s.pending);
	// 换了一次分享就整个重来（直达判定、忙碌态都属于那一次）
	return pending ? <Picker key={pending.id} source={pending} /> : null;
}

function Picker({ source }: { source: IntakeSource }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const open = useIntentNavigation();
	const receivedAt = useRef(intentGeneration());
	const targets = useIntakeTargets(true);
	const [projectId, setProjectId] = useState("");
	/** 导入中：null = 空闲；数字 = 进度（0–1，拿不到进度时为 -1） */
	const [progress, setProgress] = useState<number | null>(null);
	const [error, setError] = useState<unknown>(null);
	/** 直达失败或不适用后改由主人挑选 */
	const [manual, setManual] = useState(false);
	const started = useRef(false);
	const wanted = source.target?.threadId;
	/** 扩展投递过的这份：核对中 / 已经收到 / 说不准；null = 没投递过，或确定没收到 */
	const [sent, setSent] = useState<"checking" | "received" | "unsure" | null>(
		source.maybeSentAt ? (wanted ? "checking" : "unsure") : null,
	);
	useEffect(() => {
		if (!source.maybeSentAt || !wanted) return;
		let live = true;
		realtime.wasReceived(wanted, source.id, source.maybeSentAt).then(
			(yes) => live && setSent(yes ? "received" : null),
			() => live && setSent("unsure"),
		);
		return () => {
			live = false;
		};
	}, [source, wanted]);

	/** 这次分享仍是当前的那一次（没被更新的分享顶替）。 */
	const current = () => shareIntakeStore.getState().pending === source;

	const finish = () => {
		if (current()) shareIntakeStore.getState().clear();
		source.discard();
	};

	const deliver = async (choice: Choice) => {
		if (progress !== null) return;
		const generation =
			choice === direct ? receivedAt.current : intentGeneration();
		setError(null);
		setProgress(-1);
		try {
			const pool = choice.kind === "new" ? "attachments" : choice.pool;
			// 主线还没有的全局助手 / Bot 先建出主线，再上传（建不出就什么也不传）
			const threadId =
				choice.kind === "new"
					? null
					: (choice.threadId ??
						(await ensureBotMain(choice.botId ?? PRIMARY_BOT_ID)).id);
			const got =
				source.files.length > 0
					? await source.import(pool, (p) => setProgress(p))
					: NO_FILES;
			if (!current()) return;
			const text = intakeText(source);
			if (choice.kind === "new") {
				uiStore.getState().seedHome({
					text,
					projectId: choice.projectId || null,
					attachments: got.attachments,
				});
				if (generation === intentGeneration()) navigate("/");
			} else if (threadId) {
				if (text) insertIntoComposer(threadId, text, { own: true });
				const items = [
					...got.attachments.map((a) => ({
						name: a.name,
						size: a.size,
						attachment: a,
					})),
					...got.files.map((f) => ({
						name: f.name,
						size: f.size,
						libraryFile: f,
					})),
				];
				if (items.length > 0)
					enqueueComposerRestore(threadId, {
						kind: "add",
						tag: `share:${source.id}`,
						items,
						shared: true,
					});
				if (generation === intentGeneration())
					open(targetPath(choice, threadId));
			}
			if (got.failed.length > 0)
				showToast({
					tone: "err",
					text: t("intake.importFailed", {
						count: got.failed.length,
						names: got.failed
							.map((f) =>
								t("intake.rejectedItem", {
									name: f.name,
									reason: reasonText(f.reason),
								}),
							)
							.join(t("intake.separator")),
					}),
				});
			// 直达时没有出过选择页，在这里说明
			if (sent === "unsure" && choice === direct)
				showToast({ text: t("intake.maybeSent") });
			finish();
		} catch (e) {
			setProgress(null);
			setError(e);
			setManual(true);
		}
	};

	const reasonText = (reason: string): string => {
		switch (reason) {
			case "too_large":
				return t("intake.reason.tooLarge");
			case "too_many":
				return t("intake.reason.tooMany");
			case "upload_failed":
				return t("intake.reason.uploadFailed");
		}
		return reason || t("intake.reason.uploadFailed");
	};

	const direct =
		wanted && !manual
			? targets.data?.targets.find((x) => x.threadId === wanted)
			: undefined;
	useEffect(() => {
		if (started.current || sent === "checking") return;
		if (sent === "received") {
			if (targets.isPending) return;
			started.current = true;
			showToast({ text: t("intake.alreadySent") });
			if (direct && wanted && receivedAt.current === intentGeneration())
				open(targetPath(direct, wanted));
			finish();
			return;
		}
		if (!direct) return;
		started.current = true;
		void deliver(direct);
	});

	if (sent === "checking" || sent === "received") return null;
	// 直达：等落点列表确认那个线程还在；在就直接进去，不出选择页
	if (wanted && !manual && (targets.isPending || direct)) return null;

	const busy = progress !== null;
	const projects = targets.data?.projects ?? [];
	const lines = intakeText(source).split("\n");
	const preview = lines.slice(0, 4).join("\n");
	return (
		<Dialog
			open
			onClose={busy ? undefined : finish}
			title={t("intake.title")}
			bodyTestId="intake-picker"
			footer={
				<Button disabled={busy} onClick={finish}>
					{t("common.cancel")}
				</Button>
			}
		>
			<div className="flex flex-col gap-4">
				{sent === "unsure" && (
					<p className="text-sm text-warn-ink">{t("intake.maybeSent")}</p>
				)}
				<section
					aria-label={t("intake.summary")}
					className="flex flex-col gap-1.5 rounded-xl bg-inset p-3 text-sm"
				>
					{preview && (
						<p
							data-testid="intake-text"
							className="whitespace-pre-wrap break-words text-fg"
						>
							{preview}
							{lines.length > 4 && "…"}
						</p>
					)}
					{source.files.length > 0 && (
						<ul className="flex flex-col gap-0.5">
							{source.files.map((f, i) => (
								<li
									// biome-ignore lint/suspicious/noArrayIndexKey: 同名文件可能重复
									key={i}
									className="flex items-center gap-1.5 text-muted"
								>
									<Icon name="file" size={13} aria-hidden />
									<span className="min-w-0 truncate">{f.name}</span>
									<span className="shrink-0 text-faint text-xs">
										{formatBytes(f.size)}
									</span>
								</li>
							))}
						</ul>
					)}
					{source.rejected.length > 0 && (
						<ul
							aria-label={t("intake.rejected")}
							className="flex flex-col gap-0.5"
						>
							{source.rejected.map((f, i) => (
								<li
									// biome-ignore lint/suspicious/noArrayIndexKey: 同名文件可能重复
									key={i}
									className="flex items-center gap-1.5 text-err text-xs"
								>
									<Icon name="alert" size={12} aria-hidden />
									<span className="min-w-0 truncate">
										{t("intake.rejectedItem", {
											name: f.name,
											reason: reasonText(f.reason),
										})}
									</span>
								</li>
							))}
						</ul>
					)}
					{!preview && source.files.length === 0 && (
						<EmptyLine>{t("intake.empty")}</EmptyLine>
					)}
				</section>

				{busy && (
					<p
						role="status"
						className="flex items-center gap-2 text-muted text-sm"
					>
						<Spinner size={13} />
						{progress !== null && progress >= 0
							? t("intake.importingPercent", {
									percent: Math.round(progress * 100),
								})
							: t("intake.importing")}
					</p>
				)}
				<ErrorText error={error} />

				<ul className="flex flex-col gap-1">
					<li className="flex flex-col gap-1.5 rounded-xl p-1">
						<TargetRow
							icon={
								<span className="flex h-6 w-6 items-center justify-center rounded-md bg-accent-soft text-accent-ink">
									<Icon name="plus" size={14} />
								</span>
							}
							title={t("intake.newThread")}
							hint={t("intake.newThreadHint")}
							disabled={busy}
							onPick={() => void deliver({ kind: "new", projectId })}
						/>
						{projects.length > 0 && (
							<Select
								size="sm"
								aria-label={t("intake.project")}
								value={projectId}
								disabled={busy}
								options={[
									{ value: "", label: t("intake.noProject") },
									...projects.map((p) => ({ value: p.id, label: p.name })),
								]}
								onChange={setProjectId}
							/>
						)}
					</li>
					{targets.data?.targets.map((x) => (
						<li key={`${x.kind}:${x.threadId ?? x.botId ?? x.spaceId ?? ""}`}>
							<TargetRow
								icon={<TargetAvatar target={x} />}
								title={x.title}
								hint={t(`intake.kind.${x.kind}`)}
								disabled={busy}
								onPick={() => void deliver(x)}
							/>
						</li>
					))}
				</ul>
				{targets.isPending && (
					<p className="flex items-center gap-2 text-muted text-sm">
						<Spinner size={13} />
						{t("intake.loading")}
					</p>
				)}
				<LoadError query={targets} />
			</div>
		</Dialog>
	);
}

function TargetRow({
	icon,
	title,
	hint,
	disabled,
	onPick,
}: {
	icon: ReactNode;
	title: string;
	hint: string;
	disabled: boolean;
	onPick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			disabled={disabled}
			onClick={onPick}
			className="flex w-full items-center gap-2.5 rounded-xl px-2 py-1.5 text-left transition-colors hover:bg-hover disabled:opacity-50"
		>
			{icon}
			<span className="flex min-w-0 flex-1 flex-col">
				<span className="truncate text-fg text-sm">{title}</span>
				<span className="truncate text-faint text-xs">{hint}</span>
			</span>
		</button>
	);
}

function TargetAvatar({ target }: { target: IntakeTarget }): ReactNode {
	if (target.kind === "assistant") return <AssistantAvatar size={24} />;
	if (target.kind === "bot")
		return <AssistantAvatar size={24} botId={target.botId} />;
	if (target.avatar.icon)
		return <TitleGlyph icon={target.avatar.icon} size={24} />;
	return (
		<span className="flex h-6 w-6 items-center justify-center rounded-md bg-inset text-muted">
			<Icon name={target.kind === "space" ? "chats" : "message"} size={14} />
		</span>
	);
}
