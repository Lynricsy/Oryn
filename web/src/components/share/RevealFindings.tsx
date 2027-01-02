/**
 * 公开密钥原文前的最后一步：名单排在最前，只写是哪些密钥、在哪里，不带值；公开的按钮跟在名单下面，
 * 不占刚才「创建链接」的位置。名单露出来 {@link SETTLE_MS} 以后才接点击，焦点落在名单上，连按回车也公开不了。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ShareScan } from "../../api/share-queries";
import { scrollerOf } from "../../lib/use-expand";
import { Button } from "../ui/primitives";
import { useSettled } from "../ui/twice";
import { type FindingSource, findingKey, ScanFindings } from "./ScanFindings";

/** 期间又出现新的密钥时服务端只列新增的，令牌却连同之前那些一起公开：名单也要合起来，新的在前。 */
export function mergeScan(prev: ShareScan | null, next: ShareScan): ShareScan {
	if (!prev) return next;
	const rows = new Map(next.findings.map((f) => [findingKey(f), f]));
	for (const f of prev.findings) {
		const same = rows.get(findingKey(f));
		rows.set(
			findingKey(f),
			same ? { ...same, count: same.count + f.count } : f,
		);
	}
	return {
		...next,
		findings: [...rows.values()],
		truncated: prev.truncated || next.truncated,
	};
}

/** 看不全时滚到最近的滚动区顶上；不用 `scrollIntoView`，那会连页面外壳一起滚。 */
function bringUp(el: HTMLElement) {
	const box = scrollerOf(el);
	if (!box) return;
	const at = el.getBoundingClientRect();
	const view = box.getBoundingClientRect();
	if (at.top < view.top || at.bottom > view.bottom)
		box.scrollTop += at.top - view.top - 8;
}

export function RevealFindings({
	source,
	scan,
	pending,
	onKeep,
	onReveal,
}: {
	source: FindingSource;
	scan: ShareScan;
	pending: boolean;
	onKeep: () => void;
	onReveal: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const root = useRef<HTMLDivElement>(null);
	const [seen, setSeen] = useState<ShareScan | null>(null);
	const ready = useSettled(seen === scan ? scan : null);
	useEffect(() => {
		const el = root.current;
		const row = el?.querySelector("li");
		if (!el || !row) return;
		el.focus({ preventScroll: true });
		bringUp(el);
		const io = new IntersectionObserver(
			(list) => {
				if (list.some((e) => e.intersectionRatio >= 0.9)) setSeen(scan);
			},
			{ threshold: 0.9 },
		);
		io.observe(row);
		return () => io.disconnect();
	}, [scan]);
	const count = scan.findings.reduce((n, f) => n + f.count, 0);
	const n = scan.truncated ? `${count}+` : `${count}`;
	return (
		<div
			ref={root}
			tabIndex={-1}
			className="flex flex-col gap-2 outline-none"
			data-testid="share-reveal"
		>
			<ScanFindings
				source={source}
				scan={scan}
				namesOnly
				title={t("share.reveal.title", { count, n })}
				hint={t("share.reveal.hint")}
			/>
			{/* 手机上和底栏一样高的两格，放不下就上下两行 */}
			<div className="float-pair flex flex-wrap justify-end gap-2 max-sm:gap-3">
				<Button size="sm" disabled={pending} onClick={onKeep}>
					{t("share.reveal.keep")}
				</Button>
				<Button
					size="sm"
					variant="danger"
					pending={pending}
					disabled={!ready}
					onClick={onReveal}
				>
					{t("share.reveal.confirm", { count, n })}
				</Button>
			</div>
		</div>
	);
}
