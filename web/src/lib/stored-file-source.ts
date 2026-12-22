/**
 * 控制面存着的单个文件（助手文件库、回复里的快照）的只读来源：`FileViewer` 以文件名为路径读取它。
 * `url` 是内容地址，须支持 Range。
 */
import { ApiError, rawFetch } from "../api/client";
import {
	type FileSource,
	guessType,
	MAX_EDIT_BYTES,
	MAX_PREVIEW_BLOB_BYTES,
	readCapped,
} from "./file-source";

const TEXT_MIME =
	/^text\/|^application\/(json|xml|yaml|x-yaml|toml|javascript|x-sh|x-ndjson)$|\+json$|\+xml$/;

function readOnlyError(): Promise<never> {
	return Promise.reject(
		new ApiError(405, "read_only", "stored files are read-only"),
	);
}

export function storedFileSource(file: {
	/** 来源标识（草稿与缓存的键） */
	id: string;
	name: string;
	size: number;
	/** 存入时间；不知道时省略 */
	mtime?: number;
	/** 服务端嗅探出的类型；没有时按扩展名猜 */
	mime?: string;
	url: string;
}): FileSource {
	// 服务端给的 MIME 带参数（`text/plain; charset=utf-8`）；预览按不带参数的类型分流
	const mime = file.mime?.split(";")[0]?.trim().toLowerCase();
	const type =
		mime === undefined
			? guessType(file.name)
			: { mime, text: TEXT_MIME.test(mime) };
	const entry = {
		path: file.name,
		name: file.name,
		type: "file" as const,
		size: file.size,
		mtime: file.mtime ?? 0,
		mode: 0o444,
		...type,
	};
	return {
		id: file.id,
		caps: {
			write: false,
			mkdir: false,
			rename: false,
			upload: false,
			download: true,
		},
		roots: async () => [],
		list: async () => [],
		stat: async () => entry,
		async readText(_path, maxBytes = MAX_EDIT_BYTES) {
			let res: Response;
			try {
				res = await rawFetch(file.url, {
					headers: { Range: `bytes=0-${maxBytes - 1}` },
				});
			} catch (e) {
				// 空文件上的 Range 请求按 RFC 9110 回 416
				if (e instanceof ApiError && e.status === 416)
					return { text: "", truncated: false };
				throw e;
			}
			const { bytes, over } = await readCapped(res, maxBytes);
			const truncated = over || file.size > maxBytes;
			return {
				text: new TextDecoder("utf-8").decode(bytes, { stream: truncated }),
				truncated,
			};
		},
		async readBlob() {
			const { bytes, over } = await readCapped(
				await rawFetch(file.url),
				MAX_PREVIEW_BLOB_BYTES,
			);
			if (over)
				throw new ApiError(413, "too_large", "file too large to preview");
			return new Blob([bytes]);
		},
		write: readOnlyError,
		mkdir: readOnlyError,
		rename: readOnlyError,
		remove: readOnlyError,
		downloadUrl: () => file.url,
	};
}
