/**
 * 消息附件完整入口：汇总导出 `attachments-core` 与 `AttachmentStrip`（供线程输入区与单测同步使用）；
 * 首屏 `HomePage` 直接从 `attachments-core` 导入并懒加载 `AttachmentStrip`，避免冷启动拉入 ~396KB 文件图标表与灯箱。
 */
export { AttachmentStrip } from "./AttachmentStrip";
export {
	AttachButton,
	type AttachmentItem,
	attachmentThumbSrc,
	missingAttachments,
	useAttachments,
} from "./attachments-core";
