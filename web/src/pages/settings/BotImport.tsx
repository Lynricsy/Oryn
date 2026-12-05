/**
 * 设置 → Bots → 导入（M47，`/settings/bots/import`）：从模板、Bot 包（`oryn.bot` v1 JSON）或别的助手导入 Bot。
 * 三步：
 * 1. 来源：模板卡片（名字、一句话介绍、技能 / 例程数）；粘贴或上传 `.oryn-bot.json`（先在本地查空、2 MiB 与 JSON 语法）；
 *    「从别的助手」给出按当前语言的导出提示词与复制，主人把旧助手回的 JSON 粘回「粘贴或上传」。`?from=templates` 直接打开模板。
 * 2. 预览（`POST bots/import/preview`）：每个 Bot 的去向（新建 / 已导入将合并 / 同名冲突：改名新建或跳过）、persona 与备忘全文、
 *    技能与例程逐项勾选并可展开全文（导入过的不可选）、记忆条数（默认不导；合并进主 Bot 时不可导）、需要重填的密钥与警告。
 *    全文预览是主要防线，顶部写明这些文字会进入 Bot 的提示词。
 * 3. 报告（`POST bots/import`）：新建 / 合并 / 跳过，技能写入与跳过、例程已建且暂停（到「自动化」手动启用）、记忆、
 *    密钥到「密钥」重填、警告，以及跳到新 Bot 的设置与主线。错误（409 `import_in_progress` 等）照全站的 `describeError` 显示。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router";
import {
	type BotImportPreview,
	type BotImportPreviewBot,
	type BotImportReport,
	type BotImportReportBot,
	type BotTemplate,
	useBotImportPrompt,
	useBotTemplates,
	useImportBots,
	usePreviewBotImport,
} from "../../api/bot-import-queries";
import { ApiError } from "../../api/client";
import { useBotName } from "../../components/assistant/bot-name";
import { DropArea } from "../../components/settings/DropArea";
import { Badge, Callout, type Tone } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Checkbox,
	describeError,
	ErrorText,
	Radio,
	Spinner,
	TextArea,
	tabClass,
} from "../../components/ui/primitives";
import { Group, GroupPanel } from "../../components/ui/workbench";
import {
	type BotChoice,
	buildSelection,
	initialChoices,
	MAX_PACKAGE_BYTES,
	memoryImportable,
	parsePackageText,
	willImport,
} from "../../lib/bot-import";
import { botPath, botSettingsPath } from "../../lib/bots";
import { copyToClipboard } from "../../lib/clipboard";
import { describeSchedule } from "../../lib/schedule";

type Source = "templates" | "json" | "assistant";
const SOURCES: readonly Source[] = ["templates", "json", "assistant"];

/** 行尾链接：外观同幽灵小按钮（同 BotsSettings）。 */
const LINK_BUTTON =
	"inline-flex h-7 select-none items-center justify-center gap-1 whitespace-nowrap rounded-[10px] px-2.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg";

/** 全文块：保留换行、原样显示（不渲染 Markdown：要让主人看到进入提示词的原文）。字体与字号由用处给出。 */
const FULLTEXT =
	"max-h-80 overflow-auto whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-fg leading-relaxed";
/** 自然语言（persona、备忘）用正文字体；Markdown 正文与指令用等宽。 */
const PROSE = `${FULLTEXT} font-sans text-[13px]`;
const CODE = `${FULLTEXT} font-mono text-xs`;

/** 小节标题。 */
function SectionTitle({
	children,
	aside,
}: {
	children: ReactNode;
	aside?: ReactNode;
}): ReactNode {
	return (
		<h4 className="flex items-center gap-2 font-semibold text-[12.5px] text-muted">
			<span>{children}</span>
			{aside && <span className="font-normal text-faint">{aside}</span>}
		</h4>
	);
}

