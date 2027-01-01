/**
 * mock 后端「做完的活」：`thread-results` 与 `threads/{id}/result`，口径同 orynd（协议「做完的活」）。`MockServer.handleFetch` 调
 * `handle`，不归这里的请求返回 null。`localStorage["oryn.mock.done"]` 放进做完没看的线程：`many` 几十条，`long` 其中一块三十多件、跨三天，`edge` 结论特别长、
 * 没留结论、没说话就停下。
 */

import type { Schemas, Thread } from "../api/client";
import { M44_IDS, projects, spaces } from "./fixtures";
import { addDoneNote } from "./notify";

type Result = Schemas["ThreadResult"];
type Detail = Schemas["ThreadResultDetail"];
type File = Schemas["ThreadResultFile"];

const MIN = 60_000;

interface Row {
	/** 清单里先没有结论：`late` 等 `release()` 才到，`never` 一直没有 */
	missing?: "late" | "never";
	/** 完成通知的正文；`old` 是上一轮留下的那条 */
	note?: string;
	old?: boolean;
	from: "own" | "iter" | "release" | "researcher";
	role: string;
	title: string;
	say: string;
	/** 几分钟前做完 */
	ago: number;
	/** 改了几个文件、增、减；没有就是取不到改动 */
	diff?: [number, number, number];
	paths?: string[];
	/** 全文里结论后面的部分 */
	more?: string;
	pr?: Partial<Schemas["ThreadPull"]> & { number: number };
	/** 换人查：由谁，还有哪几处没谈拢 */
	check?: { by: string; open?: string[] };
	stopped?: boolean;
	core?: boolean;
}

