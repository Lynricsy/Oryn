/**
 * 设置页「外观」（default export，由设置页接入），四组：
 * 1. 主题：明暗（三张小窗）、主题色（色块）、壁纸（缩略卡 + 自定义图片）、App 图标（仅 iOS 移动壳）。
 * 2. 显示：文字大小、对话宽度、动效、透明效果（分段；只影响这台设备）。
 * 3. 语言：全局语言（分段，跨设备同步），全站唯一入口。
 * 4. 布局：重置界面布局（侧栏、面板宽度、卡片折叠、Desktop 缩放；只影响这台设备）。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type ChangeEvent,
	type CSSProperties,
	type ReactNode,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	type LanguageCode,
	saveLanguageSettings,
	useLanguageSettings,
} from "../../api/language-queries";
import { useAsync } from "../../components/settings/useAsync";
import { Icon, type IconName } from "../../components/ui/icons";
import { Button, ErrorText, Spinner } from "../../components/ui/primitives";
import { LoadError } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { REDUCE_PREFS } from "../../lib/motion";
import { rovingKeys } from "../../lib/roving";
import { processWallpaper, readWallpaperImage } from "../../lib/wallpaper";
import {
	ACCENTS,
	type AccentName,
	CONV_WIDTHS,
	MODES,
	TEXT_SCALES,
	themeStore,
	useTheme,
	WALLPAPERS,
} from "../../state/theme";
import { uiStore } from "../../state/ui";
import { AppIconPicker } from "./AppIconPicker";

/**
 * 主题色色块：各预设 accent 在浅色 / 深色下的实际取值（与 index.css 的 `--accent-*` 一致），用 `light-dark()`
 * 随当前明暗显示。全站唯一允许的颜色字面量（另见 favicon）。
 */
const SWATCH: Record<AccentName, string> = {
	teal: "light-dark(oklch(0.53 0.105 205), oklch(0.78 0.105 205))",
	cobalt: "light-dark(oklch(0.53 0.17 258), oklch(0.78 0.17 258))",
	violet: "light-dark(oklch(0.53 0.17 295), oklch(0.78 0.17 295))",
	berry: "light-dark(oklch(0.53 0.17 358), oklch(0.78 0.17 358))",
	fox: "light-dark(oklch(0.55 0.16 48), oklch(0.78 0.16 48))",
	graphite: "light-dark(oklch(0.3 0.015 260), oklch(0.9 0.015 260))",
};

/**
 * 分段单选（WAI-ARIA radiogroup）；手机上占满一行。方向键在选项间移动并选中（rovingKeys）。
 */
function Segmented<T extends string>({
	label,
	value,
	options,
	onChange,
	disabled,
}: {
	label: string;
	value: T;
	options: readonly { value: T; label: string; icon?: IconName }[];
	onChange: (v: T) => void;
	disabled?: boolean;
}) {
	return (
		<div
			role="radiogroup"
			aria-label={label}
			onKeyDown={rovingKeys}
			className="inline-flex w-fit max-w-full rounded-full border border-border bg-inset p-0.5 max-sm:w-full"
		>
			{options.map((o) => {
				const on = value === o.value;
				return (
					// biome-ignore lint/a11y/useSemanticElements: 分段按钮外观的单选（WAI-ARIA radio），原生 radio 画不出
					<button
						key={o.value}
						type="button"
						role="radio"
						aria-checked={on}
						tabIndex={on ? 0 : -1}
						disabled={disabled}
						onClick={() => onChange(o.value)}
						className={`inline-flex h-7 items-center justify-center gap-1.5 rounded-full px-3 font-medium text-xs max-sm:flex-1 max-sm:px-1.5 transition-[background-color,color,box-shadow] duration-150 ${on ? "bg-panel text-fg shadow-xs ring-1 ring-border" : "text-muted hover:text-fg"}`}
					>
						{o.icon && <Icon name={o.icon} size={14} />}
						{o.label}
					</button>
				);
			})}
		</div>
	);
}

