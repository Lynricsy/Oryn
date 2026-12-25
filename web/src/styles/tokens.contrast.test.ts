/** 公共颜色的对比度：6 个主题色 × 明暗两套，文字 ≥ 4.5:1，焦点环与控件边界 ≥ 3:1。 */
import { describe, expect, it } from "vitest";
import { ACCENTS, CSS, contrast, rgb, tokens } from "../test/contrast";

/** 语气色 → 文字工具类取的令牌、徽标淡底的不透明度（components/ui/data.tsx 的 BADGE_TONE）。 */
const TONES = [
	["ok", "--good", 0.12],
	["warn", "--caution", 0.15],
	["err", "--bad", 0.1],
	["frost", "--frost", 0.12],
] as const;

describe.each(
	ACCENTS.flatMap((accent) => [false, true].map((dark) => ({ accent, dark }))),
)("$accent / dark=$dark", ({ accent, dark }) => {
	const env = tokens(dark, accent);
	/** `text-<语气>` 实际取到的颜色（index.css 的 `--text-color-*`） */
	const text = (tone: string) => {
		const v = new RegExp(`--text-color-${tone}:\\s*([^;]+);`).exec(CSS)?.[1];
		return rgb(v ?? "", env);
	};
	const surfaces = ["--panel", "--bg"].map((v) => rgb(`var(${v})`, env));

	it("徽标、提示条的彩色文字看得清", () => {
		for (const under of surfaces)
			for (const [tone, raw, alpha] of TONES) {
				const tint = rgb(`var(${raw})`, env, alpha, under);
				expect(contrast(text(tone), under), tone).toBeGreaterThanOrEqual(4.5);
				expect(contrast(text(tone), tint), tone).toBeGreaterThanOrEqual(4.5);
			}
		expect(
			contrast(text("accent"), rgb("var(--accent-soft)", env)),
		).toBeGreaterThanOrEqual(4.5);
	});

	it("焦点环与未选中的开关、复选框看得出边界", () => {
		const ring = Number(/([\d.]+)%/.exec(env.get("--ring") ?? "")?.[1]) / 100;
		for (const under of surfaces) {
			expect(
				contrast(rgb("var(--brand)", env, ring, under), under),
			).toBeGreaterThanOrEqual(3);
			expect(
				contrast(rgb("var(--control-line)", env), under),
			).toBeGreaterThanOrEqual(3);
		}
	});
});
