/** 自带的角色：白狐、赤狐、猫头鹰、雪鸮、橘猫、黑猫。同一种动物共用画稿，只换颜色。 */
import type { Character, CharacterPack, Paint } from "./format";

type Colors = Readonly<Record<string, Paint>>;

const SC = { sc1: "#1d8a97", sc2: "#126874" };
const scarf =
	'<path d="M118 150C134 164 206 164 222 150C226 158 224 166 219 171C200 182 140 182 121 171C116 166 114 158 118 150Z" fill="$sc1"/><path d="M121 163C140 174 200 174 219 163" stroke="$sc2" stroke-width="2.4" fill="none" stroke-linecap="round"/><path d="M190 172C198 184 200 196 199 206H179C181 194 180 184 176 176Z" fill="$sc1"/><path d="M179.5 200H199.5V206H179Z" fill="$sc2"/>';
const body = (a: string, b: string) =>
	`<path d="M108 206C106 164 132 140 170 140C208 140 234 164 232 206Z" fill="${a}"/><path d="M140 206C140 176 152 158 170 158C188 158 200 176 200 206Z" fill="${b}"/>`;
const bust = (c: string) =>
	`<path d="M112 200C112 164 136 146 170 146C204 146 228 164 228 200Z" fill="${c}"/>`;
const blush = (x1: number, x2: number, y: number, c: string, o: number) =>
	`<ellipse cx="${x1}" cy="${y}" rx="10" ry="5.6" fill="${c}" opacity="${o}"/><ellipse cx="${x2}" cy="${y}" rx="10" ry="5.6" fill="${c}" opacity="${o}"/>`;