function AccentPicker() {
	const { t } = useTranslation();
	const accent = useTheme((s) => s.accent);
	const setAccent = useTheme((s) => s.setAccent);
	return (
		<div
			role="radiogroup"
			aria-label={t("appearance.accent")}
			onKeyDown={rovingKeys}
			className="grid grid-cols-6 sm:flex sm:gap-x-3"
		>
			{ACCENTS.map((a) => {
				const on = accent === a;
				const label = t(`appearance.accents.${a}`);
				return (
					// biome-ignore lint/a11y/useSemanticElements: 色块外观的单选（WAI-ARIA radio），原生 radio 画不出
					<button
						key={a}
						type="button"
						role="radio"
						aria-checked={on}
						aria-label={label}
						tabIndex={on ? 0 : -1}
						onClick={() => setAccent(a)}
						className={`flex flex-col sm:w-12 items-center gap-1.5 rounded-md py-1 text-2xs transition-colors duration-150 ${on ? "font-medium text-fg" : "text-muted hover:text-fg"}`}
					>
						{/* 细内描边：色块和面板底色接近时（深色下的石墨）也能一眼分辨边界 */}
						<span
							aria-hidden
							className={`grid h-7 w-7 place-items-center rounded-full text-ink-fg shadow-xs inset-ring-1 inset-ring-fg/20 ring-offset-2 ring-offset-panel transition-shadow duration-150 ${on ? "ring-2 ring-[var(--ring)]" : ""}`}
							style={{ background: SWATCH[a] }}
						>
							{on && <Icon name="check" size={14} weight="bold" />}
						</span>
						<span aria-hidden>{label}</span>
					</button>
				);
			})}
		</div>
	);
}

/**
 * 壁纸一行：内置三种 + 自定义图片。缩略卡挂 `.wp-<名>` 类，按当前主题色与明暗真实渲染；
 * 自定义卡的图片与纱厚度经内联变量传入（壁纸不是 custom 时 <html> 上没有这些变量）。
 * 还没有图片时「自定义」是上传入口而不是单选项，方向键不会停在它上面；有图片后行尾出现「更换 / 移除」。
 */
function WallpaperRow() {
	const { t } = useTranslation();
	const wallpaper = useTheme((s) => s.wallpaper);
	const tone = useTheme((s) => s.tone);
	const setWallpaper = useTheme((s) => s.setWallpaper);
	const [image, setImage] = useState(readWallpaperImage);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<Error | null>(null);
	const fileRef = useRef<HTMLInputElement>(null);
	const onFile = (e: ChangeEvent<HTMLInputElement>) => {
		const file = e.target.files?.[0];
		e.target.value = "";
		if (!file) return;
		setBusy(true);
		setError(null);
		// 代次记在 theme store 里：上传途中改选了别的壁纸，结果就作废；离开设置页（卸载）不影响
		const gen = themeStore.getState().beginWallpaperUpload();
		void processWallpaper(file)
			.then(({ url, tone }) => {
				// 存储失败时抛错，壁纸保持原样
				if (themeStore.getState().setCustomWallpaper(url, tone, gen))
					setImage(url);
			})
			.catch(() => {
				// 已被新的壁纸选择取代的上传，失败也不再提示
				if (themeStore.getState().wallpaperGen === gen)
					setError(new Error(t("appearance.wallpaperError")));
			})
			.finally(() => setBusy(false));
	};
	const thumb = (w: (typeof WALLPAPERS)[number], on: boolean) => (
		<span
			aria-hidden
			className={`wp-${w} block aspect-[8/5] w-full rounded-lg inset-ring-1 inset-ring-fg/15 ring-offset-2 ring-offset-panel transition-shadow duration-150 ${on ? "ring-2 ring-[var(--ring)]" : ""}`}
			style={
				w === "custom" && image
					? ({
							"--wallpaper-image": `url("${image}")`,
							"--wp-lo": tone?.[0] ?? 0.5,
							"--wp-hi": tone?.[1] ?? 0.5,
						} as CSSProperties)
					: undefined
			}
		/>
	);
	return (
		<GroupRow
			id="wallpaper"
			icon="image"
			title={t("appearance.wallpaper")}
			meta={t("appearance.wallpaperHint")}
			trailing={
				image && (
					<>
						<Button
							size="sm"
							icon="upload"
							pending={busy}
							onClick={() => fileRef.current?.click()}
						>
							{t("appearance.wallpaperReplace")}
						</Button>
						<Button
							size="sm"
							variant="ghost"
							icon="trash"
							pending={busy}
							onClick={() => {
								themeStore.getState().removeCustomWallpaper();
								setImage(null);
								setError(null);
							}}
						>
							{t("appearance.wallpaperRemove")}
						</Button>
					</>
				)
			}
		>
			<div className="flex flex-col gap-2">
				<div
					role="radiogroup"
					aria-label={t("appearance.wallpaper")}
					onKeyDown={rovingKeys}
					className="grid grid-cols-[repeat(4,minmax(0,6rem))] gap-2 sm:gap-3"
				>
					{WALLPAPERS.map((w) => {
						const label = t(`appearance.wallpapers.${w}`);
						if (w === "custom" && !image)
							return (
								<button
									key={w}
									type="button"
									aria-label={`${label}：${t("appearance.wallpaperUpload")}`}
									disabled={busy}
									onClick={() => fileRef.current?.click()}
									className="flex flex-col items-center gap-1.5 rounded-md py-1 text-2xs text-muted transition-colors duration-150 hover:text-fg disabled:opacity-50"
								>
									<span
										aria-hidden
										className="grid aspect-[8/5] w-full place-items-center rounded-lg border border-border-strong border-dashed text-faint"
									>
										{busy ? <Spinner /> : <Icon name="upload" size={16} />}
									</span>
									<span aria-hidden>{label}</span>
								</button>
							);
						const on = wallpaper === w;
						return (
							// biome-ignore lint/a11y/useSemanticElements: 缩略卡外观的单选（WAI-ARIA radio），原生 radio 画不出
							<button
								key={w}
								type="button"
								role="radio"
								aria-checked={on}
								aria-label={label}
								tabIndex={on ? 0 : -1}
								onClick={() => setWallpaper(w)}
								className={`flex flex-col items-center gap-1.5 rounded-md py-1 text-2xs transition-colors duration-150 ${on ? "font-medium text-fg" : "text-muted hover:text-fg"}`}
							>
								{thumb(w, on)}
								<span aria-hidden>{label}</span>
							</button>
						);
					})}
				</div>
				<input
					ref={fileRef}
					type="file"
					accept="image/*"
					className="sr-only"
					tabIndex={-1}
					aria-hidden
					disabled={busy}
					onChange={onFile}
				/>
				<ErrorText error={error} />
			</div>
		</GroupRow>
	);
}

