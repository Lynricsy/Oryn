/**
 * 构建目标（语法降级到哪一版），vite.config.ts 与 vite.sandbox.config.ts 共用。
 *
 * 写死而不用 Vite 的缺省值（`baseline-widely-available`）：缺省值随 Vite 大版本往上走，升级依赖就会悄悄不再支持旧系统。
 * 最低支持 iOS / Safari 16.4。要调高时，连同 `scripts/engine-check.js` 的检测与文案、`src-tauri/tauri.conf.json` 的
 * iOS 与 macOS 最低版本（macOS App 用系统自带的 WebKit，13.3 起是 16.4）、用户文档的系统要求一起改。
 */
export const BUILD_TARGET = [
	"chrome111",
	"edge111",
	"firefox114",
	"safari16.4",
	"ios16.4",
];
