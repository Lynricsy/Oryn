/** 分享页上退回去的意见：谁查的、要改几处、每处说什么。没有过程可看，位置也点不开。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ReviewItem } from "../../lib/review";
import type { RoleFace } from "../../lib/turn-role";
import { modelLabel } from "../../lib/user-tokens";
import type { JsonRecord } from "../../state/message-builder";
import { isRecord } from "../../tool-render/util";
import { useTranscriptContext } from "../transcript/context";
import { ReviewItems } from "./ReviewItems";
import { type Face, MoodFace } from "./who";

const str = (v: unknown): string | undefined =>
	typeof v === "string" && v ? v : undefined;

/** 角色只在公开身份里有（设了头像的）；没有时写模型名，都没有就说另一个 agent。 */
function faceOf(
	details: JsonRecord,
	faces: readonly RoleFace[],
	unknown: string,
): Face {
	const role = [str(details.role), str(details.alias)]
		.map((key) => faces.find((f) => f.key === key))
		.find((f) => f);
	if (role)
		return {
			name: role.name || role.role,
			tip: role.name || role.role,
			kind: "role",
			identity: { avatarIcon: role.avatarIcon, avatarImage: role.avatarImage },
		};
	const model = str(details.model);
	const cut = model?.indexOf("/") ?? -1;
	if (model && cut > 0)
		return {
			name: modelLabel(model, undefined),
			tip: model,
			kind: "model",
			model: { provider: model.slice(0, cut), id: model.slice(cut + 1) },
		};
	return { name: unknown, tip: unknown, kind: "agent" };
}

export function SharedCheck({ details }: { details: JsonRecord }): ReactNode {
	const { t } = useTranslation();
	const { threadId, identities } = useTranscriptContext();
	const items = (Array.isArray(details.items) ? details.items : []).filter(
		(it): it is ReviewItem & JsonRecord =>
			isRecord(it) && typeof it.title === "string",
	);
	const face = faceOf(
		details,
		identities?.faces ?? [],
		t("crosscheck.someone"),
	);
	return (
		<section
			data-check="shared"
			className="mt-3 overflow-hidden rounded-lg border border-border bg-panel/60"
		>
			<header className="flex min-h-13 items-center gap-2.5 px-3">
				<MoodFace face={face} size={30} mood="back" />
				<h3 className="flex min-w-0 gap-2 font-semibold text-[14px]">
					<span className="truncate">{face.name}</span>
					<span className="shrink-0">
						{t("crosscheck.toFix", { count: items.length })}
					</span>
				</h3>
			</header>
			{items.length > 0 && (
				<div className="border-border/70 border-t">
					<ReviewItems threadId={threadId} items={items} fates={[]} still />
				</div>
			)}
		</section>
	);
}