const ROWS: Row[] = [
	{
		from: "own",
		role: "Mare",
		title: "🧭 SCROLL: 侧栏线程多了以后滚动卡顿",
		say: "慢在每来一条消息都重算全部分组。改成只算变了的那组，1000 条线程从 380ms 降到 21ms。",
		ago: 6,
		diff: [9, 214, 87],
		paths: [
			"web/src/lib/thread-groups.ts",
			"web/src/lib/thread-groups.test.ts",
			"web/src/components/layout/ThreadsPane.tsx",
			"web/src/state/stores.ts",
			"web/src/state/index-diff.ts",
			"web/src/state/index-diff.test.ts",
			"web/src/components/layout/ThreadRow.tsx",
			"web/e2e/perf/sidebar.e2e.ts",
			"docs/design/sidebar-groups.md",
		],
		more: `\n\n|线程数|以前|现在|\n|---|---|---|\n|100|41ms|6ms|\n|1000|380ms|21ms|\n\n- 置顶、静音、归档三种变化会换组，各补了一条用例。\n- 排序规则没动，侧栏的样子和以前一样。\n- \`index.patch\` 一次带几十条时合成一次更新，不再一条一次。\n\n没做的：项目折叠状态仍在每次渲染时读本地存储，实测不到 1ms，先不动。`,
		pr: { number: 812, title: "侧栏只重算变了的分组" },
		check: {
			by: "Nahida",
			open: ["置顶的线程换组时没重算", "用例没盖住同时归档两条"],
		},
	},
	{
		from: "own",
		role: "Hyacinthia",
		title: "📦 DEPS: 升级 vite 和 playwright",
		say: "两个都升好了。playwright 换了 WebKit 版本，两条截图用例的基准图要重拍。",
		ago: 38,
		diff: [4, 46, 41],
		pr: { number: 809, checks: "failure" },
	},
	{
		from: "own",
		role: "Cyrene",
		title: "🎨 ICON: 给 Box 画一套状态图标",
		say: "画了运行、停止、部署中、出错四个，深色浅色都看过，16 像素下也分得清。",
		ago: 95,
		diff: [6, 132, 0],
	},
	{
		from: "own",
		role: "Nahida",
		title: "🔍 SAFARI: 查一下复制没反应的原因",
		say: "Safari 只认用户点下去那一刻的剪贴板写入，我们等接口返回后才写，所以没反应。没有改代码，给了两种改法。",
		ago: 160,
		diff: [0, 0, 0],
	},
	...(
		[
			[
				"Mare",
				"🔐 TRUST: 外人写的 issue 默认不给密钥",
				"规则不写档位时按外部处理，开线程前能看到是谁写的。",
				12,
				[14, 612, 97],
				801,
				"merged",
			],
			[
				"Nahida",
				"🧾 CARD: 删整个工作区的审批写清目录和机器",
				"卡上先写目录名和哪台机器，命令按 shell 上色，点两次才删。",
				21,
				[15, 517, 27],
				780,
				"merged",
			],
			[
				"Cyrene",
				"🗂️ RAIL: 文件面板记住滚到哪",
				"切走再回来停在原来的位置，线程之间各记各的。",
				33,
				[5, 88, 12],
				806,
				"open",
			],
			[
				"Cyrene",
				"🎛️ MODAL: 弹窗样板第 5 版",
				"手机弹窗四周留 8 的缝，拐角按屏幕曲线量过，六种都能点。",
				47,
				undefined,
				0,
				"",
			],
			[
				"Mare",
				"⚡ QUOTA: 反代额度放进用量页",
				"几个账号各一行，写已用多少和几点恢复；反代没配好时说缺哪一项。",
				58,
				[22, 1204, 180],
				687,
				"merged",
			],
			[
				"Hyacinthia",
				"📝 DOCS: 协议文档补上额度那节",
				"照代码写的，字段和错误码逐个对过。",
				66,
				[2, 74, 3],
				690,
				"merged",
			],
			[
				"Cyrene",
				"🧹 CLEAN: 仓库页能清理合并过的分支",
				"能清的列成一张名单，默认勾好；有线程在用的不列。删过的 30 天内能恢复。",
				84,
				[31, 2210, 64],
				681,
				"merged",
			],
			[
				"Nahida",
				"🐛 NIGHT: 统计页用例零点前后必红",
				"用例拿真实时间算昨天，改成固定在白天。",
				102,
				[1, 8, 12],
				781,
				"merged",
			],
			[
				"Mare",
				"🧠 FORGET: 遗忘时正在复制的副本也要清",
				"复制和遗忘抢到一起时会漏一份。两边放进同一个事务，压了 5000 次没再出现。",
				131,
				[7, 342, 58],
				731,
				"merged",
			],
			[
				"Cyrene",
				"📎 DROP: 拖多个文件时顺序不乱",
				"按选中的先后排，和系统一致。",
				148,
				[3, 41, 9],
				799,
				"open",
			],
			[
				"Cyrene",
				"🧩 TOOLS: 工具卡重新分轻重",
				"读文件、搜索收成一行，改动和命令保留卡片。给了三版，推荐第二版。",
				170,
				undefined,
				0,
				"",
			],
			[
				"Nahida",
				"🛰️ RUNNER: 断线重连后接着收日志",
				"重连时从上次的位置接着要，不再重发整段。在真机上拔过三次网。",
				205,
				[8, 266, 71],
				794,
				"merged",
			],
			[
				"Hyacinthia",
				"🏷️ I18N: 英文里漏翻的 14 处",
				"都补上了，顺手统一了 runner 的大小写。",
				231,
				[2, 28, 28],
				788,
				"merged",
			],
			[
				"Mare",
				"🧪 FLAKE: 右侧栏动效用例偶发失败",
				"没能稳定复现，跑了 200 遍红了 1 遍。加了更细的日志，先没改逻辑。",
				262,
				[1, 19, 2],
				0,
				"",
			],
		] as const
	).map(
		([role, title, say, ago, diff, pr, state]): Row => ({
			from: "iter",
			role,
			title,
			say,
			ago,
			...(diff ? { diff: [...diff] } : {}),
			...(pr ? { pr: { number: pr, state: state as "open" | "merged" } } : {}),
			...(title.includes("TRUST") ? { check: { by: "Nahida" } } : {}),
			...(title.includes("FORGET") ? { core: true } : {}),
		}),
	),
	...(
		[
			[
				"Cyrene",
				"📱 IOS: 在 main 上补跑一轮",
				"编译、验包、冒烟、下载、折叠屏都过了，用时 47 分钟。",
				17,
				[0, 0, 0],
			],
			[
				"Mare",
				"📋 NOTES: 写 0.5.1 的更新说明",
				"按主人看得懂的说法写了 12 条，三条要配图，图也截好了。",
				52,
				[3, 96, 4],
			],
			[
				"Nahida",
				"🔁 MIGR: 在正式库的副本上试迁移",
				"0207 在 3.1 GB 的副本上跑了 0.4 秒，降回去再升上来数据一致。",
				76,
				[0, 0, 0],
			],
			[
				"Cyrene",
				"🪟 WIN: 安装包签名过期提醒",
				"证书还剩 41 天，发版检查里加了一项，少于 30 天就停下。",
				119,
				[2, 37, 1],
			],
			[
				"Hyacinthia",
				"🧊 CACHE: 清掉旧的构建缓存",
				"腾出 18 GB，没动正在用的。",
				187,
				undefined,
			],
			[
				"Mare",
				"🚦 GATE: 发版前核对镜像大小",
				"跑到一半停下了，arm64 那份还没比。",
				240,
				[1, 22, 0],
			],
		] as const
	).map(
		([role, title, say, ago, diff]): Row => ({
			from: "release",
			role,
			title,
			say,
			ago,
			...(diff ? { diff: [...diff] } : {}),
			...(title.includes("GATE") ? { stopped: true } : {}),
		}),
	),
	...(
		[
			[
				"Mare",
				"📚 SSE: 几家怎么断线续传",
				"五家里三家带游标续传，两家整段重来。列了对照和各自的坑。",
				29,
			],
			[
				"Nahida",
				"📊 PRICE: 缓存命中怎么计费",
				"命中按一折，写入加价四分之一；我们的提示词前缀命中率大约 82%。",
				90,
			],
			[
				"Mare",
				"🗞️ WEEKLY: 本周值得看的更新",
				"挑了 7 条，两条和我们有关：新的折叠屏接口、WebKit 修了弹窗滚动。",
				143,
			],
			[
				"Nahida",
				"🔭 CDP: 无头浏览器省内存的办法",
				"关掉三项后台服务能省大约 30%，代价是后台标签页不再刷新。",
				300,
			],
		] as const
	).map(
		([role, title, say, ago]): Row => ({
			from: "researcher",
			role,
			title,
			say,
			ago,
			diff: [0, 0, 0],
		}),
	),
];