/** 明暗：三张画着浅色 / 深色窗口的小卡，跟随系统是两张各半。 */
function ModePicker() {
	const { t } = useTranslation();
	const mode = useTheme((s) => s.mode);
	const setMode = useTheme((s) => s.setMode);
	return (
		<div
			role="radiogroup"
			aria-label={t("appearance.mode")}
			onKeyDown={rovingKeys}
			className="grid max-w-lg grid-cols-3 gap-2.5 pt-1 sm:gap-4"
		>
			{MODES.map((m) => {
				const on = mode === m;
				return (
					// biome-ignore lint/a11y/useSemanticElements: 缩略卡外观的单选（WAI-ARIA radio），原生 radio 画不出
					<button
						key={m}
						type="button"
						role="radio"
						aria-checked={on}
						tabIndex={on ? 0 : -1}
						onClick={() => setMode(m)}
						className={`flex flex-col items-center gap-2 rounded-md text-xs transition-colors duration-150 ${on ? "font-medium text-fg" : "text-muted hover:text-fg"}`}
					>
						<span
							aria-hidden
							className={`mode-thumb rounded-md ring-offset-2 ring-offset-panel transition-shadow duration-150 ${on ? "ring-2 ring-[var(--ring)]" : ""}`}
						>
							{m !== "dark" && <ModeWindow tone="light" />}
							{m !== "light" && <ModeWindow tone="dark" />}
						</span>
						{t(`appearance.modes.${m}`)}
					</button>
				);
			})}
		</div>
	);
}

function ModeWindow({ tone }: { tone: "light" | "dark" }) {
	return (
		<span data-tone={tone}>
			<i />
			<b>
				<u />
				<u />
				<s />
			</b>
		</span>
	);
}

function ThemeGroup() {
	const { t } = useTranslation();
	return (
		<Group title={t("appearance.theme")}>
			<GroupList>
				<GroupRow
					id="theme-mode"
					icon="circleHalf"
					title={t("appearance.mode")}
				>
					<ModePicker />
				</GroupRow>
				<GroupRow
					id="accent-color"
					icon="palette"
					title={t("appearance.accent")}
				>
					<AccentPicker />
				</GroupRow>
				<WallpaperRow />
				<AppIconPicker />
			</GroupList>
		</Group>
	);
}

