/**
 * mock 的角色库（与控制面同形）：`GET characters`、`GET | DELETE characters/{id}`、`POST characters/{id}/restore`、
 * `GET character-jobs/{id}`、`POST character-jobs/{id}/cancel`、
 * `GET characters/{id}/versions`、`POST characters/{id}/versions/{version}/use`。换版、删除、恢复时用着它的 Bot 跟着变。
 */
import type { Schemas } from "../api/client";
import type { MockBots } from "./bots";

type Info = Schemas["CharacterInfo"];

interface Version {
	version: number;
	createdAt: number;
	/** 围巾的颜色：两版只差这一处 */
	scarf: string;
	head: string;
}
interface Entry {
	id: string;
	name: string;
	current: number;
	createdAt: number;
	updatedAt: number;
	deletedAt?: number;
	/** 删除那一刻正在用它的 Bot */
	wornBy: string[];
	versions: Version[];
}

const DAY_MS = 86_400_000;
const KEEP_MS = 30 * DAY_MS;
export const MOCK_CHARACTER_ID = "chr_00000000000000000000MCK001";

const OTTER_1 =
	"data:image/webp;base64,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";
const OTTER_2 =
	"data:image/webp;base64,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";

/** 一只几何形状拼的水獭：部件齐全，全是矢量。 */
function pack(name: string, v: Version) {
	const [fur, cream] = ["#8d6748", "#f3dfc2"];
	const arm = (x: number) => ({
		box: [x - 14, 160, 28, 60],
		svg: `<path d="M${x} 168V210" stroke="${fur}" stroke-width="20" stroke-linecap="round" fill="none"/>`,
		pivot: [x, 168],
		tip: [x, 206],
	});
	const eye = (x: number) => ({
		white: {
			box: [x - 11, 96, 22, 24],
			svg: `<ellipse cx="${x}" cy="108" rx="9" ry="10" fill="#fff"/>`,
			on: "head",
		},
		iris: {
			box: [x - 9, 98, 18, 20],
			svg: `<ellipse cx="${x}" cy="108" rx="6.500" ry="8" fill="#3a2a20"/><circle cx="${x - 2}" cy="105" r="2" fill="#fff"/>`,
			on: "head",
		},
		lash: {
			box: [x - 12, 94, 24, 12],
			svg: `<path d="M${x - 10} 103Q${x} 94 ${x + 10} 103" stroke="#3a2a20" stroke-width="2.200" fill="none"/>`,
			on: "head",
		},
		closed: {
			box: [x - 12, 106, 24, 12],
			svg: `<path d="M${x - 9} 110Q${x} 117 ${x + 9} 110" stroke="#3a2a20" stroke-width="2.200" fill="none"/>`,
			on: "head",
		},
	});
	const brow = (x: number) => ({
		box: [x - 9, 84, 18, 8],
		svg: `<path d="M${x - 6} 89Q${x} 85 ${x + 6} 89" stroke="${fur}" stroke-width="2" fill="none"/>`,
		on: "head",
	});
	const eyes = [eye(148), eye(192)];
	return {
		v: 2,
		name,
		rig: {
			neck: [170, 150],
			face: [170, 105],
			eyes: [
				[148, 116],
				[192, 116],
			],
			brows: [
				[148, 88],
				[192, 88],
			],
			mouth: [170, 128],
		},
		order: [
			"body",
			"@armsBack",
			"scarf",
			"skull",
			"@mouth",
			"@eyes",
			"@brows",
			"@desk",
			"@armsFront",
		],
		parts: {
			body: {
				box: [112, 140, 116, 90],
				svg: `<path d="M118 230C116 170 140 146 170 146S224 170 222 230Z" fill="${fur}"/><ellipse cx="170" cy="212" rx="30" ry="44" fill="${cream}"/>`,
			},
			scarf: {
				box: [124, 142, 92, 30],
				svg: `<rect x="128" y="146" width="84" height="18" rx="9" fill="${v.scarf}"/>`,
			},
			skull: {
				box: [96, 40, 148, 116],
				svg: `<circle cx="112" cy="66" r="13" fill="${fur}"/><circle cx="228" cy="66" r="13" fill="${fur}"/><ellipse cx="170" cy="98" rx="70" ry="54" fill="${fur}"/><ellipse cx="170" cy="124" rx="36" ry="24" fill="${cream}"/><ellipse cx="170" cy="114" rx="8" ry="5.500" fill="#3a2a20"/>`,
				on: "head",
			},
			"mouth:rest": {
				box: [160, 122, 20, 10],
				svg: '<path d="M163 125Q166.500 130 170 125Q173.500 130 177 125" stroke="#3a2a20" stroke-width="1.800" fill="none"/>',
				on: "head",
			},
			"armL:rest": arm(132),
			"armR:rest": arm(208),
			brow0: brow(148),
			brow1: brow(192),
			...Object.fromEntries(
				eyes.flatMap((e, i) =>
					Object.entries(e).map(([k, p]) => [`eye${i}:${k}`, p]),
				),
			),
		},
		avatar: { head: v.head },
	};
}

const json = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
const missing = () => json({ code: "not_found", message: "没有这个角色" }, 404);

