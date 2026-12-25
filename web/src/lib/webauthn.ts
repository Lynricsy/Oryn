/**
 * WebAuthn 仪式的小工具：登录页、初始化页与设置页共用。
 */

/**
 * begin 返回的是 `publicKey` 内层 JSON（WebAuthn L3 JSON 形态，由 @simplewebauthn/browser 解码，
 * 等价于 `PublicKeyCredential.parseCreationOptionsFromJSON / parseRequestOptionsFromJSON`）；
 * 若服务端仍包了一层 `{publicKey: …}` 也兼容。
 */
export function unwrapOptions<T>(options: Record<string, unknown>): T {
	const inner = options.publicKey;
	return (inner && typeof inner === "object" ? inner : options) as T;
}

/** 浏览器拒绝 Passkey 的原因 → `errors.*` 里的文案；浏览器给的原文是英文技术说明，不能直接给人看。 */
const PROMPT_CODES: Record<string, string> = {
	// 取消与超时浏览器不区分
	NotAllowedError: "passkey_cancelled",
	AbortError: "passkey_cancelled",
	InvalidStateError: "passkey_registered",
	SecurityError: "passkey_blocked",
};

/** 调起系统的 Passkey 提示；失败时保留原来的 `name`，认得出的另带 `code`（`ErrorText` 据此给出文案）。 */
export async function passkeyPrompt<T>(prompt: () => Promise<T>): Promise<T> {
	try {
		return await prompt();
	} catch (e) {
		const code = e instanceof Error ? PROMPT_CODES[e.name] : undefined;
		if (!code || !(e instanceof Error)) throw e;
		throw Object.assign(new Error(e.message, { cause: e }), {
			name: e.name,
			code,
		});
	}
}