/** 「显示」组：可读性与无障碍偏好，改了立刻生效。 */
function DisplayGroup() {
	const { t } = useTranslation();
	const textScale = useTheme((s) => s.textScale);
	const convWidth = useTheme((s) => s.convWidth);
	const motion = useTheme((s) => s.motion);
	const transparency = useTheme((s) => s.transparency);
	const setDisplay = useTheme((s) => s.setDisplay);
	const reduceOptions = REDUCE_PREFS.map((value) => ({
		value,
		label: t(`appearance.reducePrefs.${value}`),
	}));
	return (
		<Group title={t("appearance.display")}>
			<GroupList>
				<GroupRow
					id="text-scale"
					icon="textT"
					title={t("appearance.textScale")}
					meta={t("appearance.textScaleHint")}
					trailing={
						<Segmented
							label={t("appearance.textScale")}
							value={textScale}
							options={TEXT_SCALES.map((value) => ({
								value,
								label: t(`appearance.textScales.${value}`),
							}))}
							onChange={(textScale) => setDisplay({ textScale })}
						/>
					}
				/>
				<GroupRow
					id="conv-width"
					icon="maximize"
					title={t("appearance.convWidth")}
					meta={t("appearance.convWidthHint")}
					trailing={
						<Segmented
							label={t("appearance.convWidth")}
							value={convWidth}
							options={CONV_WIDTHS.map((value) => ({
								value,
								label: t(`appearance.convWidths.${value}`),
							}))}
							onChange={(convWidth) => setDisplay({ convWidth })}
						/>
					}
				/>
				<GroupRow
					id="motion"
					icon="bolt"
					title={t("appearance.motion")}
					meta={t("appearance.motionHint")}
					trailing={
						<Segmented
							label={t("appearance.motion")}
							value={motion}
							options={reduceOptions}
							onChange={(motion) => setDisplay({ motion })}
						/>
					}
				/>
				<GroupRow
					id="transparency"
					icon="stack"
					title={t("appearance.transparency")}
					meta={t("appearance.transparencyHint")}
					trailing={
						<Segmented
							label={t("appearance.transparency")}
							value={transparency}
							options={reduceOptions}
							onChange={(transparency) => setDisplay({ transparency })}
						/>
					}
				/>
			</GroupList>
		</Group>
	);
}

const LANGUAGES: readonly { value: LanguageCode; label: string }[] = [
	{ value: "zh-CN", label: "简体中文" },
	{ value: "en", label: "English" },
];

function LanguageGroup() {
	const { t, i18n } = useTranslation();
	const qc = useQueryClient();
	const q = useLanguageSettings();
	const save = useAsync();
	const current: LanguageCode =
		q.data?.language ?? (i18n.language === "en" ? "en" : "zh-CN");
	return (
		<Group title={t("language.label")}>
			<GroupList>
				<GroupRow
					id="language"
					icon="globe"
					title={t("language.title")}
					meta={t("language.hint")}
					trailing={
						<Segmented
							label={t("language.title")}
							value={current}
							options={LANGUAGES}
							disabled={save.busy}
							onChange={(code) => {
								if (code === current && q.data?.language === code) return;
								void save.run(() => saveLanguageSettings(qc, code));
							}}
						/>
					}
				>
					{q.error || save.error ? (
						<div className="flex flex-col gap-2">
							<LoadError query={q} />
							<ErrorText error={save.error} />
						</div>
					) : null}
				</GroupRow>
			</GroupList>
		</Group>
	);
}

/** 「布局」组：一键把本机布局偏好恢复默认（经 ui store 的 action，界面立刻生效）。 */
function LayoutGroup() {
	const { t } = useTranslation();
	const [done, setDone] = useState(false);
	return (
		<Group title={t("appearance.layout")}>
			<GroupList>
				<GroupRow
					id="reset-layout"
					icon="sidebar"
					title={t("appearance.resetLayout")}
					meta={t("appearance.resetLayoutHint")}
					trailing={
						<>
							{done && (
								<span role="status" className="text-xs/normal text-muted">
									{t("appearance.resetLayoutDone")}
								</span>
							)}
							<Button
								size="sm"
								icon="rotateCcw"
								onClick={() => {
									uiStore.getState().resetLayout();
									setDone(true);
								}}
							>
								{t("appearance.resetLayoutAction")}
							</Button>
						</>
					}
				/>
			</GroupList>
		</Group>
	);
}

export default function AppearanceSettings(): ReactNode {
	return (
		<>
			<ThemeGroup />
			<DisplayGroup />
			<LanguageGroup />
			<LayoutGroup />
		</>
	);
}
