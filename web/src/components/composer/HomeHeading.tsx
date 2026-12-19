/**
 * 首页标题：时段问候 + 「要做点什么？」，按所选对象与项目换说法。
 * - 对象是全局助手或某个 role 时点名（圆形头像 + 名字）：「晚上好，想让 ◉ 快速 做点什么？」；
 *   default role 只是另一个 role 的别名时点名那个 role，否则「默认」说明不了是谁，不点名（与 role 胶囊同一取法）；
 *   指定模型不点名。
 * - 选了项目（全局助手没有项目）时加「在 {项目} 里」。
 * 问候按挂载时的本地时间取，不随时间刷新。
 */
import type { ReactNode } from "react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useAssistantIdentity } from "../../api/identity-queries";
import { AssistantAvatar, IdentityAvatar } from "../ui/IdentityAvatar";
import type { RoleOption, Target } from "./RoleCapsule";

/** 插进译文里占住「谁」的位置，再按它切开放头像；不会出现在名字或项目名里。 */
export const WHO = "\u0001";

export type Greeting = "morning" | "noon" | "afternoon" | "evening" | "night";

/** 本地小时 → 问候时段：5–11 早上、11–13 中午、13–18 下午、18–23 晚上，其余深夜。 */
export function greetingOf(hour: number): Greeting {
	if (hour >= 5 && hour < 11) return "morning";
	if (hour >= 11 && hour < 13) return "noon";
	if (hour >= 13 && hour < 18) return "afternoon";
	if (hour >= 18 && hour < 23) return "evening";
	return "night";
}

export function HomeHeading({
	target,
	roles,
	project,
	className,
}: {
	target: Target;
	roles: readonly RoleOption[];
	/** 所选项目的名字；没选项目时省略。 */
	project?: string;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [greeting] = useState(() => greetingOf(new Date().getHours()));
	const assistant = useAssistantIdentity(target.kind === "assistant");

	let who: { face: ReactNode; name: string } | undefined;
	if (target.kind === "assistant") {
		who = {
			face: <AssistantAvatar size={22} shape="circle" />,
			name: assistant.name || t("tabBar.assistant"),
		};
	} else if (target.kind === "role") {
		const option = roles.find((r) => r.role === target.role);
		const shown = target.role === "default" ? option?.alias : option;
		if (shown)
			who = {
				face: (
					<IdentityAvatar
						identity={shown.identity}
						of={shown.of}
						glyph={shown.glyph}
						size={22}
						shape="circle"
					/>
				),
				name: shown.name,
			};
	}
	const inProject = target.kind !== "assistant" && project;
	const key = who
		? inProject
			? "newThread.headingWhoIn"
			: "newThread.headingWho"
		: inProject
			? "newThread.headingIn"
			: "newThread.heading";
	const text = t(key, {
		greeting: t(`newThread.greeting.${greeting}`),
		who: WHO,
		project,
	});
	const [before, after = ""] = text.split(WHO);

	return (
		<h1 className={className}>
			{before}
			{who && (
				// 姓名组不折行；超长名字截断，不撑出首页（横向 overflow-hidden 会把它裁掉）
				<span
					data-testid="home-heading-who"
					title={who.name}
					className="mx-1 inline-flex max-w-[calc(100%-0.5rem)] items-center gap-1.5 whitespace-nowrap align-middle"
				>
					{who.face}
					<span className="min-w-0 truncate">{who.name}</span>
				</span>
			)}
			{after}
		</h1>
	);
}
