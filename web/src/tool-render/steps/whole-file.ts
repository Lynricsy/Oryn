/**
 * 读文件的纸点开后要看全文：从线程的环境里现取一份。只读页、环境没醒（不为看一眼叫醒它）、取不到时为 null；还在取是 undefined。
 */
import { useQuery } from "@tanstack/react-query";
import { useTranscriptContext } from "../../components/transcript/context";
import { resolveLocalPath } from "../../lib/embed-target";
import { orbFileSource } from "../../lib/file-source";
import { threadOrb } from "../../lib/thread-orb";
import { useThread } from "../../state/stores";

/** 再大的文件不整份排出来，只看当时读到的 */
const MAX_BYTES = 512 * 1024;

export function useWholeFile(
	/** 没有「全文」可言的（图片、命令、网址）不给 */
	path: string | undefined,
): string | null | undefined {
	const ctx = useTranscriptContext();
	const cwd = useThread(ctx.threadId, (s) => s.thread?.cwd);
	const at =
		path === undefined || /^[a-z]+:\/\//.test(path)
			? null
			: resolveLocalPath(path, cwd);
	const orb = at && !ctx.readOnly ? threadOrb(ctx.threadId) : null;
	const can = orb?.canPreview === true;
	const { data, isError } = useQuery({
		queryKey: ["read-whole", ctx.threadId, orb?.orbId, orb?.offline, at],
		queryFn: async ({ signal }) => {
			if (!orb || !at) return null;
			const { text, truncated } = await orbFileSource(orb.orbId, ctx.threadId, {
				offline: orb.offline,
			}).readText(at, MAX_BYTES, signal);
			return truncated ? null : text;
		},
		enabled: can,
		retry: false,
		staleTime: 10_000,
	});
	return !can || isError ? null : data;
}