/** Bot 的头像字形（包里只有单个字形，没有时用机器人图标）。 */
function Glyph({ icon }: { icon?: string }): ReactNode {
	return (
		<span
			aria-hidden
			className="grid h-9 w-9 shrink-0 place-items-center rounded-md bg-inset text-lg text-muted"
		>
			{icon || <Icon name="robot" size={18} />}
		</span>
	);
}

/** 预览请求的错误：包太大用导入页自己的说明，其余照全站惯例。 */
function previewError(err: unknown, t: TFunction) {
	if (!err) return null;
	if (err instanceof ApiError && err.code === "too_large")
		return t("botImport.errors.too_large");
	return describeError(err, t);
}

// ---------------------------------------------------------------- 来源

/** 模板卡片：名字、一句话介绍、技能 / 例程数；点「预览」走同一个预览流程。 */
function TemplateCards({
	busy,
	onPick,
}: {
	busy: boolean;
	onPick: (tpl: BotTemplate) => void;
}): ReactNode {
	const { t } = useTranslation();
	const q = useBotTemplates();
	if (q.isPending) return <Spinner />;
	if (q.isError) return <ErrorText error={q.error} />;
	return (
		<ul data-testid="bot-templates" className="grid gap-3 sm:grid-cols-2">
			{q.data.map((tpl) => {
				const b = tpl.package.bots[0];
				const skills = tpl.package.bots.reduce(
					(n, x) => n + (x.skills?.length ?? 0),
					0,
				);
				const routines = tpl.package.bots.reduce(
					(n, x) => n + (x.routines?.length ?? 0),
					0,
				);
				return (
					<li
						key={tpl.id}
						data-template={tpl.id}
						className="glass flex flex-col gap-3 rounded-lg px-4 py-3.5"
					>
						<div className="flex items-start gap-3">
							<Glyph icon={b?.avatarIcon} />
							<div className="flex min-w-0 flex-1 flex-col gap-0.5">
								<span className="font-[550] text-fg text-sm">{tpl.name}</span>
								<span className="text-[12.5px] text-muted leading-normal">
									{tpl.summary}
								</span>
							</div>
						</div>
						<div className="mt-auto flex items-center justify-between gap-2">
							<span className="text-faint text-xs">
								{t("botImport.templates.skills", { count: skills })}
								{" · "}
								{t("botImport.templates.routines", { count: routines })}
							</span>
							<Button
								size="sm"
								disabled={busy}
								aria-label={t("botImport.templates.useNamed", {
									name: tpl.name,
								})}
								onClick={() => onPick(tpl)}
							>
								{t("botImport.templates.use")}
							</Button>
						</div>
					</li>
				);
			})}
		</ul>
	);
}

/** 粘贴或上传：本地先查空、2 MiB 与 JSON 语法，再交给服务端预览。选中或拖入文件后直接预览。 */
function JsonSource({
	text,
	setText,
	busy,
	onPreview,
}: {
	text: string;
	setText: (v: string) => void;
	busy: boolean;
	onPreview: (pkg: unknown) => void;
}): ReactNode {
	const { t } = useTranslation();
	const fileRef = useRef<HTMLInputElement>(null);
	const [localError, setLocalError] = useState<string | null>(null);
	const submit = (value: string) => {
		const r = parsePackageText(value);
		if (!r.ok) {
			setLocalError(t(`botImport.errors.${r.reason}`));
			return;
		}
		setLocalError(null);
		onPreview(r.value);
	};
	const readFile = async (file: File) => {
		if (file.size > MAX_PACKAGE_BYTES) {
			setLocalError(t("botImport.errors.too_large"));
			return;
		}
		try {
			const v = await file.text();
			setText(v);
			submit(v);
		} catch {
			setLocalError(t("botImport.errors.read_failed"));
		}
	};
	return (
		<DropArea
			label={t("botImport.json.drop")}
			disabled={busy}
			className="glass flex flex-col gap-3 rounded-[22px] px-4 py-3.5"
			activeClassName="ring-2 ring-[var(--ring)]"
			onFiles={(files) => {
				const f = files[0]?.file;
				if (f) void readFile(f);
			}}
		>
			<TextArea
				rows={10}
				aria-label={t("botImport.json.label")}
				placeholder={t("botImport.json.placeholder")}
				spellCheck={false}
				value={text}
				onChange={(e) => {
					setText(e.target.value);
					setLocalError(null);
				}}
			/>
			{localError && (
				<p role="alert" className="flex items-start gap-1.5 text-err text-sm">
					<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
					<span>{localError}</span>
				</p>
			)}
			<div className="flex flex-wrap items-center gap-2">
				<Button
					size="sm"
					icon="upload"
					disabled={busy}
					onClick={() => fileRef.current?.click()}
				>
					{t("botImport.json.pick")}
				</Button>
				<span className="text-faint text-xs">
					{t("botImport.json.dropHint")}
				</span>
				<Button
					size="sm"
					variant="primary"
					className="ml-auto"
					disabled={busy || !text.trim()}
					onClick={() => submit(text)}
				>
					{busy && <Spinner size={12} />}
					{t("botImport.json.preview")}
				</Button>
			</div>
			<input
				ref={fileRef}
				type="file"
				hidden
				accept=".json,application/json"
				data-testid="bot-import-file"
				onChange={(e) => {
					const el = e.currentTarget;
					const f = el.files?.[0];
					el.value = "";
					if (f) void readFile(f);
				}}
			/>
		</DropArea>
	);
}