const LONG_SAID: [string, string][] = [
	["🧷 PIN: 置顶的线程换设备后顺序不变", "顺序跟着账号存，两台设备实测一致。"],
	["🔔 BELL: 同一件事不再响两次", "手机和电脑都在时只在电脑上响。"],
	[
		"🪪 NAME: role 改名后旧消息也跟着变",
		"旧消息存的是 role 编号，显示时取现在的名字。",
	],
	["📐 WRAP: 长路径在手机上不撑破", "从斜杠处断行，复制出来还是一整段。"],
	["🧵 FORK: 派生线程带上原来的附件", "附件按引用带过去，没有多占空间。"],
	["🌙 DARK: 深色下代码块的边看不清", "加深一档底色，描了一圈细边。"],
	["⏱️ CRON: 错过的定时补跑一次", "停机期间错过几次也只补最近一次。"],
];

/** 一块三十多件，跨三天。 */
const LONG: Row[] = Array.from({ length: 22 }, (_, i): Row => {
	const [title, say] = LONG_SAID[i % LONG_SAID.length] as [string, string];
	return {
		from: "iter",
		role: ["Mare", "Cyrene", "Nahida", "Hyacinthia"][i % 4] as string,
		title,
		say,
		ago: 9 * 60 + i * 130,
		diff: [1 + (i % 7), 18 + i * 9, (i * 5) % 40],
	};
});

