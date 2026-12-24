// 由 scripts/gen-models-schema.sh 作为 omp 扩展运行，见那里的说明。
import * as fs from "node:fs";
import * as path from "node:path";

export default function () {}

const { getModelsConfigSchema } = await import("@oh-my-pi/pi-coding-agent/config/models-config-schema-bundle");
const { ModelsConfigFile, normalizeModelsConfig } = await import("@oh-my-pi/pi-coding-agent/config/models-config");

type Schema = Record<string, any>;
const core = getModelsConfigSchema();
const schema: Schema = core.toJsonSchema({ io: "input", fallback: (c: any) => c.base });

// Core 用代码写的条件不会出现在导出结果里，在这里补上；是否补全由下面的变异用例核对。
const positiveInt = { type: "integer", minimum: 1, maximum: Number.MAX_SAFE_INTEGER };
const nonEmpty = (o: Schema, ...keys: string[]) => {
	for (const k of keys) if (o.properties[k]) o.properties[k] = { type: "string", minLength: 1 };
};
// Core 校验之前会先改写或去掉不认识的取值，所以任何字符串都不算错
const anyString = { type: "string" };
const compat = (o: Schema) => {
	const c = o.properties.compat;
	for (const part of [c, c.properties?.whenThinking, ...(c.allOf ?? []), ...(c.allOf ?? []).map((x: Schema) => x.properties?.whenThinking)])
		if (part?.properties?.reasoningDisableMode) part.properties.reasoningDisableMode = anyString;
};
const compaction = (o: Schema) => nonEmpty(o.properties.remoteCompaction, "endpoint", "model", "v2Endpoint", "streamingEndpoint");
const provider: Schema = schema.properties.providers.additionalProperties;
nonEmpty(provider, "baseUrl", "apiKey");
provider.properties.type = anyString;
compat(provider);
compaction(provider);
const model: Schema = provider.properties.models.items;
const override: Schema = provider.properties.modelOverrides.additionalProperties;
nonEmpty(model, "id", "name", "baseUrl", "contextPromotionTarget", "compactionModel");
nonEmpty(override, "name", "contextPromotionTarget", "compactionModel");
for (const m of [model, override]) {
	const p = m.properties;
	p.input = { type: "array", items: anyString };
	p.imageCountBudget = positiveInt;
	p.maxContextWindow = positiveInt;
	p.thinking.anyOf = [{ required: ["efforts"] }, { required: ["levels"] }, { required: ["minLevel", "maxLevel"] }];
	compat(m);
	compaction(m);
}
const only = (key: string, types: string[]) => ({ if: { required: [key] }, then: { properties: { type: { enum: types } } } });
provider.properties.discovery.allOf = [
	only("injectV1", ["openai-models-list"]),
	only("advertisedReasoning", ["openai-models-list", "lm-studio", "proxy"]),
];
provider.properties.discovery.properties.timeoutMs = { type: "number", exclusiveMinimum: 0 };
schema.properties.fallbackImageCountBudget = { anyOf: [{ const: "off" }, positiveInt] };

/** Core 对一份配置的结论：结构有没有错。 */
const accepts = (config: unknown): boolean => {
	const r: any = core(normalizeModelsConfig(structuredClone(config), () => {}));
	return typeof r?.summary !== "string"; // 出错时返回的是带 summary 的错误集合
};

// snapcompactShape.frameSize 的范围没有导出，向 Core 试出来
const frame = (n: number) => accepts({ providers: { b: { models: [{ id: "m", snapcompactShape: { variant: model.properties.snapcompactShape.properties.variant.enum[0], frameSize: n } }] } } });
let lo = 1;
while (!frame(lo) && lo < 1 << 16) lo++;
let hi = lo;
while (frame(hi + 1) && hi < 1 << 16) hi++;
if (!frame(lo) || hi === 1 << 16) throw new Error(`frameSize 的范围没有试出来：${lo}..${hi}`);
for (const m of [model, override]) m.properties.snapcompactShape.properties.frameSize = { type: "integer", minimum: lo, maximum: hi };