/** 从别的助手：按当前语言的导出提示词与复制；说明把它发给旧助手、把得到的 JSON 粘回来。 */
function AssistantSource({ onNext }: { onNext: () => void }): ReactNode {
	const { t, i18n } = useTranslation();
	const lang = i18n.language.startsWith("zh") ? "zh" : "en";
	const q = useBotImportPrompt(lang);
	const [copied, setCopied] = useState<"ok" | "fail" | null>(null);
	return (
		<GroupPanel>
			<ol className="flex list-decimal flex-col gap-1 pl-5 text-[13px] text-fg leading-relaxed">
				<li>{t("botImport.assistant.step1")}</li>
				<li>{t("botImport.assistant.step2")}</li>
				<li>{t("botImport.assistant.step3")}</li>
			</ol>
			{q.isPending ? (
				<Spinner />
			) : q.isError ? (
				<ErrorText error={q.error} />
			) : (
				<section
					aria-label={t("botImport.assistant.promptLabel")}
					className="contents"
				>
					<pre data-testid="bot-import-prompt" className={CODE}>
						{q.data.text}
					</pre>
				</section>
			)}
			<div className="flex flex-wrap items-center gap-2">
				<Button
					size="sm"
					icon={copied === "ok" ? "check" : "copy"}
					disabled={!q.data}
					onClick={() => {
						if (!q.data) return;
						void copyToClipboard(q.data.text).then((ok) =>
							setCopied(ok ? "ok" : "fail"),
						);
					}}
				>
					{copied === "ok"
						? t("botImport.assistant.copied")
						: t("botImport.assistant.copy")}
				</Button>
				{copied === "fail" && (
					<span role="alert" className="text-err text-xs">
						{t("botImport.assistant.copyFailed")}
					</span>
				)}
				<Button
					size="sm"
					variant="primary"
					className="ml-auto"
					onClick={onNext}
				>
					{t("botImport.assistant.next")}
					<Icon name="chevronRight" size={13} aria-hidden />
				</Button>
			</div>
		</GroupPanel>
	);
}

// ---------------------------------------------------------------- 预览

const STATUS_TONE: Record<BotImportPreviewBot["status"], Tone> = {
	new: "neutral",
	imported: "neutral",
	name_conflict: "warn",
};