/** 不寻常的几种：结论特别长、没留结论、没说话就停下。 */
const EDGE: Row[] = [
	{
		from: "own",
		role: "Mare",
		title: "📖 AUDIT: 把提问、审批、通知三条路径从头核对一遍",
		say: "三条路径都走通了，发现 4 处和文档不一致，改了 3 处，剩下 1 处要你定。",
		ago: 4,
		diff: [3, 64, 20],
		more: Array.from(
			{ length: 9 },
			(_, i) =>
				`\n\n### ${i + 1}. ${["网页作答", "通知按钮", "锁屏", "Telegram", "重启之后", "断网重连", "两台设备同时答", "过期", "撤回"][i]}\n\n从点下去到 agent 收到逐步看过，真跑了 20 次，没有丢也没有重复。慢网下按钮会转圈，直到服务端回了才打勾；超过 20 秒没有回音时写明「不知道收到没有」，不会假装成功。\n\n- 相关代码在 \`internal/threads/uideliver.go\`，用例盖住了正常、超时和进程退出三种。\n- 和文档不一致的地方已经按代码改了文档。`,
		).join(""),
	},
	{
		from: "own",
		role: "Nahida",
		title: "🧯 TIDY: 清理没人用的导出",
		say: "",
		ago: 12,
		diff: [5, 0, 143],
	},
	{
		from: "own",
		role: "Cyrene",
		title: "🖼️ SHOT: 重拍发版说明的配图",
		say: "",
		ago: 20,
		stopped: true,
	},
];

/** 没有结论的几种：还在路上的、认不出归属的、连通知都没有的、没吭声就结束而通知还是上一轮的。 */
const LATE: Row[] = [
	{
		from: "own",
		role: "Mare",
		title: "⚡ CACHE: 线程列表的接口加缓存",
		say: "列表接口加了两层缓存，命中时 4 毫秒返回；改名、归档和新消息都会让它失效，重启后从库里重建，不会读到旧的。",
		missing: "late",
		ago: 0.03,
		diff: [4, 86, 12],
	},
	{
		from: "own",
		role: "Cyrene",
		title: "🧪 TEST: 三条偶发失败的用例改稳",
		say: "三条都改成等事件，不再等时间；各跑 200 次没有再红。",
		note: "三条都改成等事件，不再等时间；各跑 200 次没有再红。",
		missing: "never",
		ago: 34,
	},
	{
		from: "own",
		role: "Nahida",
		title: "📦 DEPS: 升级编辑器组件",
		say: "",
		missing: "never",
		ago: 52,
	},
	{
		from: "iter",
		role: "Hyacinthia",
		title: "🎛️ MENU: 手机长按菜单收短",
		say: "手机长按菜单从 11 项收到 6 项，其余放进「更多」；归档和删除仍在最后，红字不变，横屏也放得下，键盘弹出时菜单会自己让开。",
		note: "手机长按菜单从 11 项收到 6 项。",
		missing: "late",
		ago: 41,
		diff: [3, 40, 28],
	},
	{
		from: "iter",
		role: "Nahida",
		title: "🧭 ROUTE: 旧链接都转到新地址",
		say: "旧链接都转到新地址了，查过 46 个入口，没有漏的；外面收藏的老地址也还能打开。",
		missing: "late",
		ago: 45,
		diff: [2, 31, 9],
	},
	{
		from: "release",
		role: "Cyrene",
		title: "🚦 GATE: 合并前多跑一遍冒烟",
		say: "",
		missing: "late",
		stopped: true,
		ago: 47,
		diff: [1, 6, 2],
	},
	{
		from: "iter",
		role: "Mare",
		title: "🩺 WATCH: 每小时看一眼构建",
		say: "",
		note: "上一轮说的话",
		old: true,
		missing: "never",
		ago: 58,
	},
];

const SPACE = {
	iter: "spc_01JD0000000000000000ITER01",
	release: "spc_01JD0000000000000000RE1EA5",
};

const PATHS = [
	"internal/threads/service.go",
	"internal/threads/service_test.go",
	"internal/api/threads.go",
	"web/src/components/thread/ThreadHeader.tsx",
	"web/src/lib/inbox.ts",
	"web/src/i18n/locales/zh-CN.json",
	"web/src/i18n/locales/en.json",
	"docs/protocol.md",
];

/** 把合计摊到各个文件上，第一个最多。 */
function filesOf(row: Row): File[] {
	const [n, add, del] = row.diff ?? [0, 0, 0];
	const share = (total: number, i: number) =>
		i === n - 1
			? total - share0(total, n - 1)
			: Math.floor((total * 2 * (n - i)) / (n * (n + 1)));
	const share0 = (total: number, k: number): number =>
		Array.from({ length: k }, (_, i) =>
			Math.floor((total * 2 * (n - i)) / (n * (n + 1))),
		).reduce((a, b) => a + b, 0);
	return Array.from({ length: n }, (_, i) => {
		const path =
			row.paths?.[i] ??
			(i < PATHS.length
				? (PATHS[i] as string)
				: `web/src/components/part-${i}.tsx`);
		const gone = share(del, i);
		return {
			path,
			status: gone === 0 ? "added" : "modified",
			additions: share(add, i),
			deletions: gone,
			binary: false,
			...(row.core && i === n - 1 ? { mount: "oryn-core" } : {}),
		};
	});
}

