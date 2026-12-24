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
import { Button, Dialog, ErrorText, Spinner } from "../ui/primitives";
import { MissingReason } from "./EnvBanner";
import { confirmDeleteKept, useKeptOrbs } from "./kept-orbs";

export function KeptOrbs({ threadId }: { threadId: string }): ReactNode {
	return useKeptOrbs(threadId).map((o) => <KeptOrb key={o.id} orb={o} />);
}

function KeptOrb({ orb }: { orb: Orb }) {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const looking = orb.state === "waking" || orb.state === "connecting";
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
			className="mt-3.5 border-line border-t pt-3 text-sm"
		>
			<div className="flex flex-wrap items-baseline gap-x-2">
				<span className="font-medium">{t("keptOrb.title")}</span>
				<span className="text-muted text-xs">
					{looking
						? t("keptOrb.looking")
						: t(orb.missing ? "keptOrb.missing" : "keptOrb.found")}
				</span>
			</div>
			<div
				className="mt-1 text-muted text-xs leading-[18px]"
				title={formatDateTime(orb.kept?.since ?? 0)}
			>
				{orb.missing && <MissingReason missing={orb.missing} />}
				<p className="mt-0.5">
					{t("keptOrb.hint")}
					{orb.kept?.diskUsedMB !== undefined &&
						` ${t("keptOrb.size", { size: formatMemoryMB(orb.kept.diskUsedMB) })}`}
				</p>
			</div>
			<div className="mt-1.5 flex flex-wrap items-center gap-1.5">
				{orb.missing || looking ? (
					<Button
						size="sm"
						disabled={busy}
						onClick={() => void run(() => resumeOrb(orb.id))}
					>
						{busy || looking ? <Spinner size={12} /> : null}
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
				<Button
					size="sm"
					variant="ghost"
					disabled={busy}
					onClick={async () => {
						if (await confirmDeleteKept(orb, t))
							await run(() => deleteOrb(orb.id));
					}}
				>
					{t("keptOrb.delete")}
				</Button>
				<ErrorText error={error} />
			</div>
		</section>
	);
}

/** 查看、下载旧环境里的文件。停着时用只读的停机预览，不启动它。 */
export function KeptOrbFilesDialog({
	threadId,
	orbId,
	onClose,
}: {
	threadId: string;
	orbId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const offline = useIndex((s) => s.orbs[orbId]?.state === "stopped");
	const sources = useMemo(
		() => [orbFileSource(orbId, threadId, { offline })],
		[orbId, threadId, offline],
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