/** 一项技能或例程：勾选、名字、说明与标签，可展开全文。 */
function ItemRow({
	name,
	meta,
	badges,
	body,
	checked,
	disabled,
	onChange,
}: {
	name: string;
	meta?: ReactNode;
	badges?: ReactNode;
	body: string;
	checked: boolean;
	disabled: boolean;
	onChange: (v: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<li className="flex flex-col gap-2 py-2">
			<div className="flex items-start gap-2.5">
				<Checkbox
					className="mt-0.5"
					aria-label={name}
					checked={checked}
					disabled={disabled}
					onChange={(e) => onChange(e.target.checked)}
				/>
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					<div className="flex min-w-0 flex-wrap items-center gap-1.5">
						<span className="break-all font-mono text-[13px] text-fg">
							{name}
						</span>
						{badges}
					</div>
					{meta && (
						<div className="text-muted text-xs leading-normal">{meta}</div>
					)}
				</div>
				<Button
					size="sm"
					variant="ghost"
					aria-expanded={open}
					aria-label={
						open
							? t("botImport.preview.collapseNamed", { name })
							: t("botImport.preview.expandNamed", { name })
					}
					onClick={() => setOpen((v) => !v)}
				>
					{open
						? t("botImport.preview.collapse")
						: t("botImport.preview.expand")}
				</Button>
			</div>
			{open && <pre className={`${CODE} ml-[26px]`}>{body}</pre>}
		</li>
	);
}

/** 预览里的一个 Bot。 */
function BotPreviewCard({
	bot,
	choice,
	onChange,
}: {
	bot: BotImportPreviewBot;
	choice: BotChoice;
	onChange: (next: BotChoice) => void;
}): ReactNode {
	const { t } = useTranslation();
	const existing = useBotName(
		bot.existingBotId ?? "",
		Boolean(bot.existingBotId),
	);
	const set = <K extends keyof BotChoice>(k: K, v: BotChoice[K]) =>
		onChange({ ...choice, [k]: v });
	const toggleKey = (k: "skills" | "routines", key: string, on: boolean) =>
		set(k, on ? [...choice[k], key] : choice[k].filter((x) => x !== key));
	const skipped = bot.status === "name_conflict" && choice.conflict === "skip";
	const active = choice.include && !skipped;
	const memoryOk = memoryImportable(bot);
	return (
		<section
			data-preview-bot={bot.key}
			aria-label={bot.name}
			className="glass flex flex-col gap-4 rounded-[22px] px-4 py-3.5"
		>
			<header className="flex items-start gap-3">
				<Checkbox
					className="mt-2.5"
					aria-label={t("botImport.preview.include", { name: bot.name })}
					checked={choice.include}
					onChange={(e) => set("include", e.target.checked)}
				/>
				<Glyph icon={bot.avatarIcon} />
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					<span className="font-[550] text-fg text-sm">{bot.name}</span>
					{bot.title && (
						<span className="text-[12.5px] text-muted leading-normal">
							{bot.title}
						</span>
					)}
				</div>
				<Badge tone={STATUS_TONE[bot.status]}>
					{t(`botImport.status.${bot.status}`, { name: existing })}
				</Badge>
			</header>
			{choice.include && bot.status === "name_conflict" && (
				<div
					role="radiogroup"
					aria-label={t("botImport.preview.conflictTitle", { name: existing })}
					className="flex flex-col gap-2 rounded-md bg-warn/10 px-3 py-2.5 text-[13px]"
				>
					<span className="font-medium text-warn-ink">
						{t("botImport.preview.conflictTitle", { name: existing })}
					</span>
					{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input） */}
					<label className="flex cursor-pointer items-start gap-2">
						<Radio
							className="mt-0.5"
							name={`conflict-${bot.key}`}
							checked={choice.conflict === "rename"}
							onChange={() => set("conflict", "rename")}
						/>
						<span>
							{t("botImport.preview.conflictRename")}
							<span className="block text-muted text-xs">
								{t("botImport.preview.conflictRenameHint", { name: bot.name })}
							</span>
						</span>
					</label>
					{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input） */}
					<label className="flex cursor-pointer items-start gap-2">
						<Radio
							className="mt-0.5"
							name={`conflict-${bot.key}`}
							checked={choice.conflict === "skip"}
							onChange={() => set("conflict", "skip")}
						/>
						<span>{t("botImport.preview.conflictSkip")}</span>
					</label>
				</div>
			)}
			{active && (
				<>
					{bot.status === "imported" && (
						<p className="text-[13px] text-muted leading-normal">
							{t("botImport.preview.mergeHint")}
						</p>
					)}
					{bot.warnings.length > 0 && (
						<Callout tone="warn" title={t("botImport.preview.warnings")}>
							<ul className="list-disc pl-4">
								{bot.warnings.map((w) => (
									<li key={w}>{w}</li>
								))}
							</ul>
						</Callout>
					)}
					<div className="flex flex-col gap-1.5">
						<SectionTitle>{t("botImport.preview.persona")}</SectionTitle>
						<pre data-testid="preview-persona" className={PROSE}>
							{bot.persona || t("botImport.preview.empty")}
						</pre>
					</div>
					{bot.notes && (
						<div className="flex flex-col gap-1.5">
							<SectionTitle>{t("botImport.preview.notes")}</SectionTitle>
							<pre className={PROSE}>{bot.notes}</pre>
						</div>
					)}
					{bot.skills.length > 0 && (
						<div className="flex flex-col">
							<SectionTitle
								aside={t("botImport.preview.picked", {
									n: choice.skills.length,
									total: bot.skills.length,
								})}
							>
								{t("botImport.preview.skills")}
							</SectionTitle>
							<ul className="divide-y divide-border">
								{bot.skills.map((s) => (
									<ItemRow
										key={s.key}
										name={s.name}
										meta={s.description}
										badges={
											s.imported && (
												<Badge>{t("botImport.preview.imported")}</Badge>
											)
										}
										body={s.content}
										checked={!s.imported && choice.skills.includes(s.key)}
										disabled={s.imported}
										onChange={(on) => toggleKey("skills", s.key, on)}
									/>
								))}
							</ul>
						</div>
					)}
					{bot.routines.length > 0 && (
						<div className="flex flex-col">
							<SectionTitle
								aside={t("botImport.preview.picked", {
									n: choice.routines.length,
									total: bot.routines.length,
								})}
							>
								{t("botImport.preview.routines")}
							</SectionTitle>
							<ul className="divide-y divide-border">
								{bot.routines.map((r) => (
									<ItemRow
										key={r.key}
										name={r.name}
										meta={
											<>
												{describeSchedule(r, t)}
												{r.description && (
													<span className="block">{r.description}</span>
												)}
											</>
										}
										badges={
											r.imported ? (
												<Badge>{t("botImport.preview.imported")}</Badge>
											) : (
												<Badge icon="pause">
													{t("botImport.preview.paused")}
												</Badge>
											)
										}
										body={r.prompt}
										checked={!r.imported && choice.routines.includes(r.key)}
										disabled={r.imported}
										onChange={(on) => toggleKey("routines", r.key, on)}
									/>
								))}
							</ul>
						</div>
					)}
					{bot.memoryCount > 0 && (
						// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input）
						<label
							className={`flex items-start gap-2.5 text-[13px] ${memoryOk ? "cursor-pointer" : ""}`}
						>
							<Checkbox
								className="mt-0.5"
								checked={memoryOk && choice.memory}
								disabled={!memoryOk}
								onChange={(e) => set("memory", e.target.checked)}
							/>
							<span>
								{t("botImport.preview.memory", { count: bot.memoryCount })}
								<span className="block text-muted text-xs">
									{memoryOk
										? t("botImport.preview.memoryHint")
										: t("botImport.preview.memoryPrimary")}
								</span>
							</span>
						</label>
					)}
					{bot.secrets.length > 0 && (
						<div className="flex flex-col gap-1.5">
							<SectionTitle>{t("botImport.preview.secrets")}</SectionTitle>
							<ul className="flex flex-col gap-1 text-[13px]">
								{bot.secrets.map((s) => (
									<li
										key={s.name}
										className="flex flex-wrap items-baseline gap-x-2"
									>
										<Icon
											name="key"
											size={12}
											aria-hidden
											className="text-muted"
										/>
										<span className="font-mono text-fg">{s.name}</span>
										{s.description && (
											<span className="text-muted text-xs">
												{s.description}
											</span>
										)}
									</li>
								))}
							</ul>
							<p className="text-faint text-xs">
								{t("botImport.preview.secretsHint")}
							</p>
						</div>
					)}
				</>
			)}
		</section>
	);
}

function PreviewStep({
	pkg,
	preview,
	onBack,
	onDone,
}: {
	pkg: unknown;
	preview: BotImportPreview;
	onBack: () => void;
	onDone: (report: BotImportReport) => void;
}): ReactNode {
	const { t } = useTranslation();
	const run = useImportBots();
	const [choices, setChoices] = useState(() => initialChoices(preview));
	const count = preview.bots.filter((b) =>
		willImport(b, choices[b.key]),
	).length;
	const src = preview.source;
	return (
		<div data-testid="bot-import-preview" className="flex flex-col gap-5">
			<Callout
				tone="warn"
				icon="alert"
				title={t("botImport.preview.injectionTitle")}
			>
				{t("botImport.preview.injectionBody")}
			</Callout>
			{(src?.product || src?.exportedAt) && (
				<p className="px-1.5 text-muted text-xs">
					{[
						src.product &&
							t("botImport.preview.source", { product: src.product }),
						src.exportedAt &&
							t("botImport.preview.exportedAt", { when: src.exportedAt }),
					]
						.filter(Boolean)
						.join(" · ")}
				</p>
			)}
			{preview.warnings.length > 0 && (
				<Callout tone="warn" title={t("botImport.preview.packageWarnings")}>
					<ul className="list-disc pl-4">
						{preview.warnings.map((w) => (
							<li key={w}>{w}</li>
						))}
					</ul>
				</Callout>
			)}
			<Group
				title={t("botImport.preview.bots", { count: preview.bots.length })}
			>
				<div className="flex flex-col gap-3">
					{preview.bots.map((b) => {
						const c = choices[b.key];
						return (
							c && (
								<BotPreviewCard
									key={b.key}
									bot={b}
									choice={c}
									onChange={(next) =>
										setChoices((cur) => ({ ...cur, [b.key]: next }))
									}
								/>
							)
						);
					})}
				</div>
			</Group>
			<ErrorText error={run.error} />
			<div className="flex flex-wrap items-center justify-end gap-2">
				<Button variant="ghost" disabled={run.isPending} onClick={onBack}>
					{t("botImport.preview.back")}
				</Button>
				<Button
					variant="primary"
					disabled={count === 0 || run.isPending}
					onClick={() =>
						run.mutate(
							{ package: pkg, selection: buildSelection(preview, choices) },
							{ onSuccess: onDone },
						)
					}
				>
					{run.isPending && <Spinner size={12} />}
					{count === 0
						? t("botImport.preview.submitNone")
						: t("botImport.preview.submit", { count })}
				</Button>
			</div>
		</div>
	);
}

// ---------------------------------------------------------------- 报告

const OUTCOME_TONE: Record<BotImportReportBot["outcome"], Tone> = {
	created: "ok",
	merged: "neutral",
	skipped: "neutral",
};

/** 报告里的一行：标签 + 内容。 */
function ReportLine({
	label,
	children,
}: {
	label: string;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-col gap-0.5 text-[13px] sm:flex-row sm:gap-3">
			<span className="w-20 shrink-0 text-muted">{label}</span>
			<div className="min-w-0 flex-1 text-fg leading-normal">{children}</div>
		</div>
	);
}

function SkippedList({
	items,
}: {
	items: BotImportReportBot["skillsSkipped"];
}) {
	const { t } = useTranslation();
	if (items.length === 0) return null;
	return (
		<ul className="mt-0.5 text-muted text-xs">
			{items.map((s) => (
				<li key={s.name}>
					{t("botImport.report.skippedItem", {
						name: s.name,
						reason: s.reason,
					})}
				</li>
			))}
		</ul>
	);
}

function ReportCard({ bot }: { bot: BotImportReportBot }): ReactNode {
	const { t } = useTranslation();
	const done = bot.outcome !== "skipped";
	return (
		<section
			data-report-bot={bot.key}
			aria-label={bot.name}
			className="glass flex flex-col gap-3 rounded-[22px] px-4 py-3.5"
		>
			<header className="flex items-center gap-2">
				<span className="min-w-0 flex-1 truncate font-[550] text-fg text-sm">
					{bot.name}
				</span>
				<Badge tone={OUTCOME_TONE[bot.outcome]}>
					{t(`botImport.report.outcome.${bot.outcome}`)}
				</Badge>
			</header>
			{done && (
				<>
					<ReportLine label={t("botImport.report.skills")}>
						{bot.skillsWritten.length > 0
							? t("botImport.report.skillsWritten", {
									count: bot.skillsWritten.length,
									names: bot.skillsWritten.join("、"),
								})
							: t("botImport.report.none")}
						<SkippedList items={bot.skillsSkipped} />
					</ReportLine>
					<ReportLine label={t("botImport.report.routines")}>
						{bot.routinesCreated.length > 0 ? (
							<>
								{t("botImport.report.routinesCreated", {
									count: bot.routinesCreated.length,
									names: bot.routinesCreated.map((r) => r.name).join("、"),
								})}{" "}
								<Link
									to="/settings/automations"
									className="text-accent-ink underline-offset-2 hover:underline"
								>
									{t("botImport.report.enableRoutines")}
								</Link>
							</>
						) : (
							t("botImport.report.none")
						)}
						<SkippedList items={bot.routinesSkipped} />
					</ReportLine>
					{(bot.memoryWritten > 0 || bot.memoryNote) && (
						<ReportLine label={t("botImport.report.memory")}>
							{bot.memoryWritten > 0 &&
								t("botImport.report.memoryWritten", {
									count: bot.memoryWritten,
								})}
							{bot.memoryNote && (
								<span className="block text-warn-ink">{bot.memoryNote}</span>
							)}
						</ReportLine>
					)}
				</>
			)}
			{done && bot.secrets.length > 0 && (
				<ReportLine label={t("botImport.report.secrets")}>
					<span className="font-mono">
						{bot.secrets.map((s) => s.name).join("、")}
					</span>{" "}
					<Link
						to="/settings/secrets"
						className="text-accent-ink underline-offset-2 hover:underline"
					>
						{t("botImport.report.fillSecrets")}
					</Link>
				</ReportLine>
			)}
			{bot.warnings.length > 0 && (
				<ul className="list-disc pl-4 text-muted text-xs leading-normal">
					{bot.warnings.map((w) => (
						<li key={w}>{w}</li>
					))}
				</ul>
			)}
			{bot.botId && (
				<div className="flex flex-wrap justify-end gap-1">
					<Link to={botSettingsPath(bot.botId)} className={LINK_BUTTON}>
						<Icon name="settings" size={13} aria-hidden />
						{t("botImport.report.openSettings")}
					</Link>
					<Link to={botPath(bot.botId)} className={LINK_BUTTON}>
						<Icon name="chats" size={13} aria-hidden />
						{t("botImport.report.openMain")}
					</Link>
				</div>
			)}
		</section>
	);
}

function ReportStep({
	report,
	onAgain,
}: {
	report: BotImportReport;
	onAgain: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const n = (o: BotImportReportBot["outcome"]) =>
		report.bots.filter((b) => b.outcome === o).length;
	return (
		<div data-testid="bot-import-report" className="flex flex-col gap-5">
			<Callout tone="ok" role="status">
				{t("botImport.report.summary", {
					created: n("created"),
					merged: n("merged"),
					skipped: n("skipped"),
				})}
			</Callout>
			{report.warnings.length > 0 && (
				<Callout tone="warn" title={t("botImport.preview.packageWarnings")}>
					<ul className="list-disc pl-4">
						{report.warnings.map((w) => (
							<li key={w}>{w}</li>
						))}
					</ul>
				</Callout>
			)}
			<div className="flex flex-col gap-3">
				{report.bots.map((b) => (
					<ReportCard key={b.key} bot={b} />
				))}
			</div>
			<div className="flex flex-wrap items-center justify-end gap-2">
				<Button variant="ghost" onClick={onAgain}>
					{t("botImport.report.again")}
				</Button>
				<Button variant="primary" onClick={() => navigate("/settings/bots")}>
					{t("botImport.report.done")}
				</Button>
			</div>
		</div>
	);
}

// ---------------------------------------------------------------- 页面

type Stage =
	| { step: "source" }
	| { step: "preview"; pkg: unknown; preview: BotImportPreview }
	| { step: "report"; report: BotImportReport };

/** `/settings/bots/import`。 */
export function BotImportPage(): ReactNode {
	const { t } = useTranslation();
	const [params] = useSearchParams();
	const [source, setSource] = useState<Source>(
		params.get("from") === "templates" ? "templates" : "json",
	);
	const [text, setText] = useState("");
	const [stage, setStage] = useState<Stage>({ step: "source" });
	const preview = usePreviewBotImport();
	const runPreview = (pkg: unknown) =>
		preview.mutate(pkg, {
			onSuccess: (p) => setStage({ step: "preview", pkg, preview: p }),
		});
	const err = previewError(preview.error, t);
	return (
		<>
			<div className="flex flex-col gap-3">
				<Link
					to="/settings/bots"
					className="inline-flex w-fit items-center gap-1 text-muted text-sm hover:text-fg"
				>
					<Icon name="back" size={14} aria-hidden />
					{t("bots.backToList")}
				</Link>
				<div className="flex flex-col gap-0.5">
					<h2 className="font-semibold text-base text-fg">
						{t(`botImport.title.${stage.step}`)}
					</h2>
					{stage.step === "source" && (
						<p className="text-muted text-sm">{t("botImport.subtitle")}</p>
					)}
				</div>
			</div>
			{stage.step === "source" && (
				<Group
					title={t("botImport.source.label")}
					action={
						<div
							role="radiogroup"
							aria-label={t("botImport.source.label")}
							className="flex gap-1 rounded-full bg-inset p-0.5"
						>
							{SOURCES.map((s) => (
								// biome-ignore lint/a11y/useSemanticElements: 分段按钮（WAI-ARIA radio），原生 radio 画不出这种外观
								<button
									key={s}
									type="button"
									role="radio"
									aria-checked={source === s}
									className={`${tabClass(source === s)} ${source === s ? "bg-panel shadow-xs" : ""}`}
									onClick={() => {
										setSource(s);
										preview.reset();
									}}
								>
									{t(`botImport.source.${s}`)}
								</button>
							))}
						</div>
					}
				>
					{source === "templates" && (
						<>
							<p className="px-1.5 text-muted text-xs">
								{t("botImport.templates.hint")}
							</p>
							<TemplateCards
								busy={preview.isPending}
								onPick={(tpl) => runPreview(tpl.package)}
							/>
						</>
					)}
					{source === "json" && (
						<JsonSource
							text={text}
							setText={setText}
							busy={preview.isPending}
							onPreview={runPreview}
						/>
					)}
					{source === "assistant" && (
						<AssistantSource onNext={() => setSource("json")} />
					)}
					{err && (
						<p
							role="alert"
							className="flex items-start gap-1.5 text-err text-sm"
						>
							<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
							<span>{err}</span>
						</p>
					)}
				</Group>
			)}
			{stage.step === "preview" && (
				<PreviewStep
					pkg={stage.pkg}
					preview={stage.preview}
					onBack={() => setStage({ step: "source" })}
					onDone={(report) => setStage({ step: "report", report })}
				/>
			)}
			{stage.step === "report" && (
				<ReportStep
					report={stage.report}
					onAgain={() => {
						preview.reset();
						setStage({ step: "source" });
					}}
				/>
			)}
		</>
	);
}