const fox = (name: string, colors: Colors): CharacterPack => ({
	v: 1,
	name,
	colors: { ...colors, ...SC },
	parts: [
		{
			id: "tail",
			on: "body",
			layer: "back",
			pivot: [214, 206],
			idle: "sway",
			svg: '<path d="M214 206C262 208 304 178 304 132C304 104 290 84 268 76C274 98 262 114 246 128C226 146 212 168 208 206Z" fill="$c1"/><path d="M268 76C290 84 304 104 304 132C304 138 303 144 301.5 149C294 134 280 124 262 117C270 105 273 92 268 76Z" fill="$tip"/><path d="M246 190C268 178 282 162 286 144" stroke="$c2" stroke-width="4" fill="none" stroke-linecap="round"/>',
		},
		{
			id: "torso",
			on: "body",
			svg:
				body("$c1", "$c0") +
				scarf +
				'<path d="M170 163C171.6 169.300 172.700 170.400 179 172C172.700 173.600 171.600 174.700 170 181C168.400 174.700 167.300 173.600 161 172C167.300 170.400 168.400 169.300 170 163Z" fill="#ffe3a1"/>',
		},
		{
			id: "earL",
			on: "head",
			pivot: [130, 62],
			idle: "twitch",
			svg: '<path d="M107 82C94 50 95 20 107 9C127 13 149 32 156 52Z" fill="$c1"/><path d="M113 71C106 48 106 30 111 23C123 28 137 41 142 53Z" fill="$in"/><path d="M99 34C99 21 102 13 107 9C115 11 123 15 130 21C118 22 107 26 99 34Z" fill="$tip"/>',
		},
		{
			id: "earR",
			on: "head",
			pivot: [210, 62],
			idle: "twitch",
			svg: '<path d="M233 82C246 50 245 20 233 9C213 13 191 32 184 52Z" fill="$c1"/><path d="M227 71C234 48 234 30 229 23C217 28 203 41 198 53Z" fill="$in"/><path d="M241 34C241 21 238 13 233 9C225 11 217 15 210 21C222 22 233 26 241 34Z" fill="$tip"/>',
		},
		{
			id: "skull",
			on: "head",
			svg:
				'<path d="M170 34C208 34 238 57 240 92C241 101 247 107 256 111C247 114 241 117 236 124C225 141 200 150 170 150C140 150 115 141 104 124C99 117 93 114 84 111C93 107 99 101 100 92C102 57 132 34 170 34Z" fill="$c1"/><path d="M100 101C118 88 145 92 157 110C163 119 177 119 183 110C195 92 222 88 240 101C242 105 248 108 256 111C247 114 241 117 236 124C225 141 200 150 170 150C140 150 115 141 104 124C99 117 93 114 84 111C92 108 98 105 100 101Z" fill="$c0"/><path d="M132 42C142 34 158 30 171 31C164 37 161 43 161 50C168 42 178 38 190 39C184 44 181 49 181 57C187 51 196 48 206 50C196 57 190 65 189 74C180 66 172 63 164 64C154 60 142 53 132 42Z" fill="$c2"/>' +
				blush(119, 221, 121, "#f2a6ad", 0.62) +
				'<path d="M164 116C164 113 176 113 176 116C176 119 172 122 170 122C168 122 164 119 164 116Z" fill="#26303f"/>',
		},
	],
	face: {
		eyes: [
			[138, 101],
			[202, 101],
		],
		eye: { iris: ["#3f86c9", "#8fd0f2"] },
		mouth: [170, 126],
		mouthStyle: "cat",
		brow: 82,
	},
	arms: {
		from: [
			[128, 184],
			[212, 184],
		],
		color: "$c1",
		palm: "$c0",
		line: "$pw",
		width: 24,
		hand: "paw",
	},
	avatar: { bust: bust("$sc1"), box: [76, -6, 188] },
});
const cat = (name: string, colors: Colors): CharacterPack => ({
	v: 1,
	name,
	colors: { in: "#f4c6c4", ...colors, ...SC },
	parts: [
		{
			id: "tail",
			on: "body",
			layer: "back",
			pivot: [232, 206],
			idle: "sway",
			svg: '<path d="M232 206C276 208 292 176 282 148C276 130 288 120 296 126" stroke="$c1" stroke-width="19" fill="none" stroke-linecap="round"/><path d="M285 161C284 154 282 150 281 145M289 129C292 126 294 125 296 126" stroke="$c2" stroke-width="19" fill="none"/>',
		},
		{ id: "torso", on: "body", svg: body("$c1", "$c0") + scarf },
		{
			id: "earL",
			on: "head",
			pivot: [130, 62],
			idle: "twitch",
			svg: '<path d="M104 88C97 58 98 34 105 23C124 27 144 40 154 56Z" fill="$c1"/><path d="M112 72C108 55 109 43 112 37C123 41 134 49 141 57Z" fill="$in"/>',
		},
		{
			id: "earR",
			on: "head",
			pivot: [210, 62],
			idle: "twitch",
			svg: '<path d="M236 88C243 58 242 34 235 23C216 27 196 40 186 56Z" fill="$c1"/><path d="M228 72C232 55 231 43 228 37C217 41 206 49 199 57Z" fill="$in"/>',
		},
		{
			id: "skull",
			on: "head",
			svg:
				'<path d="M170 42C212 42 243 64 243 98C243 132 212 151 170 151C128 151 97 132 97 98C97 64 128 42 170 42Z" fill="$c1"/><path d="M170 42C176 42 182 42.5 187 43.5L180 68Q170 76 160 68L153 43.5C158 42.5 164 42 170 42Z" fill="$c2"/><path d="M97 94L118 98L98 107ZM243 94L222 98L242 107Z" fill="$c2"/><path d="M170 108C186 98 214 106 216 124C210 142 190 151 170 151C150 151 130 142 124 124C126 106 154 98 170 108Z" fill="$c0"/>' +
				blush(118, 222, 122, "#f08e84", 0.55) +
				'<path d="M165 116C165 114 175 114 175 116C175 118.5 172 121 170 121C168 121 165 118.5 165 116Z" fill="#c25a62"/>',
		},
		{
			id: "quill",
			on: "head",
			layer: "front",
			pivot: [232, 76],
			idle: "twitch",
			svg: '<path d="M226 70C240 48 262 30 280 22C282 42 270 64 242 80Z" fill="#f1e8d4" stroke="#cdbf9f" stroke-width="1.5"/><path d="M280 22C262 38 246 56 230 78" stroke="#a8997a" stroke-width="2.6" fill="none" stroke-linecap="round"/><path d="M262 36L268 48M252 47L257 60" stroke="#ded5c2" stroke-width="2" stroke-linecap="round" fill="none"/>',
		},
	],
	face: {
		eyes: [
			[138, 101],
			[202, 101],
		],
		eye: { iris: ["#5d9a5a", "#c4e08b"] },
		mouth: [170, 125],
		mouthStyle: "cat",
		brow: 82,
	},
	arms: {
		from: [
			[128, 184],
			[212, 184],
		],
		color: "$c1",
		palm: "$c0",
		line: "$c2",
		width: 24,
		hand: "paw",
	},
	avatar: { bust: bust("$sc1"), box: [76, -6, 188] },
});
const owl = (name: string, colors: Colors): CharacterPack => ({
	v: 1,
	name,
	colors: { ...colors, ...SC },
	parts: [
		{
			id: "torso",
			on: "body",
			svg:
				body("$c1", "$c0") +
				'<path d="M154 176Q159 182 164 176M176 176Q181 182 186 176M165 188Q170 194 175 188" stroke="$c2" stroke-width="2.4" fill="none" stroke-linecap="round"/><path d="M146 154L170 163L194 154L191 172L170 165L149 172Z" fill="$sc1"/><circle cx="170" cy="163" r="5" fill="$sc2"/>',
		},
		{
			id: "tufts",
			on: "head",
			svg: '<path d="M104 66C96 46 96 30 99 18C116 26 136 34 152 38H188C204 34 224 26 241 18C244 30 244 46 236 66Z" fill="$c2"/>',
		},
		{
			id: "skull",
			on: "head",
			svg: '<path d="M170 34C214 34 244 60 244 98C244 134 212 152 170 152C128 152 96 134 96 98C96 60 126 34 170 34Z" fill="$c1"/><path d="M170 80C160 58 126 60 114 82C104 102 116 132 142 136C156 138 166 130 170 120C174 130 184 138 198 136C224 132 236 102 226 82C214 60 180 58 170 80Z" fill="$c0"/><path d="M170 78C164 62 152 50 140 44C152 42 162 45 170 51C178 45 188 42 200 44C188 50 176 62 170 78Z" fill="$c2"/><path d="M161 114Q170 108 179 114Q176 128 170 132Q164 128 161 114Z" fill="#eaa24a"/><path d="M163 119Q170 122.5 177 119" stroke="#b97527" stroke-width="1.8" fill="none"/><ellipse cx="112" cy="124" rx="8" ry="5" fill="#ef9f9f" opacity=".5"/><ellipse cx="228" cy="124" rx="8" ry="5" fill="#ef9f9f" opacity=".5"/>',
		},
		{
			id: "glasses",
			on: "head",
			layer: "front",
			svg: '<g fill="none" stroke="$frame" stroke-width="3.4"><circle cx="140" cy="100" r="23"/><circle cx="200" cy="100" r="23"/><path d="M163 97Q170 92 177 97M117 96L101 90M223 96L239 90" stroke-linecap="round"/></g><path d="M126 88Q131 82 138 81M186 88Q191 82 198 81" stroke="#fff" stroke-width="2.6" fill="none" stroke-linecap="round" opacity=".8"/>',
		},
	],
	face: {
		eyes: [
			[140, 99],
			[200, 99],
		],
		eye: { size: 1.12, iris: ["#c98a2e", "#ffd27a"] },
		mouth: [170, 126],
		mouthStyle: "none",
		brow: 72,
	},
	arms: {
		from: [
			[122, 180],
			[218, 180],
		],
		color: "$c2",
		palm: "$c2",
		line: "$c1",
		width: 25,
		hand: "mitten",
	},
	avatar: { bust: bust("$c2"), box: [78, 2, 184] },
});

