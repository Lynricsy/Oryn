/**
 * mock 的角色库（与控制面同形）：`GET characters`、`POST characters/import`、`GET | DELETE characters/{id}`、`POST characters/{id}/restore`、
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
/** 选中的茶壶草稿，制作中的卡片用。 */
const POT_DRAFT =
	"data:image/webp;base64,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";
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
		{
			...job("chj_01HZX3J9Q4W8E5R6T7Y8U9ABC1", "青瓷茶壶", "making", 7),
			picture: POT_DRAFT,
		},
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

	private imports = 0;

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
		if (p === "characters/import" && m === "POST") {
			// 单数次成功、双数次报不合格，两种样子都看得到
			if (++this.imports % 2 === 0)
				return json(
					{
						code: "bad_character",
						message: 'image "face.webp" is not in the zip',
					},
					400,
				);
			const now = Date.now();
			const e: Entry = {
				id: `chr_01HZX3J9Q4W8E5R6T7Y8U9AD${String(this.imports).padStart(2, "0")}`,
				name: "导入的水獭",
				current: 1,
				createdAt: now,
				updatedAt: now,
				wornBy: [],
				versions: [
					{ version: 1, createdAt: now, scarf: "#4f7f7a", head: OTTER_1 },
				],
			};
			this.entries.push(e);
			return json(this.info(e));
		}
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
