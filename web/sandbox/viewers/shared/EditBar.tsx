// 查看器共用的编辑浮条（底部：提示、放弃、保存为 v{n}）与保存状态浮条（顶部）。

import { type ReactNode, useEffect, useState } from "react";
import type { SaveStatus } from "./content";
import type { ViewerStrings } from "./strings";
import "./shared.css";

export function EditBar({
	hint,
	nextVersion,
	dirty,
	saving,
	strings,
	onDiscard,
	onSave,
}: {
	hint: string;
	/** 保存后的版本号（当前最新 + 1）。 */
	nextVersion: number;
	dirty: boolean;
	saving: boolean;
	strings: ViewerStrings;
	onDiscard(): void;
	onSave(): void;
}): ReactNode {
	return (
		<div className="oryn-editbar" role="toolbar" aria-label={hint}>
			<span className="oryn-editbar-hint">{hint}</span>
			<button
				type="button"
				className="oryn-btn"
				onClick={onDiscard}
				disabled={saving}
			>
				{strings.discard}
			</button>
			<button
				type="button"
				className="oryn-btn oryn-btn-primary"
				onClick={onSave}
				disabled={!dirty || saving}
			>
				{strings.saveAs(nextVersion)}
			</button>
		</div>
	);
}

/** 冲突提示出现之后过这么久才能确认：连点保存、按住回车落不到它上面。 */
export const CONFLICT_ARM_MS = 800;

/** 沙箱帧里没有剪贴板权限，借用户这次点击经选区复制。 */
function copyText(text: string): boolean {
	const area = document.createElement("textarea");
	area.value = text;
	area.style.cssText = "position:fixed;top:0;opacity:0";
	document.body.append(area);
	area.select();
	try {
		return document.execCommand("copy");
	} finally {
		area.remove();
	}
}

/**
 * 保存撞上了别人存的新版本，代替编辑浮条：草稿还在，由主人决定以谁的为准。用 `version` 作 key——又来了更新的版本就是新的一次询问。
 */
export function ConflictBar({
	version,
	text,
	strings,
	onDiscard,
	onConfirm,
}: {
	/** 别人存的那一版。 */
	version: number;
	/** 主人这一份的全文。 */
	text(): string;
	strings: ViewerStrings;
	onDiscard(): void;
	onConfirm(): void;
}): ReactNode {
	const [armed, setArmed] = useState(false);
	const [copied, setCopied] = useState<boolean | null>(null);
	useEffect(() => {
		const timer = setTimeout(() => setArmed(true), CONFLICT_ARM_MS);
		return () => clearTimeout(timer);
	}, []);
	return (
		<div className="oryn-editbar oryn-conflict" data-status="conflict">
			<p role="alert">{strings.conflict(version)}</p>
			<div className="oryn-conflict-actions">
				<button
					type="button"
					className="oryn-btn"
					onClick={() => setCopied(copyText(text()))}
				>
					{copied === null
						? strings.copyMine
						: copied
							? strings.copied
							: strings.copyFailed}
				</button>
				<button type="button" className="oryn-btn" onClick={onDiscard}>
					{strings.discardFor(version)}
				</button>
				<button
					type="button"
					className="oryn-btn oryn-btn-primary"
					disabled={!armed}
					onClick={onConfirm}
				>
					{strings.saveAnyway(version + 1)}
				</button>
			</div>
		</div>
	);
}

/** 「已保存」几秒后自己收起；其余状态留到用户关掉或下一次保存。 */
const SAVED_VISIBLE_MS = 4000;

export function SaveStatusBar({
	status,
	strings,
	onDismiss,
}: {
	status: SaveStatus;
	strings: ViewerStrings;
	onDismiss(): void;
}): ReactNode {
	useEffect(() => {
		if (status.kind !== "saved") return;
		const timer = setTimeout(onDismiss, SAVED_VISIBLE_MS);
		return () => clearTimeout(timer);
	}, [status, onDismiss]);

	if (status.kind === "idle" || status.kind === "conflict") return null;
	let text: string;
	switch (status.kind) {
		case "saving":
			text = strings.saving;
			break;
		case "saved":
			text = strings.saved(status.version);
			break;
		case "invalid":
		case "failed":
			text = strings.notSaved(status.message);
			break;
	}
	const error = status.kind === "invalid" || status.kind === "failed";
	return (
		<div
			className={`oryn-status${error ? " oryn-status-error" : ""}`}
			role={error ? "alert" : "status"}
			data-status={status.kind}
		>
			<span className="oryn-status-text">{text}</span>
			{status.kind !== "saving" && (
				<button
					type="button"
					className="oryn-status-close"
					aria-label={strings.dismiss}
					onClick={onDismiss}
				>
					×
				</button>
			)}
		</div>
	);
}
