/** 项目设置的标签：标签栏、路由与命令面板共用。顺序即显示顺序。 */
export const PROJECT_SETTINGS_TABS = [
	"overview",
	"environment",
	"agent",
	"github",
	"linked",
	"schedules",
	"ssh",
	"secrets",
] as const;
export type ProjectSettingsTab = (typeof PROJECT_SETTINGS_TABS)[number];
