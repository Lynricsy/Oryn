/**
 * 「当作演示学成技能」（M47 C 入口一）：主人在 Bot 对话的附件菜单里选一段屏幕录像，视频作为普通附件上传，草稿里放一行
 * 固定提示，由主人检查后自己发送（不自动发送）。Bot 收到后按系统技能 `learn-from-demonstration` 抽帧学习，草稿经
 * `write_skill`（source: demonstration）一律出确认卡。演示模式（入口二）停下后发同一条固定消息，复用 `learnFromDemoMessage`。
 */
import i18n from "../i18n";
import {
	enqueueComposerFiles,
	getComposerDraft,
	patchComposerDraft,
} from "../state/composer-drafts";
import { MAX_LIBRARY_FILE_BYTES } from "./attachments";
import { formatBytes } from "./format";

/** 系统技能名（与控制面 `coord.DemoSkillName` 一致）。 */
export const LEARN_DEMO_SKILL = "learn-from-demonstration";

/** 演示录像的扩展名 → MIME（mp4 / webm / mov）。 */
const DEMO_VIDEO_TYPES: Record<string, string> = {
	".mp4": "video/mp4",
	".webm": "video/webm",
	".mov": "video/quicktime",
};

/** 文件选择框的 `accept`。 */
export const LEARN_DEMO_ACCEPT = [
	...Object.keys(DEMO_VIDEO_TYPES),
	...Object.values(DEMO_VIDEO_TYPES),
].join(",");

/** 演示录像的大小上限：Bot 对话的附件传进助手文件库，同文件库的单文件上限（100 MiB）。时长上限（10 分钟）由技能在抽帧前用 ffprobe 校验。 */
export const LEARN_DEMO_MAX_BYTES = MAX_LIBRARY_FILE_BYTES;

/** 发给 Bot 的固定提示（按界面语言；`locale` 缺省取当前语言）。不含 Bot 名与文件名：视频随附件块给出。 */
export function learnFromDemoMessage(locale?: string): string {
	return i18n.t("attachments.learnDemo.message", {
		lng: locale ?? i18n.language,
	});
}

/** 文件能否当作演示录像：不能时返回给主人看的原因，能时返回 null。 */
export function demoVideoProblem(file: File): string | null {
	const dot = file.name.lastIndexOf(".");
	const ext = dot >= 0 ? file.name.slice(dot).toLowerCase() : "";
	const types = Object.values(DEMO_VIDEO_TYPES);
	if (!(ext in DEMO_VIDEO_TYPES) && !types.includes(file.type))
		return i18n.t("attachments.learnDemo.badType", { name: file.name });
	if (file.size > LEARN_DEMO_MAX_BYTES)
		return i18n.t("attachments.learnDemo.tooLarge", {
			name: file.name,
			max: formatBytes(LEARN_DEMO_MAX_BYTES),
		});
	return null;
}

/**
 * 把一段演示录像放进线程 `threadId` 的输入区：视频加入附件列表（输入区挂上后开始上传），草稿末尾接上固定提示
 * （已有同一行时不重复）。文件不合格时把原因写进输入区的错误行，返回 false。
 */
export function queueLearnFromDemo(threadId: string, file: File): boolean {
	const problem = demoVideoProblem(file);
	if (problem) {
		patchComposerDraft(threadId, { error: new Error(problem) });
		return false;
	}
	enqueueComposerFiles(threadId, [file]);
	const message = learnFromDemoMessage();
	if (!getComposerDraft(threadId).text.includes(message))
		patchComposerDraft(threadId, { error: null, insert: { text: message } });
	return true;
}
