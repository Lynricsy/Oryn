/**
 * 分享进来的内容（M52 计划 2.2）：落点选择页（`IntakePicker`）只认 `IntakeSource`，不关心内容来自壳还是浏览器。
 * - 壳（`hostIntakeSource`）：文件还在壳的暂存里，`import` 经 `host_share_import` 按池上传，`discard` 即 `host_share_ack`（壳删暂存）。
 * - 浏览器（`browserIntakeSource`，S4 的 PWA 分享目标用）：手上就是 `File`，`import` 直接上传到对应的池；
 *   内容只在页面内存里，没有要清理的暂存。
 * 两种 `import` 都不带 threadId：上传先不绑定，主人在输入框里按下发送时才随消息绑定（24 小时内没发出由服务端回收）。
 */
import { ApiError } from "../api/client";
import {
	type AssistantFile,
	type Attachment,
	uploadAssistantFile,
	uploadAttachment,
} from "./attachments";
import {
	type HostIntake,
	type IntakePool,
	parseRejected,
	type ShareFile,
	type ShareIntake,
	type ShareRejected,
	type ShareSource,
} from "./host";

/** 一次导入的结果：按池给出已上传的附件或库文件，以及没传上去的文件（逐个列给主人）。 */
export interface IntakeImport {
	attachments: Attachment[];
	files: AssistantFile[];
	failed: ShareRejected[];
}

export interface IntakeSource {
	/** 分享 id（壳生成，同时用作投递的幂等键） */
	readonly id: string;
	readonly source: ShareSource;
	readonly text: string | null;
	/** 尚未上传的文件 */
	readonly files: readonly ShareFile[];
	/** 壳拒收的文件（超限、本应用自己的文件等） */
	readonly rejected: readonly ShareRejected[];
	/** 已选好的落点（Android 直达、iOS 建议行、扩展） */
	readonly target?: { threadId: string };
	/** 仅 `extension`：扩展里写下的话 */
	readonly note?: string;
	/** 仅 `extension`：扩展投递过、没等到结果（Unix 毫秒，开始投递的时刻）：服务端可能已经收到 */
	readonly maybeSentAt?: number;
	/** 把文件上传到给定的池；`onProgress` 是 0–1 的整体进度（拿不到进度的实现不调）。可再次调用（换落点时）。 */
	import(
		pool: IntakePool,
		onProgress?: (fraction: number) => void,
	): Promise<IntakeImport>;
	/** 预填完成或主人放弃之后调用。 */
	discard(): void;
}

/** 壳发来的新形状分享（`legacy` 不在此列，旧壳的分享不进选择页）。 */
export function hostIntakeSource(
	share: ShareIntake,
	intake: HostIntake,
): IntakeSource {
	return {
		id: share.id,
		source: share.source,
		text: share.text,
		files: share.files,
		rejected: share.rejected,
		...(share.target ? { target: share.target } : {}),
		...(share.note ? { note: share.note } : {}),
		...(share.maybeSentAt ? { maybeSentAt: share.maybeSentAt } : {}),
		import: async (pool) => {
			const r = await intake.import(share.id, pool);
			return {
				attachments: r?.attachments ?? [],
				files: r?.files ?? [],
				failed: parseRejected(r?.failed),
			};
		},
		discard: () => intake.ack(share.id),
	};
}

let browserSeq = 0;

/** 浏览器里拿到的分享（PWA 的 `share_target`）：文件逐个上传到所选的池，单个失败不影响其余。 */
export function browserIntakeSource(init: {
	source: ShareSource;
	text: string | null;
	files: readonly File[];
	rejected?: readonly ShareRejected[];
}): IntakeSource {
	browserSeq += 1;
	const files = init.files;
	const total = files.reduce((n, f) => n + f.size, 0);
	return {
		id: `web-${Date.now().toString(36)}-${browserSeq}`,
		source: init.source,
		text: init.text,
		files: files.map((f) => ({
			name: f.name,
			mime: f.type || "application/octet-stream",
			size: f.size,
		})),
		rejected: init.rejected ?? [],
		import: async (pool, onProgress) => {
			const out: IntakeImport = { attachments: [], files: [], failed: [] };
			let done = 0;
			for (const file of files) {
				const opts = {
					onProgress: (sent: number) =>
						onProgress?.(total > 0 ? (done + sent) / total : 1),
				};
				try {
					if (pool === "library")
						out.files.push(await uploadAssistantFile(file, opts));
					else out.attachments.push(await uploadAttachment(file, opts));
				} catch (e) {
					// 原因取服务端的错误码，其余（网络中断等）统一为 upload_failed
					out.failed.push({
						name: file.name,
						reason: e instanceof ApiError && e.code ? e.code : "upload_failed",
					});
				}
				done += file.size;
				onProgress?.(total > 0 ? done / total : 1);
			}
			return out;
		},
		// 内容只在页面内存里：没有要清理的暂存
		discard: () => undefined,
	};
}