/** at 是到这个对象的路径，set 是它的内容。 */
const cases: { at: (string | number)[]; set: Record<string, unknown>; ok: boolean }[] = [];
const wrap = (at: (string | number)[], leaf: unknown): unknown => at.reduceRight((v: unknown, k) => ({ [k]: v }), leaf);
const build = (at: (string | number)[], obj: Record<string, unknown>) => {
	// 模型条目必须有 id：经过数组下标的那一层补上
	const i = at.indexOf(0);
	if (i < 0) return wrap(at, obj);
	const inner = i === at.length - 1 ? { id: "m", ...obj } : { id: "m", ...(wrap(at.slice(i + 1), obj) as object) };
	return wrap(at.slice(0, i), [inner]);
};
const add = (at: (string | number)[], set: Record<string, unknown>) => cases.push({ at, set, ok: accepts(build(at, set)) });
/** 逐个字段依次换成 junk 里的值：base 是让这个对象本身合法的最小内容，ok 的每一位是 Core 对相应值的结论。 */
const fields: { at: (string | number)[]; base: Record<string, unknown>; key: string; ok: string }[] = [];
const junk = [null, true, 0, -1, 1.5, 7, "", "zz", [], ["zz"], [1], {}, { x: "y" }, { x: 1 }];
const visit = (s: Schema, at: (string | number)[], base: Record<string, unknown>) => {
	const props: Schema = Object.assign({}, s.properties, ...(s.allOf ?? []).map((x: Schema) => x.properties ?? {}));
	add(at, base);
	for (const [k, p] of Object.entries(props) as [string, Schema][]) {
		const test = (v: unknown) => accepts(build(at, { ...base, [k]: v }));
		fields.push({ at, base, key: k, ok: junk.map((v) => (test(v) ? "1" : "0")).join("") });
		for (const v of [...(p.enum ?? []), ...(p.items?.enum ?? []).map((x: unknown) => [x])])
			if (!test(v)) throw new Error(`Core 不接受自己列出的取值：${[...at, k].join(".")} = ${JSON.stringify(v)}`);
		if (p.type !== "object" || !p.properties) continue;
		const need: Record<string, unknown> = {};
		for (const r of p.required ?? []) need[r] = p.properties[r].enum?.[0] ?? 1;
		if (p.anyOf) need.efforts = ["low"];
		visit(p, [...at, k], need);
	}
};
const B = ["providers", "b"];
visit(provider, B, {});
visit(model, [...B, "models", 0], { id: "m" });
visit(override, [...B, "modelOverrides", "x"], {});
for (const v of junk) {
	add([], { fallbackImageCountBudget: v });
	add([], { providerIcons: v });
	add([], { 不认识的键: v });
	add(["providers"], { b: v });
}
add([], { fallbackImageCountBudget: "off" });
add(B, { 不认识的键: 1 });
for (const at of [[...B, "models", 0], [...B, "modelOverrides", "x"]]) {
	for (const [a, b] of [[10, 20], [20, 20], [20, 10]]) add(at, { contextWindow: a, maxContextWindow: b });
	add(at, { input: ["text", "zz"] });
	add(at, { input: ["zz", 1] });
	add([...at, "thinking"], { mode: "effort" });
	add([...at, "thinking"], { mode: "effort", minLevel: "low" });
	add([...at, "thinking"], { mode: "effort", minLevel: "low", maxLevel: "high" });
	add([...at, "thinking"], { mode: "effort", levels: ["low"] });
	for (const n of [lo - 1, lo, lo + 0.5, hi, hi + 1]) add([...at, "snapcompactShape"], { variant: model.properties.snapcompactShape.properties.variant.enum[0], frameSize: n });
}
for (const t of provider.properties.discovery.properties.type.enum)
	for (const k of ["injectV1", "advertisedReasoning"]) for (const v of [true, false]) add([...B, "discovery"], { type: t, [k]: v });

// YAML 标量：控制面与 Core 用的解析器不同，同一写法必须得出同样的类型。直接走 Core 读文件的整条路径
const scalars = ["1", "-1", "+1", "1_000", "1,000", "200k", "0x10", "0o17", "017", "0b11", "1e3", "1E3", ".5", "1.", "1.5", "12e", "1:30", ".inf", "-.inf", ".nan", "-0", "2024-01-01",
	"2024-01-01T00:00:00Z", "yes", "no", "on", "off", "y", "n", "true", "True", "TRUE", "tRUE", "false", "False", "~", "null", "Null", "NULL", "", '"1"', "'1'", '"true"', "!!str 1", "!!int \"1\"", "!!bool \"true\"", "!!float 1", "=", "<<", "|-\n        1", "&a 1", "zz"];