const BUILTIN = {
	fox: fox("白狐", {
		c0: ["#fbfdff", "#eef4fa"],
		c1: ["#dbe6f1", "#c2d0df"],
		c2: ["#bfd0e2", "#9fb4c9"],
		tip: ["#6f93b4", "#5b83a8"],
		in: "#f4c6c4",
		pw: ["#a9bccf", "#8fa5ba"],
	}),
	redfox: fox("赤狐", {
		c0: "#fff6ec",
		c1: "#ee9a5f",
		c2: "#d97c42",
		tip: "#6b4634",
		in: "#f8d2c0",
		pw: "#d9b394",
	}),
	owl: owl("猫头鹰", {
		c0: ["#f8efe2", "#eee3d3"],
		c1: ["#ab9380", "#9b8371"],
		c2: ["#84705f", "#725f50"],
		frame: "#3d4c66",
	}),
	snowowl: owl("雪鸮", {
		c0: "#ffffff",
		c1: "#dfe5ec",
		c2: "#b7c3d0",
		frame: "#7a5a2f",
	}),
	cat: cat("橘猫", {
		c0: ["#fff6e8", "#fbeeda"],
		c1: ["#f3bd84", "#e2a96f"],
		c2: ["#dd935a", "#c57e48"],
	}),
	blackcat: cat("黑猫", { c0: "#f4f1ee", c1: "#575c68", c2: "#3b404b" }),
} satisfies Readonly<Record<string, CharacterPack>>;

export type BuiltinId = keyof typeof BUILTIN;
export const BUILTIN_IDS = Object.keys(BUILTIN) as BuiltinId[];

/** 自带角色的 id，或直接给的角色包；没有这个角色时是 undefined。 */
export function characterOf(
	character: string | Character,
): Character | undefined {
	if (typeof character !== "string") return character;
	return Object.hasOwn(BUILTIN, character)
		? BUILTIN[character as BuiltinId]
		: undefined;
}
