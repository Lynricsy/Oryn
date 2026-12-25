/**
 * 一组刚生成的恢复码（初始化页与设置 → 账户共用）：列表、复制与下载。明文只在内存里，服务端只存哈希，
 * 所以显示期间刷新、关页面、后退都先问一句。
 */
import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { downloadBlob } from "../lib/artifacts/download";
import { useUnsaved } from "../lib/leave-page";
import { CopyButton } from "./ui/CopyButton";
import { Button } from "./ui/primitives";

export function RecoveryCodeList({
	codes,
}: {
	codes: readonly string[];
}): ReactNode {
	useUnsaved(true);
	// 初始化页在应用壳之外，那里没有装全局的离开询问
	useEffect(() => {
		const ask = (e: BeforeUnloadEvent) => e.preventDefault();
		window.addEventListener("beforeunload", ask);
		return () => window.removeEventListener("beforeunload", ask);
	}, []);
	return (
		<ul className="grid grid-cols-2 gap-1.5 whitespace-nowrap font-mono text-xs">
			{codes.map((c) => (
				<li
					key={c}
					className="rounded-md bg-inset px-2 py-1 text-center tabular-nums"
				>
					{c}
				</li>
			))}
		</ul>
	);
}

/** 存下来的办法：复制，或下载成文本文件（带上是哪台服务器的）。 */
export function SaveRecoveryCodes({
	codes,
}: {
	codes: readonly string[];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex items-center gap-1">
			<CopyButton text={codes.join("\n")} label={t("common.copy")} />
			<Button
				size="sm"
				variant="ghost"
				icon="download"
				onClick={() =>
					downloadBlob(
						new Blob([`${window.location.origin}\n\n${codes.join("\n")}\n`], {
							type: "text/plain",
						}),
						"oryn-recovery-codes.txt",
					)
				}
			>
				{t("auth.downloadCodes")}
			</Button>
		</div>
	);
}