const file = path.join(process.env.HOME!, "case.yml");
const loads = (text: string) => {
	fs.writeFileSync(file, text);
	return ModelsConfigFile.relocate(file).tryLoad().status !== "error";
};
const yaml: { text: string; ok: boolean }[] = [];
for (const s of scalars)
	for (const k of ["contextWindow", "name", "supportsTools"]) {
		const text = `providers:\n  b:\n    models:\n    - id: m\n      ${k}: ${s}\n`;
		yaml.push({ text, ok: loads(text) });
	}
for (const text of [
	"x: &m {id: m, contextWindow: 5}\nproviders:\n  b:\n    models: [*m]\n",
	"x: &m {id: m, contextWindow: zz}\nproviders:\n  b:\n    models: [*m]\n",
	"x: &m {id: m, contextWindow: 5}\nproviders:\n  b:\n    models:\n    - <<: *m\n      name: n\n",
	"x: &m {id: m, contextWindow: zz}\nproviders:\n  b:\n    models:\n    - <<: *m\n      contextWindow: 5\n",
	"x: &m {id: m, contextWindow: zz}\nproviders:\n  b:\n    models:\n    - <<: *m\n",
	"providers:\n  b:\n    headers: {1: a}\n",
	"providers:\n  b:\n    headers: {a: 1}\n",
	"providers:\n  b: {}\n",
	"providers: {}\n",
]) yaml.push({ text, ok: loads(text) });

// 只影响自己、由 Core 单独跳过的写法：控制面只提示，不停用
const { skippedModelsConfigEntries } = await import("@oh-my-pi/pi-coding-agent/config/models-config");
const good = { baseUrl: "http://a/v1", apiKey: "k", api: "openai-completions", models: [{ id: "m" }] };
const skipped = [
	good, { ...good, baseUrl: undefined }, { ...good, apiKey: undefined }, { ...good, apiKey: undefined, auth: "none" },
	{ ...good, models: [{ id: "m", contextWindow: 0 }] }, { ...good, models: [{ id: "m", maxTokens: -1 }] }, { ...good, models: [{ id: "m", contextWindow: 5, maxTokens: 5 }] },
].map((provider) => {
	fs.writeFileSync(file, JSON.stringify({ providers: { b: provider } }));
	const r: any = ModelsConfigFile.relocate(file).tryLoad();
	return { provider: JSON.parse(JSON.stringify(provider)), skipped: r.value ? skippedModelsConfigEntries(r.value).length > 0 : true };
});

// Core 把列表也当映射接受（下标是键），没有必需字段时就不算错；最后才改，免得影响上面按 type 遍历
const listsAsMaps = (s: unknown): void => {
	if (Array.isArray(s)) return s.forEach(listsAsMaps);
	if (!s || typeof s !== "object") return;
	const o = s as Schema;
	Object.values(o).forEach(listsAsMaps);
	if (o.type !== "object" || o.required?.length) return;
	o.type = ["object", "array"];
	if (o.additionalProperties && typeof o.additionalProperties === "object") o.items = o.additionalProperties;
};
listsAsMaps(schema);

const tag = process.env.ORYN_TAG!;
const out = process.env.ORYN_OUT!;
fs.writeFileSync(path.join(out, "models-schema.json"), `${JSON.stringify({ tag, schema })}\n`);
const lines = (a: unknown[]) => a.map((x) => JSON.stringify(x)).join(",\n");
fs.writeFileSync(path.join(out, "testdata/models-schema-cases.json"), `{"tag":${JSON.stringify(tag)},\n"junk":${JSON.stringify(junk)},\n"fields":[\n${lines(fields)}\n],\n"cases":[\n${lines(cases)}\n],\n"yaml":[\n${lines(yaml)}\n],\n"skipped":[\n${lines(skipped)}\n]}\n`);
fs.writeFileSync(path.join(process.env.HOME!, "done"), "");