const job = (
	id: string,
	name: string,
	state: Schemas["CharacterJob"]["state"],
	done: number,
): Schemas["CharacterJob"] => ({
	id,
	botId: "bot_primary",
	name,
	state,
	edit: false,
	done,
	total: 16,
	cost: { usd: done * 0.05, pictures: done },
	createdAt: Date.now() - 90_000,
	updatedAt: Date.now(),
});

export class MockCharacters {
	private readonly bots: Pick<MockBots, "wearers" | "wear">;
	private readonly entries: Entry[];

	constructor(bots: Pick<MockBots, "wearers" | "wear">, now = Date.now()) {
		this.bots = bots;
		this.entries = [
			{
				id: MOCK_CHARACTER_ID,
				name: "耳机水獭",
				current: 2,
				createdAt: now - 6 * DAY_MS,
				updatedAt: now - 2 * DAY_MS,
				wornBy: [],
				versions: [
					{
						version: 1,
						createdAt: now - 6 * DAY_MS,
						scarf: "#4f7f7a",
						head: OTTER_1,
					},
					{
						version: 2,
						createdAt: now - 2 * DAY_MS,
						scarf: "#b23b2e",
						head: OTTER_2,
					},
				],
			},
		];
	}

	/** 制作角色的几次活：在画、卡住、做好了。 */
	private readonly jobs: Schemas["CharacterJob"][] = [
		job("chj_01HZX3J9Q4W8E5R6T7Y8U9ABC1", "青瓷茶壶", "making", 7),
		{
			...job("chj_01HZX3J9Q4W8E5R6T7Y8U9ABC2", "夜班管理员", "stuck", 14),
			problems: ["hold", "cover"],
		},
		{
			...job("chj_01HZX3J9Q4W8E5R6T7Y8U9ABC3", "耳机水獭", "done", 3),
			edit: true,
			total: 3,
			characterId: MOCK_CHARACTER_ID,
			version: 2,
			cost: { usd: 0.152, pictures: 3 },
		},
	];

	handle(p: string, m: string, query: URLSearchParams): Response | null {
		const making = /^character-jobs\/([^/]+)(\/cancel)?$/.exec(p);
		if (making) {
			const j = this.jobs.find((x) => x.id === making[1]);
			if (!j) return missing();
			if (making[2]) j.state = "cancelled";
			return json(j);
		}
		if (p === "characters" && m === "GET")
			return json({
				characters: this.entries
					.filter(
						(e) =>
							(e.deletedAt !== undefined) === (query.get("deleted") === "true"),
					)
					.map((e) => this.info(e)),
			});
		const hit = /^characters\/([^/]+)(?:\/(.+))?$/.exec(p);
		if (!hit) return null;
		const e = this.entries.find((x) => x.id === hit[1]);
		const now = Date.now();
		if (!e) return missing();
		const rest = hit[2] ?? "";
		if (rest === "" && m === "GET")
			return json({
				character: this.info(e),
				pack: pack(
					e.name,
					e.versions.find((v) => String(v.version) === query.get("version")) ??
						this.current(e),
				),
			});
		if (rest === "" && m === "DELETE") {
			if (e.deletedAt === undefined) {
				e.wornBy = this.bots.wearers(e.id);
				e.deletedAt = now;
				for (const b of e.wornBy) this.bots.wear(b, {});
			}
			return json(this.info(e));
		}
		if (rest === "restore" && m === "POST") {
			e.deletedAt = undefined;
			for (const b of e.wornBy) this.bots.wear(b, this.look(e), true);
			e.wornBy = [];
			return json(this.info(e));
		}
		if (rest === "versions" && m === "GET")
			return json({
				versions: e.versions.toReversed().map((v) => ({
					version: v.version,
					createdAt: v.createdAt,
					avatar: { head: v.head },
				})),
			});
		const use = /^versions\/(\d+)\/use$/.exec(rest);
		if (use && m === "POST") {
			const version = Number(use[1]);
			if (
				e.deletedAt !== undefined ||
				!e.versions.some((v) => v.version === version)
			)
				return missing();
			e.current = version;
			e.updatedAt = now;
			for (const b of this.bots.wearers(e.id)) this.bots.wear(b, this.look(e));
			return json(this.info(e));
		}
		return null;
	}

	/** 换上这个角色后身份里的头像；没有或已删除时是 null。 */
	wearable(id: string) {
		const e = this.entries.find((x) => x.id === id);
		return e && e.deletedAt === undefined ? this.look(e) : null;
	}

	private current(e: Entry): Version {
		const v = e.versions.find((x) => x.version === e.current);
		if (!v) throw new Error("没有这一版");
		return v;
	}

	private look(e: Entry) {
		return { avatarCharacter: e.id, avatarImage: this.current(e).head };
	}

	private info(e: Entry): Info {
		return {
			id: e.id,
			name: e.name,
			version: e.current,
			avatar: { head: this.current(e).head },
			wornBy: this.bots.wearers(e.id),
			createdAt: e.createdAt,
			updatedAt: e.updatedAt,
			...(e.deletedAt === undefined
				? {}
				: { deletedAt: e.deletedAt, purgeAt: e.deletedAt + KEEP_MS }),
		};
	}
}
