/**
 * 浏览器 Profile 的头像（M36）：名字的第一个字形（转大写，按字素取）+ 头像色。
 * 颜色取 `avatarColor`（与线程色同一套 8 色）；没有时按 `id` 的哈希在 `THREAD_COLORS` 里选，同一个 Profile 颜色稳定。
 * 配色走 index.css 的 `.avatar`（读 `--h`），明暗主题各有一套。
 */
import { type CSSProperties, type ReactNode, useId } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { hueVar, THREAD_COLORS, threadHue } from "../thread/ThreadHeader";
import { firstGrapheme } from "../ui/data";

export type ProfileAvatarColor = Schemas["BrowserProfileAvatarColor"];

/** 实际显示的颜色：指定的头像色，或按 `id` 哈希选出的颜色。 */
export function profileColor(p: {
	id: string;
	avatarColor?: ProfileAvatarColor;
}): ProfileAvatarColor {
	if (p.avatarColor) return p.avatarColor;
	// FNV-1a：比逐字相加分布均匀，相邻的 ULID 也能落到不同颜色
	let h = 0x811c9dc5;
	for (let i = 0; i < p.id.length; i++) {
		h ^= p.id.charCodeAt(i);
		h = Math.imul(h, 0x01000193);
	}
	return THREAD_COLORS[(h >>> 0) % THREAD_COLORS.length] ?? "blue";
}

/** 头像；`id` 为空且没有指定颜色（新建对话框里选了「自动」）时用中性底色，颜色要等有了 id 才定。 */
export function ProfileAvatar({
	profile,
	size = 16,
}: {
	profile: { id: string; name: string; avatarColor?: ProfileAvatarColor };
	size?: number;
}): ReactNode {
	const color =
		profile.id || profile.avatarColor ? profileColor(profile) : undefined;
	const style: CSSProperties = {
		...(color ? hueVar(threadHue(color) ?? 0) : {}),
		width: size,
		height: size,
		fontSize: Math.max(9, Math.round(size * 0.5)),
	};
	return (
		<span
			aria-hidden
			data-testid="profile-avatar"
			data-color={color}
			className={`inline-flex shrink-0 select-none items-center justify-center rounded-full font-semibold leading-none ${color ? "avatar" : "bg-inset text-muted"}`}
			style={style}
		>
			{firstGrapheme(profile.name)}
		</span>
	);
}

/**
 * 头像色单选：「自动」加 8 色（原生 radio，方向键在组内移动）。`value` 空串 = 自动；
 * 「自动」的色点显示按 `id` 实际会取到的颜色（新建时还没有 id，显示中性虚线圈）。
 */
export function ProfileColorPicker({
	value,
	onChange,
	autoOf,
	disabled,
}: {
	value: ProfileAvatarColor | "";
	onChange: (c: ProfileAvatarColor | "") => void;
	/** 用于预览「自动」颜色的 Profile id */
	autoOf?: string;
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const name = useId();
	const auto = autoOf ? profileColor({ id: autoOf }) : undefined;
	const options: { c: ProfileAvatarColor | ""; label: string }[] = [
		{ c: "", label: t("browserProfiles.colorAuto") },
		...THREAD_COLORS.map((c) => ({ c, label: t(`color.${c}`) })),
	];
	return (
		<div
			role="radiogroup"
			aria-label={t("browserProfiles.color")}
			className="flex flex-wrap items-center gap-1"
		>
			{options.map(({ c, label }) => {
				const hue = threadHue(c || auto);
				return (
					<label
						key={c || "auto"}
						title={label}
						className={`relative inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 rounded-full has-disabled:cursor-default has-disabled:opacity-50 ${c ? "w-7 justify-center" : "pr-2.5 pl-1.5 text-muted text-xs has-checked:text-fg"}`}
					>
						<input
							type="radio"
							name={name}
							className="peer sr-only"
							aria-label={label}
							checked={value === c}
							disabled={disabled}
							onChange={() => onChange(c)}
						/>
						{/* 选中：外圈墨色描边；键盘焦点：再加一圈焦点环 */}
						<span
							aria-hidden
							className="pointer-events-none absolute inset-0 rounded-full peer-checked:inset-ring-2 peer-checked:inset-ring-fg peer-focus-visible:outline-2 peer-focus-visible:outline-[var(--ring)] peer-focus-visible:outline-offset-1"
						/>
						<span
							aria-hidden
							className={`h-4 w-4 shrink-0 rounded-full ${hue === undefined ? "border border-border-strong border-dashed" : "thread-mark"}`}
							style={hue === undefined ? undefined : hueVar(hue)}
						/>
						{!c && <span aria-hidden>{label}</span>}
					</label>
				);
			})}
		</div>
	);
}
