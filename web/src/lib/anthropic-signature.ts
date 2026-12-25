/**
 * 读 Anthropic 思考块签名开头的明文。签名是 base64 的 protobuf：外层字段 2 是信封，信封字段 1 是头，
 * 头的字段 8 写明块类型：`thinking` 是推理，`narration` 是模型在工具调用之间写给用户的话。
 */

/** 头在签名最前面，只解码这么多字符（须是 4 的倍数）；整个签名可达上万字符。 */
const PREFIX_CHARS = 512;
const ENVELOPE_FIELD = 2;
const HEADER_FIELD = 1;
const KIND_FIELD = 8;

/**
 * 取第一个指定的长度前缀字段；读不懂，或内容不足声明的长度时返回 undefined。
 * `clipped` 允许内容不完整：只解码了签名开头，信封总会被截断。
 */
function readField(
	bytes: string,
	field: number,
	clipped = false,
): string | undefined {
	let pos = 0;
	const varint = (): number => {
		let value = 0;
		let scale = 1;
		while (pos < bytes.length) {
			const byte = bytes.charCodeAt(pos++);
			value += (byte & 0x7f) * scale;
			if (byte < 0x80) return value;
			scale *= 0x80;
		}
		return Number.NaN;
	};
	while (pos < bytes.length) {
		const tag = varint();
		switch (tag % 8) {
			case 0:
				varint();
				break;
			case 1:
				pos += 8;
				break;
			case 2: {
				const length = varint();
				if (Number.isNaN(length)) return undefined;
				const end = pos + length;
				if (Math.floor(tag / 8) === field)
					return clipped || end <= bytes.length
						? bytes.slice(pos, end)
						: undefined;
				pos = end;
				break;
			}
			case 5:
				pos += 4;
				break;
			default:
				return undefined;
		}
	}
	return undefined;
}

/** 签名是否写明这个思考块是写给用户的正文；别家的签名、读不懂的签名都算否。 */
export function isNarrationSignature(signature: unknown): boolean {
	if (typeof signature !== "string") return false;
	let bytes: string;
	try {
		bytes = atob(signature.slice(0, PREFIX_CHARS));
	} catch {
		return false;
	}
	const envelope = readField(bytes, ENVELOPE_FIELD, true);
	const header = envelope && readField(envelope, HEADER_FIELD);
	return !!header && readField(header, KIND_FIELD) === "narration";
}
