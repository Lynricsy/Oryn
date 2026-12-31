/**
 * 换走时找不到的旧环境（`Orb.kept`）：里面可能还有唯一的数据，一直保留到主人删除。这里让主人看得到它们占多大、为什么留着，
 * 能重新查找、查看文件与删除。找到之后线程仍在新环境里，旧环境只用来取文件。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Orb } from "../../api/client";
import { orbFileSource } from "../../lib/file-source";
import { formatDateTime, formatMemoryMB } from "../../lib/format";
import { deleteOrb, resumeOrb } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { FileBrowser } from "../files/FileBrowser";
import { Icon } from "../ui/icons";
import { Button, Dialog, ErrorText } from "../ui/primitives";
import { MissingReason } from "./EnvBanner";
import { InfoRow, InfoTag, useInfoLayer } from "./info-parts";
import { confirmDeleteKept, useKeptOrbs } from "./kept-orbs";

/** 信息栏里紧跟机器的一行：输入框上方的横幅能关掉，这一行一直在，直到旧环境删完。没有旧环境时不占位。 */
export function KeptOrbsRow({ threadId }: { threadId: string }): ReactNode {
	const orbs = useKeptOrbs(threadId);
	return orbs.length > 0 && <KeptRow orbs={orbs} />;
}

function KeptRow({ orbs }: { orbs: readonly Orb[] }) {
	const { t } = useTranslation();
	const { expanded, onToggle } = useInfoLayer("kept-orbs");
	const looking = orbs.some(isLooking);
	const found = orbs.some((o) => !o.missing && !isLooking(o));
	return (
		<InfoRow
			icon="archive"
			title={t("keptOrb.badge")}
			testId="info-kept-orbs"
			expanded={expanded}
			onToggle={onToggle}
			status={
				<InfoTag tone={found ? "ok" : "neutral"}>
					{t(
						found
							? "keptOrb.found"
							: looking
								? "keptOrb.looking"
								: "keptOrb.away",
					)}
				</InfoTag>
			}
		>
			{orbs.map((o) => (
				<KeptOrb key={o.id} orb={o} />
			))}
		</InfoRow>
	);
}

const isLooking = (orb: Orb) =>
	orb.state === "waking" || orb.state === "connecting";

function KeptOrb({ orb }: { orb: Orb }) {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const looking = isLooking(orb);
	const run = async (fn: () => Promise<void>) => {
		setBusy(true);
		setError(null);
		try {
			await fn();
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};
	return (
		<section
			data-testid="kept-orb"
			className="not-first:mt-4 not-first:border-border not-first:border-t not-first:pt-4 text-sm"
		>
			<h3 className="m-0 font-semibold">
				{looking
					? t("keptOrb.looking")
					: t(orb.missing ? "keptOrb.missing" : "keptOrb.found")}
			</h3>
			<div
				className="mt-1 text-muted text-xs leading-[1.125rem]"
				title={formatDateTime(orb.kept?.since ?? 0)}
			>
				{orb.missing && <MissingReason missing={orb.missing} />}
				<p className="mt-0.5">
					{t("keptOrb.hint")}
					{orb.kept?.diskUsedMB !== undefined &&
						` ${t("keptOrb.size", { size: formatMemoryMB(orb.kept.diskUsedMB) })}`}
				</p>
			</div>
			<div className="mt-3 flex flex-wrap items-center gap-1.5">
				{orb.missing || looking ? (
					<Button
						size="sm"
						busy={busy || looking}
						onClick={() => void run(() => resumeOrb(orb.id))}
					>
						{t("keptOrb.lookAgain")}
					</Button>
				) : (
					<Button
						size="sm"
						onClick={() =>
							uiStore.getState().open({ kind: "keptOrbFiles", orbId: orb.id })
						}
					>
						{t("keptOrb.files")}
					</Button>
				)}
			</div>
			<ErrorText error={error} />
			{/* 会连文件一起删掉：不和普通按钮排在一起 */}
			<button
				type="button"
				disabled={busy}
				onClick={async () => {
					if (await confirmDeleteKept(orb, t))
						await run(() => deleteOrb(orb.id));
				}}
				className="mt-4 flex min-h-11 w-full items-center gap-2.5 rounded-lg bg-raised px-3 text-left font-medium text-err transition-colors duration-150 hover:bg-err/8 active:bg-err/12 disabled:opacity-50"
			>
				<Icon name="trash" size={16} aria-hidden />
				{t("keptOrb.delete")}
			</button>
		</section>
	);
}

/** 查看、下载旧环境里的文件（线程已不在它上面，请求不带线程）。停着时用只读的停机预览，不启动它。 */
export function KeptOrbFilesDialog({
	orbId,
	onClose,
}: {
	orbId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const offline = useIndex((s) => s.orbs[orbId]?.state === "stopped");
	const sources = useMemo(
		() => [orbFileSource(orbId, undefined, { offline })],
		[orbId, offline],
	);
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("keptOrb.filesTitle")}
			footer={<Button onClick={onClose}>{t("common.close")}</Button>}
		>
			<div className="h-[60vh] min-h-0">
				<FileBrowser sources={sources} storageKey={`kept.${orbId}`} />
			</div>
		</Dialog>
	);
}