interface Host {
	addSpace(s: Schemas["Space"]): void;
	setFace(role: string, face: Schemas["AvatarIdentity"]): void;
	changed(threadId: string): void;
}

export class MockThreadResults {
	private readonly results = new Map<string, Result>();
	private readonly details = new Map<string, Detail>();
	private readonly checks = new Map<string, Schemas["ThreadCheck"][]>();
	private readonly threads: Map<string, Thread>;
	private readonly host: Host;
	private late: Result[] = [];
	private resending = false;

	constructor(threads: Map<string, Thread>, host: Host) {
		this.threads = threads;
		this.host = host;
		const scene =
			typeof localStorage === "undefined"
				? null
				: localStorage.getItem("oryn.mock.done");
		const rows = {
			many: ROWS,
			long: [...ROWS, ...LONG],
			edge: EDGE,
			late: LATE,
		}[scene ?? ""];
		if (rows) this.seed(rows, host);
	}

	/** 对话文件整份重发：结论暂时取不到，`release()` 以后再出来。 */
	withdraw(): void {
		this.resending = true;
		this.late.push(...this.results.values());
		this.results.clear();
		for (const r of this.late) this.host.changed(r.threadId);
	}

	/** 还在路上的结论到了。 */
	release(): void {
		this.resending = false;
		for (const r of this.late.splice(0)) {
			this.results.set(r.threadId, r);
			this.host.changed(r.threadId);
		}
	}

	private seed(rows: readonly Row[], { addSpace, setFace }: Host) {
		setFace("Nahida", { avatarIcon: "🌿" });
		const now = Date.now();
		const base = spaces[0] as Schemas["Space"];
		addSpace({
			...base,
			id: SPACE.iter,
			name: "Oryn借鉴、迭代",
			icon: "🪄",
			threadId: "T-0193a1b2-0000-7000-8000-00000000d001",
		});
		addSpace({
			...base,
			id: SPACE.release,
			name: "发版与回归",
			icon: "🚀",
			threadId: "T-0193a1b2-0000-7000-8000-00000000d002",
		});
		rows.forEach((r, i) => {
			const id = `T-0193a1b2-0000-7000-8000-0000000d1${String(i).padStart(3, "0")}`;
			const at = now - r.ago * MIN;
			this.threads.set(id, {
				id,
				title: r.title,
				titleSource: "auto",
				state: "idle",
				stateChangedAt: at,
				pinned: false,
				labels: [],
				unread: true,
				createdAt: at - 40 * MIN,
				updatedAt: at,
				lastMessageAt: at,
				lastPromptAt: at - (r.ago < 1 ? 1 : 30) * MIN,
				projectId: projects[0]?.id,
				modelRole: r.role,
				orbId: "orb-01jcz8m3w4x5y6z7a8b9c0d1f2",
				...(r.from === "iter" ? { spaceId: SPACE.iter } : {}),
				...(r.from === "release" ? { spaceId: SPACE.release } : {}),
				...(r.from === "researcher"
					? { originBotId: M44_IDS.researcher, projectId: undefined }
					: {}),
				...(r.pr
					? {
							pulls: [
								{
									repo: "Lynricsy/Oryn",
									title: r.title.replace(/^.*?: /, ""),
									state: "open",
									draft: false,
									url: `https://github.com/Lynricsy/Oryn/pull/${r.pr.number}`,
									checks: "success",
									listening: true,
									...r.pr,
								} satisfies Schemas["ThreadPull"],
							],
						}
					: {}),
				...(r.check
					? {
							review: {
								enabled: true,
								state: r.check.open ? "accepted" : "passed",
								backs: r.check.open ? 2 : 0,
								items: r.check.open?.length ?? 0,
								role: r.check.by,
								changedAt: at,
							},
						}
					: {}),
			} as Thread);
			if (r.check)
				this.checks.set(id, [
					{
						id: `chk_${i}`,
						threadId: id,
						state: r.check.open ? "failed" : "passed",
						role: r.check.by,
						costUsd: 0.31,
						createdAt: at - 4 * MIN,
						finishedAt: at,
						cycle: 1,
						verdict: {
							pass: !r.check.open,
							summary: r.check.open ? "还有两处" : "没问题",
							checked: [],
							items: (r.check.open ?? []).map((title, k) => ({
								title,
								detail: "",
								path: r.paths?.[k] ?? "web/src/lib/inbox.ts",
								line: 40 + k * 31,
							})),
						},
					} as Schemas["ThreadCheck"],
				]);
			const outcome = r.stopped ? "stopped" : "completed";
			const changes = r.diff && {
				files: r.diff[0],
				additions: r.diff[1],
				deletions: r.diff[2],
			};
			const rest = { changesPending: false, ...(changes ? { changes } : {}) };
			if (r.note) addDoneNote(id, r.note, r.old ? at - 60 * MIN : at);
			const result: Result = {
				threadId: id,
				outcome,
				finishedAt: at,
				excerpt: r.say,
				...rest,
			};
			if (!r.missing) this.results.set(id, result);
			else if (r.missing === "late") this.late.push(result);
			if (r.missing === "never" && !r.say) return;
			this.details.set(id, {
				threadId: id,
				outcome,
				// 没有记录的从对话里现取，不知道几时做完
				...(r.missing === "never" ? {} : { finishedAt: at }),
				replies: [
					{ entryId: `e${i}`, text: r.say + (r.more ?? ""), supplement: false },
				],
				...rest,
				...(changes
					? { files: filesOf(r), range: { from: `u${i}a`, to: `u${i}b` } }
					: {}),
			});
		});
	}

	/** 某个文件在这次活动首尾的差别（`git/snapshot-diff` 带 `from` 的），按清单里的增减行数编一段。 */
	diffOf({ pathname, searchParams: query }: URL): Response | null {
		if (!/\/git\/snapshot-diff$/.test(pathname) || !query.has("from"))
			return null;
		const path = query.get("path") ?? "";
		const d = this.details.get(query.get("thread") ?? "");
		const f = d?.files?.find(
			(x) => x.path === path && (x.mount ?? null) === query.get("mount"),
		);
		if (!f || d?.range?.to !== query.get("turn"))
			return Response.json({
				available: false,
				reason: "missing",
			} satisfies Schemas["GitSnapshotDiff"]);
		const [add, del] = [f.additions ?? 0, f.deletions ?? 0];
		const line = (i: number) =>
			`\tconst part${i} = groupOf(threads[${i}], known);`;
		const patch = [
			`--- a/${path}`,
			`+++ b/${path}`,
			`@@ -12,${del + 2} +12,${add + 2} @@`,
			" export function regroup(threads: readonly Thread[]) {",
			...Array.from({ length: del }, (_, i) => `-${line(i)}`),
			...Array.from({ length: add }, (_, i) => `+${line(i + del)}`),
			" }",
		].join("\n");
		return Response.json({
			available: true,
			diff: { path, kind: "text", patch, truncated: false },
		} satisfies Schemas["GitSnapshotDiff"]);
	}

	/** `p` 是去掉 `/api/v1/` 的路径。 */
	handle(p: string, method: string): Response | null {
		if (method !== "GET") return null;
		if (p === "thread-results")
			return Response.json({
				results: [...this.results.values()]
					.filter((r) => {
						const t = this.threads.get(r.threadId);
						return t?.state === "idle" && t.unread && !t.archivedAt;
					})
					.sort((a, b) => b.finishedAt - a.finishedAt),
			});
		const checks = /^threads\/([^/]+)\/checks$/.exec(p)?.[1];
		if (checks && this.checks.has(checks))
			return Response.json({ checks: this.checks.get(checks) });
		const id = /^threads\/([^/]+)\/result$/.exec(p)?.[1];
		if (!id) return null;
		const detail = this.details.get(id);
		return detail && !this.resending
			? Response.json(detail)
			: Response.json(
					{ code: "no_result", message: "no_result" },
					{ status: 404 },
				);
	}
}
