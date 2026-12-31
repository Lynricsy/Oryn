// 由 oryn-core `scripts/oryn/emit-rpc-dts.ts` 自动生成，请勿手改。
// 来源：packages/coding-agent/src/modes/rpc/rpc-types.ts

declare namespace Bun {
	type FormDataEntryValue = File | string;
}
type Buffer = Uint8Array;
type ReadOnlyDict<T> = { readonly [key: string]: T | undefined };
interface ErrorContext {
	readonly code: string;
	readonly path: readonly PropertyKey[];
	readonly propString: string;
	readonly data: unknown;
	readonly expected: string;
	readonly actual: string;
	readonly problem: string;
	readonly description: string;
	readonly rule?: unknown;
}
interface ErrorConfig {
	readonly expected?: string | ((context: ErrorContext) => string);
	readonly actual?: string | ((data: unknown) => string);
	readonly problem?: string | ((context: ErrorContext) => string);
	readonly message?: string | ((context: ErrorContext) => string);
	/** Internal: custom predicate expectations display the offending value rather than its domain. */
	readonly preserveActual?: boolean;
}
declare class OmpError {
	#private;
	/** Property path from the root to the failing value (empty at root). */
	readonly path: PropertyKey[];
	/** The value that failed validation. */
	readonly data: unknown;
	constructor(
	/** Property path from the root to the failing value (empty at root). */
	path: PropertyKey[], expected: string, 
	/** The value that failed validation. */
	data: unknown, config?: ErrorConfig);
	/** Prefix this failure when a nested schema delegates validation. */
	prefix(key: PropertyKey): this;
	/** Apply schema-local formatting to this failure. */
	configure(config: ErrorConfig): this;
	/** Stable category for programmatic error handling. */
	get code(): string;
	/** Human-readable expectation, including a configured override. */
	get expected(): string;
	/** Short description of the received value, e.g. `"a number"` or `"missing"`. */
	get actual(): string;
	/** Path-less problem statement: `must be <expected> (was <actual>)`. */
	get problem(): string;
	get message(): string;
	toString(): string;
}
type StoredPath = PropertyKey[] | PropertyKey | undefined;
declare class OmpErrors implements Iterable<OmpError> {
	#private;
	constructor(path: StoredPath, expected: string, data: unknown, config?: ErrorConfig);
	get length(): number;
	get 0(): OmpError;
	static single(path: PropertyKey[], expected: string, data: unknown, config?: ErrorConfig): OmpErrors;
	/** Append all failures from `other`, preserving traversal order. */
	append(other: OmpErrors): this;
	/** Prefix every failure path with `key` when nesting sub-schemas. */
	prefix(key: PropertyKey): this;
	/** Apply schema-local message formatting without rebuilding failures. */
	configure(config: ErrorConfig): this;
	get byPath(): Readonly<Record<string, OmpError>>;
	map<result>(fn: (error: OmpError, index: number, errors: OmpErrors) => result): result[];
	filter(fn: (error: OmpError, index: number, errors: OmpErrors) => unknown): OmpError[];
	[Symbol.iterator](): IterableIterator<OmpError>;
	/** @internal Render multiple branch failures as alternatives rather than independent failures. */
	asAlternatives(): this;
	get summary(): string;
	toString(): string;
	throw(): never;
}
type Whitespace = " " | "\n" | "\r" | "\t";
type TrimLeft<s extends string> = s extends `${Whitespace}${infer rest}` ? TrimLeft<rest> : s;
type TrimRight<s extends string> = s extends `${infer rest}${Whitespace}` ? TrimRight<rest> : s;
type Trim<s extends string> = TrimLeft<TrimRight<s>>;
type ArkAny = ReturnType<typeof JSON.parse>;
interface PrimitiveMap {
	string: string;
	"string.url": string;
	number: number;
	"number.integer": number;
	"number.epoch": number;
	"number.safe": number;
	"number.NaN": number;
	"number.Infinity": number;
	"number.NegativeInfinity": number;
	boolean: boolean;
	null: null;
	undefined: undefined;
	unknown: unknown;
	"unknown.any": ArkAny;
	any: unknown;
	object: object;
	bigint: bigint;
	symbol: symbol;
	Key: PropertyKey;
	Date: Date;
	Array: unknown[];
	Function: Function;
	RegExp: RegExp;
	File: File;
	Error: Error;
	Set: Set<unknown>;
	Map: Map<unknown, unknown>;
	WeakSet: WeakSet<WeakKey>;
	WeakMap: WeakMap<WeakKey, unknown>;
	Promise: Promise<unknown>;
	FormData: FormData;
	"object.json": unknown;
	true: true;
	false: false;
}
type Merge<left, right> = left extends object ? right extends object ? Omit<left, keyof right> & right : never : never;
type InferUtility<s extends string> = s extends `Record<${string},${infer value}>` ? Record<string, InferString<value>> : s extends `Array<${infer element}>` | `Array.liftFrom<${infer element}>` ? InferString<element>[] : s extends `Partial<${infer value}>` ? Partial<InferString<value>> : s extends `Required<${infer value}>` ? Required<InferString<value>> : s extends `Pick<${infer value},${infer keys}>` ? Pick<InferString<value>, Extract<InferString<keys>, keyof InferString<value>>> : s extends `Omit<${infer value},${infer keys}>` ? Omit<InferString<value>, Extract<InferString<keys>, keyof InferString<value>>> : s extends `Merge<${infer left},${infer right}>` ? Merge<InferString<left>, InferString<right>> : never;
type InferParse<s extends string> = s extends "string.numeric.parse" | "string.integer.parse" | "parse.number" | "parse.integer" ? number : s extends "string.date.parse" | "string.date.iso.parse" | "string.date.epoch.parse" | "parse.date" ? Date : s extends "string.url.parse" | "parse.url" ? URL : s extends "string.json.parse" | "parse.json" ? unknown : s extends "object.json.stringify" ? string : s extends "FormData.parse" ? Record<string, Bun.FormDataEntryValue | Bun.FormDataEntryValue[]> : s extends "parse.boolean" ? boolean : s extends "parse.bigint" ? bigint : never;
type InferMember<member extends string> = Trim<member> extends infer s extends string ? InferMemberTrimmed<s> : unknown;
type InferMemberTrimmed<s extends string> = s extends `(${infer inner})` ? InferString<inner> : s extends `${infer element}[]` ? InferMember<element>[] : s extends `'${infer literal}'` | `"${infer literal}"` ? literal : s extends `d'${string}'` | `d"${string}"` ? Date : s extends `\`${string}\`` ? string : s extends `/${string}/${string}` | `/${string}/` ? string : s extends `${infer literal extends number}` ? literal : s extends keyof PrimitiveMap ? PrimitiveMap[s] : [
	InferParse<s>
] extends [
	never
] ? InferUtility<s> extends infer utility ? [
	utility
] extends [
	never
] ? InferMemberFallback<s> : utility : unknown : InferParse<s>;
type InferMemberFallback<s extends string> = s extends `string.${string}` ? string : s extends `${string}Date${string}` ? Date : s extends `${string}string${string}` ? string : s extends `${string}number${string}` ? number : unknown;
type InferUnion<s extends string, result = never> = s extends `${infer head}|${infer tail}` ? InferUnion<tail, result | InferMember<head>> : result | InferMember<s>;
type InferMemberIn<member extends string> = Trim<member> extends infer s extends string ? s extends `${string}.parse` | `parse.${string}` ? string : InferMemberTrimmed<s> : unknown;
type InferUnionIn<s extends string, result = never> = s extends `${infer head}|${infer tail}` ? InferUnionIn<tail, result | InferMemberIn<head>> : result | InferMemberIn<s>;
type HasInlineDefault<s extends string> = s extends `${string}=${string}` ? s extends `${string}<${string}` | `${string}>${string}` ? false : true : false;
type WithoutInlineDefault<s extends string> = HasInlineDefault<s> extends true ? (s extends `${infer base}=${string}` ? Trim<base> : s) : s;
type InferStringOutput<s extends string> = InferUnion<s>;
type InferString<s extends string> = WithoutInlineDefault<Trim<s>> extends infer trimmed extends string ? trimmed extends `${infer base}?` ? InferString<base> : trimmed extends `(${infer inner})[]` ? InferUnion<inner>[] : InferStringOutput<trimmed> : unknown;
type InferStringIn<s extends string> = WithoutInlineDefault<Trim<s>> extends infer trimmed extends string ? trimmed extends `${infer base}?` ? InferStringIn<base> : trimmed extends `(${infer inner})[]` ? InferUnionIn<inner>[] : InferUnionIn<trimmed> : unknown;
type HasDefault<def> = def extends string ? HasInlineDefault<def> : def extends readonly [
	unknown,
	"=",
	unknown
] ? true : def extends {
	readonly hasDefault: true;
} ? true : false;
type DefinitionKeys<def extends object> = Exclude<keyof def, "+" | "[string]" | "...">;
type IsOptionalProp<key, def> = key extends `${string}?` ? true : def extends string ? Trim<def> extends `${string}?` ? true : false : def extends readonly [
	unknown,
	"?"
] ? true : false;
type PropName<key extends PropertyKey> = key extends `${infer name}?` ? name : key;
type UnwrapProperty<def> = def extends readonly [
	infer value,
	"?" | "=",
	...unknown[]
] ? value : def;
type Simplify<t> = {
	[key in keyof t]: t[key];
};
type OutputRequired<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? HasDefault<def[key]> extends true ? PropName<key> : never : PropName<key>]-?: InferDef<UnwrapProperty<def[key]>>;
};
type OutputOptional<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? HasDefault<def[key]> extends true ? never : PropName<key> : never]?: InferDef<UnwrapProperty<def[key]>>;
};
type InputRequired<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? never : HasDefault<def[key]> extends true ? never : PropName<key>]-?: InferDefIn<UnwrapProperty<def[key]>>;
};
type InputOptional<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? PropName<key> : HasDefault<def[key]> extends true ? PropName<key> : never]?: InferDefIn<UnwrapProperty<def[key]>>;
};
interface DefBox<def> {
	readonly out: InferDef<def>;
	readonly in: InferDefIn<def>;
}
type OutputSpread<def extends object> = "..." extends keyof def ? DefBox<def["..."]>["out"] : unknown;
type InputSpread<def extends object> = "..." extends keyof def ? DefBox<def["..."]>["in"] : unknown;
type OutputIndex<def extends object> = "[string]" extends keyof def ? Record<string, DefBox<def["[string]"]>["out"]> : unknown;
type InputIndex<def extends object> = "[string]" extends keyof def ? Record<string, DefBox<def["[string]"]>["in"]> : unknown;
type InferObject<def extends object> = "[string]" extends keyof def ? [
	DefinitionKeys<def>
] extends [
	never
] ? Record<string, DefBox<def["[string]"]>["out"]> : Simplify<OutputRequired<def> & OutputOptional<def> & OutputSpread<def>> & OutputIndex<def> : Simplify<OutputRequired<def> & OutputOptional<def> & OutputSpread<def>>;
type InferObjectIn<def extends object> = "[string]" extends keyof def ? [
	DefinitionKeys<def>
] extends [
	never
] ? Record<string, DefBox<def["[string]"]>["in"]> : Simplify<InputRequired<def> & InputOptional<def> & InputSpread<def>> & InputIndex<def> : Simplify<InputRequired<def> & InputOptional<def> & InputSpread<def>>;
type InferLiteralDef<def> = def extends {
	readonly infer: infer output;
} ? output : def extends string ? InferString<def> : def extends object ? InferObjectLiteral<def> : unknown;
type InferLiteralDefIn<def> = def extends {
	readonly inferIn: infer input;
} ? input : def extends string ? InferStringIn<def> : def extends object ? InferObjectLiteralIn<def> : unknown;
type LiteralRequired<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? HasDefault<def[key]> extends true ? PropName<key> : never : PropName<key>]-?: InferLiteralDef<UnwrapProperty<def[key]>>;
};
type LiteralOptional<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? HasDefault<def[key]> extends true ? never : PropName<key> : never]?: InferLiteralDef<UnwrapProperty<def[key]>>;
};
type LiteralRequiredIn<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? never : HasDefault<def[key]> extends true ? never : PropName<key>]-?: InferLiteralDefIn<UnwrapProperty<def[key]>>;
};
type LiteralOptionalIn<def extends object> = {
	-readonly [key in DefinitionKeys<def> as IsOptionalProp<key, def[key]> extends true ? PropName<key> : HasDefault<def[key]> extends true ? PropName<key> : never]?: InferLiteralDefIn<UnwrapProperty<def[key]>>;
};
type InferObjectLiteral<def extends object> = Simplify<LiteralRequired<def> & LiteralOptional<def>>;
type InferObjectLiteralIn<def extends object> = Simplify<LiteralRequiredIn<def> & LiteralOptionalIn<def>>;
type InstanceOf<ctor> = ctor extends abstract new (...args: never[]) => infer instance ? instance : never;
type SpreadOutput<def> = InferDef<def> extends readonly (infer element)[] ? element[] : never[];
type SpreadInput<def> = InferDefIn<def> extends readonly (infer element)[] ? element[] : never[];
type InferTupleOutput<defs extends readonly unknown[], result extends unknown[] = [
]> = defs extends readonly [
] ? result : defs extends readonly [
	"...",
	infer spread,
	...infer rest
] ? [
	...result,
	...SpreadOutput<spread>,
	...InferTupleOutput<rest>
] : defs extends readonly [
	infer head,
	...infer rest
] ? head extends readonly [
	infer value,
	"?"
] ? InferTupleOutput<rest, [
	...result,
	InferDef<value>?
]> : head extends readonly [
	infer value,
	"=",
	unknown
] ? InferTupleOutput<rest, [
	...result,
	InferDef<value>
]> : InferTupleOutput<rest, [
	...result,
	InferDef<head>
]> : result;
type InferTupleInput<defs extends readonly unknown[], result extends unknown[] = [
]> = defs extends readonly [
] ? result : defs extends readonly [
	"...",
	infer spread,
	...infer rest
] ? [
	...result,
	...SpreadInput<spread>,
	...InferTupleInput<rest>
] : defs extends readonly [
	infer head,
	...infer rest
] ? head extends readonly [
	infer value,
	"?" | "=",
	...unknown[]
] ? InferTupleInput<rest, [
	...result,
	InferDefIn<value>?
]> : InferTupleInput<rest, [
	...result,
	InferDefIn<head>
]> : result;
type IsAny<def> = 0 extends 1 & def ? true : false;
type InferDef<def = unknown> = IsAny<def> extends true ? unknown : def extends {
	readonly infer: infer output;
} ? output : def extends string ? InferString<def> : def extends RegExp ? string : def extends readonly [
	infer element,
	"[]"
] ? InferDef<element>[] : def extends readonly [
	infer left,
	"|",
	infer right
] ? InferDef<left> | InferDef<right> : def extends readonly [
	infer left,
	"&",
	infer right
] ? InferDef<left> & InferDef<right> : def extends readonly [
	unknown,
	"=>",
	(...args: never[]) => infer output
] ? output : def extends readonly [
	unknown,
	"|>",
	infer output
] ? InferDef<output> : def extends readonly [
	infer base,
	":",
	unknown
] | readonly [
	infer base,
	"@",
	unknown
] ? InferDef<base> : def extends readonly [
	"keyof",
	infer base
] ? keyof InferDef<base> : def extends readonly [
	"instanceof",
	...infer constructors
] ? InstanceOf<constructors[number]> : def extends readonly [
	"===",
	...infer values
] ? values[number] : def extends readonly unknown[] ? InferTupleOutput<def> : def extends object ? InferObject<def> : unknown;
type InferDefIn<def = unknown> = IsAny<def> extends true ? unknown : def extends {
	readonly inferIn: infer input;
} ? input : def extends string ? InferStringIn<def> : def extends RegExp ? string : def extends readonly [
	infer element,
	"[]"
] ? InferDefIn<element>[] : def extends readonly [
	infer left,
	"|",
	infer right
] ? InferDefIn<left> | InferDefIn<right> : def extends readonly [
	infer left,
	"&",
	infer right
] ? InferDefIn<left> & InferDefIn<right> : def extends readonly [
	infer input,
	"=>",
	unknown
] | readonly [
	infer input,
	"|>",
	unknown
] ? InferDefIn<input> : def extends readonly [
	infer base,
	":",
	unknown
] | readonly [
	infer base,
	"@",
	unknown
] ? InferDefIn<base> : def extends readonly [
	"keyof",
	infer base
] ? keyof InferDefIn<base> : def extends readonly [
	"instanceof",
	...infer constructors
] ? InstanceOf<constructors[number]> : def extends readonly [
	"===",
	...infer values
] ? values[number] : def extends readonly unknown[] ? InferTupleInput<def> : def extends object ? InferObjectIn<def> : unknown;
declare const IR_BRAND: unique symbol;
declare const kMorph: unique symbol;
declare const kMorphOwner: unique symbol;
declare const kAlias: unique symbol;
declare const kAliasOwner: unique symbol;
declare const kSimple: unique symbol;
declare const kSimpleOwner: unique symbol;
interface IRAnalysis {
	[kMorph]?: boolean;
	[kMorphOwner]?: object;
	[kAlias]?: boolean;
	[kAliasOwner]?: object;
	[kSimple]?: boolean;
	[kSimpleOwner]?: object;
	/** Node-local metadata used for shallow error formatting. */
	cfg?: ErrorConfig;
	/** True when `desc` was derived from the node itself rather than authored via `.describe()`. */
	descAuto?: boolean;
}
interface EmbeddableSchema {
	[IR_BRAND]: true;
	/** Structural IR of the schema (base type when runtime steps exist). */
	ir: IR;
	/** True when the schema carries `.pipe()`/`.narrow()` steps. */
	hasSteps: boolean;
	/** Output IR of the last `.to(target)` step, when statically known. */
	stepOut?: IR;
	/** True when the last pipe step is bare — output shape statically unknown. */
	opaqueOutput?: boolean;
	/** `.default()` payload; a function is a factory invoked per fill. */
	defaultValue?: unknown;
	hasDefault: boolean;
	/** Precomputed output for a non-factory default after validation and morphs. */
	defaultOutput?: unknown;
	hasDefaultOutput?: boolean;
	/** `.describe()` annotation, emitted into JSON Schema. */
	description?: string;
	/** Full validate+morph pipeline (identical to calling the schema). */
	run(value: unknown, path?: readonly PropertyKey[]): unknown;
}
type Extras = "keep" | "reject" | "delete";
type Constructor = abstract new (...args: never[]) => object;
interface MorphContext {
	/** Return a validation error at the current path. */
	error(expectation: string): OmpErrors;
	/** Alias of `error` matching ArkType's rejection vocabulary. */
	reject(expectation: string): OmpErrors;
}
interface TupleItemIR {
	val: IR;
	opt: boolean;
	def?: unknown;
	defFactory?: boolean;
	hasDefault?: boolean;
	/** True once the default has been validated and static morph output precomputed. */
	defValidated?: boolean;
}
interface TupleIR {
	k: "tuple";
	prefix: TupleItemIR[];
	variadic?: IR;
	postfix: IR[];
	desc?: string;
}
type IR = IRAnalysis & ({
	k: "unknown";
	desc?: string;
} | {
	k: "null";
	desc?: string;
} | {
	k: "undefined";
	desc?: string;
} | {
	k: "boolean";
	desc?: string;
} | {
	k: "bigint";
	desc?: string;
} | {
	k: "symbol";
	desc?: string;
} | {
	k: "never";
	desc?: string;
}
/** Any non-null object (the bare `object` keyword). */
 | {
	k: "anyobject";
	desc?: string;
} | {
	k: "string";
	min?: number;
	max?: number;
	url?: boolean;
	desc?: string;
} | {
	k: "number";
	min?: number;
	max?: number;
	xmin?: boolean;
	xmax?: boolean;
	int?: boolean;
	divisor?: number;
	desc?: string;
} | {
	k: "lit";
	v: unknown;
	desc?: string;
} | {
	k: "union";
	members: IR[];
	desc?: string;
} | {
	k: "intersection";
	members: IR[];
	desc?: string;
} | {
	k: "array";
	el: IR;
	min?: number;
	max?: number;
	desc?: string;
} | TupleIR | {
	k: "object";
	props: PropIR[];
	index?: IR;
	symbolIndex?: IR;
	patternIndexes?: {
		key: IR;
		val: IR;
	}[];
	extras: Extras;
	desc?: string;
} | {
	k: "refine";
	base: IR;
	pred: (value: unknown) => boolean | OmpErrors;
	/** Allocation-free equivalent of `pred(value) === true` for boolean-only paths (`allows`, unions). */
	check?: (value: unknown) => boolean;
	expected: string;
	json?: Record<string, unknown>;
	desc?: string;
} | {
	k: "morph";
	input: IR;
	fn: (value: unknown, context: MorphContext) => unknown;
	out?: IR;
	desc?: string;
} | {
	k: "instance";
	ctor: Constructor;
	expected: string;
	desc?: string;
} | {
	k: "alias";
	name: string;
	resolve: () => IR;
	desc?: string;
}
/** Embedded schema with runtime steps; validated by calling `run`. */
 | {
	k: "sub";
	schema: EmbeddableSchema;
	desc?: string;
});
interface PropIR {
	key: PropertyKey;
	opt: boolean;
	val: IR;
	/** Default payload (value, or factory when `defFactory`); missing key is filled. */
	def?: unknown;
	defFactory?: boolean;
	hasDefault?: boolean;
	/** True once the default has been validated and static morph output precomputed. */
	defValidated?: boolean;
}
type Def = string | RegExp | Date | EmbeddableSchema | readonly unknown[] | {
	readonly [k: string]: unknown;
};
interface JsonSchemaOptions {
	description?: string;
	target?: string;
	dialect?: string | null;
	/**
	 * Which side of morphs and defaults to describe:
	 * - `'input'` — accepted payloads: morphs emit their input shape, defaulted
	 *   properties are optional (with `default` annotations).
	 * - `'output'` — produced values: morphs emit their output shape, defaulted
	 *   properties are required (always present after validation).
	 * Unset keeps the hybrid legacy behavior (morph output, defaults optional).
	 */
	io?: "input" | "output";
	fallback?: (context: {
		base: Record<string, unknown>;
	}) => unknown;
}
interface NarrowErrorInput {
	readonly expected: string;
	readonly actual?: unknown;
	readonly path?: readonly PropertyKey[];
	readonly relativePath?: readonly PropertyKey[];
}
interface NarrowContext {
	readonly path: readonly PropertyKey[];
	error(error: string | NarrowErrorInput): OmpErrors;
	mustBe(expectation: string): false;
	reject(problem: string | NarrowErrorInput): OmpErrors | false;
}
interface SchemaConfig extends ErrorConfig {
	readonly description?: string;
}
interface ToJsonSchemaOptions extends JsonSchemaOptions {
}
declare const brand: unique symbol;
type Brand<t, name extends string> = t & {
	readonly [brand]: name;
};
interface SchemaInference<out t, i = t> {
	readonly [IR_BRAND]: true;
	readonly infer: t;
	readonly inferIn: i;
}
interface TypeProperty {
	readonly kind: "required" | "optional";
	readonly key: PropertyKey;
	readonly value: FluentType<unknown>;
	readonly default?: unknown;
	readonly meta: Readonly<Record<string, unknown>>;
}
interface SelectedNode {
	readonly kind: string;
	readonly node: IR;
	readonly unit?: unknown;
}
interface StandardSchemaV1<Input = unknown, Output = Input> {
	readonly "~standard": StandardSchemaV1.Props<Input, Output>;
}
declare namespace StandardSchemaV1 {
	interface Props<Input = unknown, Output = Input> {
		readonly version: 1;
		readonly vendor: string;
		readonly validate: (value: unknown) => Result<Output> | Promise<Result<Output>>;
		readonly types?: Types<Input, Output> | undefined;
		readonly jsonSchema: {
			readonly input: (options: StandardJsonSchemaOptions) => Record<string, unknown>;
			readonly output: (options: StandardJsonSchemaOptions) => Record<string, unknown>;
		};
	}
	type Result<Output> = SuccessResult<Output> | FailureResult;
	interface SuccessResult<Output> {
		readonly value: Output;
		readonly issues?: undefined;
	}
	interface FailureResult {
		readonly issues: readonly Issue[];
	}
	interface Issue {
		readonly message: string;
		readonly path?: readonly PropertyKey[] | undefined;
	}
	interface Types<Input = unknown, Output = Input> {
		readonly input: Input;
		readonly output: Output;
	}
}
interface StandardJsonSchemaOptions {
	readonly target: "draft-2020-12" | "draft-07" | string;
	readonly libraryOptions?: {
		readonly dialect?: string | null;
		readonly fallback?: JsonSchemaOptions["fallback"];
	};
}
interface Type<out t = unknown, i = t> {
	(data: unknown): t | OmpErrors;
	readonly [IR_BRAND]: true;
	/** Structural IR (base type; runtime steps live in `steps`). */
	readonly ir: IR;
	/** `.pipe()` / `.narrow()` steps applied after structural validation. */
	readonly hasSteps: boolean;
	readonly hasDefault: boolean;
	readonly defaultValue?: unknown;
	readonly description?: string;
	/** Canonical ArkType-compatible expression for diagnostics. */
	readonly expression: string;
	/** Canonical structural node representation. */
	readonly json: unknown;
	/** Full validate+morph pipeline; identical to calling the schema. */
	readonly run: (data: unknown) => unknown;
	/** ArkType-compatible inference alias (type-only; undefined at runtime). */
	readonly t: t;
	/** Scope that parsed this schema (or the ambient Ark-compatible scope). */
	readonly $: TypeScope | {
		readonly internal: {
			readonly name: "ark";
		};
	};
	/** Inference-only output type (no runtime value). */
	readonly infer: t;
	/** Standalone validator for the schema's accepted input. */
	readonly in: FluentType<i>;
	/** Standalone validator for its known output, or `unknown` after an opaque morph. */
	readonly out: FluentType<t>;
	/** Inference-only input type (no runtime value). */
	readonly inferIn: i;
	/** Structural + narrow check without running pipes. */
	allows(data: unknown): data is i;
	/** Validate and return output, throwing `TraversalError` on failure. */
	assert(data: unknown): t;
	/** Validate a statically typed input and return its output. */
	from(data: i): t;
	/** JSON Schema for this schema's structural base. */
	toJsonSchema(options?: ToJsonSchemaOptions): Record<string, unknown>;
	/** Standard Schema V1 interop (synchronous validation). */
	readonly "~standard": StandardSchemaV1.Props<i, t>;
}
type MergeTypes<left, right> = left extends object ? right extends object ? Omit<left, keyof right> & right : right : right;
type SimplifyNary<t> = t extends object ? {
	[key in keyof t]: t[key];
} : t;
type UnionToIntersection<union> = (union extends unknown ? (value: union) => void : never) extends (value: infer intersection) => void ? intersection : never;
type NaryOrOutput<definitions extends readonly unknown[]> = InferDef<definitions[number]>;
type NaryOrInput<definitions extends readonly unknown[]> = InferDefIn<definitions[number]>;
type NaryAndOutput<definitions extends readonly unknown[]> = definitions extends readonly [
] ? unknown : SimplifyNary<UnionToIntersection<InferDef<definitions[number]>>>;
type NaryAndInput<definitions extends readonly unknown[]> = definitions extends readonly [
] ? unknown : SimplifyNary<UnionToIntersection<InferDefIn<definitions[number]>>>;
type ReduceNaryMergeOutput<definitions extends readonly unknown[], result = {}> = definitions extends readonly [
	infer head,
	...infer tail
] ? ReduceNaryMergeOutput<tail, SimplifyNary<MergeTypes<result, InferDef<head>>>> : definitions extends readonly [
] ? result : {};
type ReduceNaryMergeInput<definitions extends readonly unknown[], result = {}> = definitions extends readonly [
	infer head,
	...infer tail
] ? ReduceNaryMergeInput<tail, SimplifyNary<MergeTypes<result, InferDefIn<head>>>> : definitions extends readonly [
] ? result : {};
type NaryMergeOutput<definitions extends readonly unknown[]> = definitions extends readonly [
] ? object : ReduceNaryMergeOutput<definitions>;
type NaryMergeInput<definitions extends readonly unknown[]> = definitions extends readonly [
] ? object : ReduceNaryMergeInput<definitions>;
type PipeItemOutput<item> = item extends SchemaInference<infer output, unknown> ? output : item extends (data: never, ...arguments_: never[]) => infer output ? Exclude<output, OmpErrors> : InferDef<item>;
type NaryPipeOutput<items extends readonly unknown[]> = items extends readonly [
	...(readonly unknown[]),
	infer last
] ? PipeItemOutput<last> : unknown;
type NaryPipeInput<items extends readonly unknown[]> = items extends readonly [
	infer first,
	...(readonly unknown[])
] ? first extends SchemaInference<unknown, infer input> ? input : first extends (data: infer input, ...arguments_: never[]) => unknown ? input : InferDefIn<first> : unknown;
interface FluentMethods<t, i> {
	describe(description: string): FluentType<t, i>;
	configure(config: SchemaConfig, selector?: "self" | ConfigureSelector): FluentType<t, i>;
	default(value: i | (() => i)): FluentType<t, i | undefined>;
	optional(): readonly [
		SchemaInference<t, i>,
		"?"
	];
	or<r, ri>(def: SchemaInference<r, ri>): FluentType<t | r, i | ri>;
	or<const def extends string>(def: def): FluentType<t | InferString<def>, i | InferString<def>>;
	or<const def extends Record<string, unknown>>(def: def): FluentType<t | InferObjectLiteral<def>, i | InferObjectLiteralIn<def>>;
	or(def: Def): FluentType<unknown>;
	and<r, ri>(def: SchemaInference<r, ri>): FluentType<t & r, i & ri>;
	and<const def extends Record<string, unknown>>(def: def): FluentType<t & InferObjectLiteral<def>, i & InferObjectLiteralIn<def>>;
	and(def: Def): FluentType<unknown>;
	equals(def: Def): boolean;
	ifEquals(def: Def): FluentType<t, i> | undefined;
	ifExtends(def: Def): FluentType<t, i> | undefined;
	extends(def: Def): boolean;
	overlaps(def: Def): boolean;
	distribute<r>(mapper: (branch: FluentType<unknown>) => SchemaInference<r>, reducer?: (branches: readonly SchemaInference<r>[]) => SchemaInference<unknown>): FluentType<r>;
	select(kind: string): readonly SelectedNode[];
	array(): FluentType<t[], i[]>;
	atLeastLength(bound: number): FluentType<t, i>;
	atMostLength(bound: number): FluentType<t, i>;
	moreThanLength(bound: number): FluentType<t, i>;
	lessThanLength(bound: number): FluentType<t, i>;
	exactlyLength(bound: number): FluentType<t, i>;
	atLeast(bound: number): FluentType<t, i>;
	atMost(bound: number): FluentType<t, i>;
	moreThan(bound: number): FluentType<t, i>;
	lessThan(bound: number): FluentType<t, i>;
	divisibleBy(divisor: number): FluentType<t, i>;
	positive(): FluentType<t, i>;
	negative(): FluentType<t, i>;
	nonNegative(): FluentType<t, i>;
	nonPositive(): FluentType<t, i>;
	matching(pattern: RegExp): FluentType<t, i>;
	atOrAfter(bound: Date | number): FluentType<t, i>;
	atOrBefore(bound: Date | number): FluentType<t, i>;
	laterThan(bound: Date | number): FluentType<t, i>;
	earlierThan(bound: Date | number): FluentType<t, i>;
	readonly pipe: PipeMethod<t, i>;
	to<const def>(def: def): FluentType<InferDef<def>, i>;
	filter<narrowed extends i>(fn: (data: i, ctx: NarrowContext) => data is narrowed): FluentType<t, narrowed>;
	filter(fn: (data: i, ctx: NarrowContext) => boolean | OmpErrors): FluentType<t, i>;
	narrow<narrowed extends t>(fn: (data: t, ctx: NarrowContext) => data is narrowed): FluentType<narrowed, i>;
	narrow(fn: (data: t, ctx: NarrowContext) => boolean | OmpErrors): FluentType<t, i>;
	brand<const name extends string>(name: name): FluentType<Brand<t, name>, i>;
	as<castTo>(): FluentType<castTo, i>;
	readonly(): FluentType<Readonly<t>, i>;
	extract<r, ri>(def: SchemaInference<r, ri>): FluentType<Extract<t, r>, Extract<i, ri>>;
	extract<const def extends string>(def: def): FluentType<Extract<t, InferString<def>>, Extract<i, InferString<def>>>;
	extract(def: Def): FluentType<unknown>;
	exclude<r, ri>(def: SchemaInference<r, ri>): FluentType<Exclude<t, r>, Exclude<i, ri>>;
	exclude<const def extends string>(def: def): FluentType<Exclude<t, InferString<def>>, Exclude<i, InferString<def>>>;
	exclude(def: Def): FluentType<unknown>;
	onUndeclaredKey(behavior: "ignore" | "reject" | "delete"): FluentType<t, i>;
	onDeepUndeclaredKey(behavior: "ignore" | "reject" | "delete"): FluentType<t, i>;
}
interface PipeMethod<t, i> {
	<r>(fn: (data: t, ctx: NarrowContext) => r): FluentType<Exclude<r, OmpErrors>, i>;
	<r, ri>(schema: SchemaInference<r, ri>): FluentType<r, i>;
	(...steps: readonly unknown[]): FluentType<unknown, i>;
	readonly try: {
		<r>(fn: (data: t, ctx: NarrowContext) => r): FluentType<Exclude<r, OmpErrors>, i>;
		(...steps: readonly unknown[]): FluentType<unknown, i>;
	};
}
type InputObject<i> = i extends object ? i : object;
interface ObjectMethods<t extends object, i> {
	readonly props: readonly TypeProperty[];
	map(mapper: (property: TypeProperty) => TypeProperty | readonly TypeProperty[]): FluentType<Record<PropertyKey, unknown>>;
	keyof(): FluentType<Extract<keyof t, PropertyKey>, Extract<keyof InputObject<i>, PropertyKey>>;
	get<const path extends readonly PropertyKey[]>(...path: path): FluentType<unknown>;
	pick<const keys extends readonly (keyof t)[]>(...keys: keys): FluentType<Pick<t, keys[number]>, Pick<InputObject<i>, Extract<keys[number], keyof InputObject<i>>>>;
	omit<const keys extends readonly (keyof t)[]>(...keys: keys): FluentType<Omit<t, keys[number]>, Omit<InputObject<i>, Extract<keys[number], keyof InputObject<i>>>>;
	partial(): FluentType<Partial<t>, Partial<InputObject<i>>>;
	required(): FluentType<Required<t>, Required<InputObject<i>>>;
	merge<r, ri>(def: SchemaInference<r, ri>): FluentType<MergeTypes<t, r>, MergeTypes<i, ri>>;
	merge<const def extends Record<string, unknown>>(def: def): FluentType<MergeTypes<t, InferObjectLiteral<def>>, MergeTypes<i, InferObjectLiteralIn<def>>>;
	merge(def: Def): FluentType<unknown>;
}
type ObjectMethodsFor<t, i> = [
	t
] extends [
	never
] ? unknown : [
	t
] extends [
	readonly unknown[]
] ? unknown : [
	t
] extends [
	object
] ? ObjectMethods<t & object, i> : unknown;
type FluentType<t = unknown, i = t> = Type<t, i> & FluentMethods<t, i> & ObjectMethodsFor<t, i>;
type FnDefinition = Def | SchemaInference<unknown, unknown>;
type TypedFunction<parameters extends readonly unknown[] = readonly unknown[], returns = unknown, declaredReturns = returns> = ((...arguments_: parameters) => returns) & {
	readonly params: FluentType<parameters>;
	readonly returns: FluentType<declaredReturns>;
	readonly expression: string;
	readonly raw: (...arguments_: parameters) => returns;
};
type InferFnDefinition<definition> = definition extends SchemaInference<infer output, unknown> ? output : InferDef<definition>;
type InferFnParameters<definitions extends readonly unknown[], accumulator extends readonly unknown[] = [
]> = definitions extends readonly [
	infer head,
	...infer tail
] ? head extends ":" ? accumulator : InferFnParameters<tail, readonly [
	...accumulator,
	InferFnDefinition<head>
]> : accumulator;
type InferFnReturn<definitions extends readonly unknown[], inferred> = definitions extends readonly [
	...(readonly unknown[]),
	":",
	infer returns
] ? InferFnDefinition<returns> : inferred;
type DeclaredFnReturn<definitions extends readonly unknown[]> = definitions extends readonly [
	...(readonly unknown[]),
	":",
	infer returns
] ? InferFnDefinition<returns> : unknown;
type FnFactory<definitions extends readonly FnDefinition[]> = <result>(implementation: (...arguments_: InferFnParameters<definitions>) => InferFnReturn<definitions, result>) => TypedFunction<InferFnParameters<definitions>, InferFnReturn<definitions, result>, DeclaredFnReturn<definitions>>;
interface FnParser {
	<const definitions extends readonly FnDefinition[]>(...definitions: definitions): FnFactory<definitions>;
	raw<const definitions extends readonly FnDefinition[]>(...definitions: definitions): FnFactory<definitions>;
}
declare const Type: () => void;
interface ConfigureSelector {
	readonly kind?: string;
	readonly where?: (node: {
		readonly domain?: string;
		readonly kind: string;
	}) => boolean;
}
type Generic = (...arguments_: readonly unknown[]) => BaseType;
interface GenericArguments {
	readonly [name: string]: BaseType;
}
interface GenericBuilder {
	(definition: (arguments_: GenericArguments) => unknown, hkt?: unknown): Generic;
	(definition: unknown, hkt?: unknown): Generic;
}
declare function type<const definition>(parameters: `<${string}>`, definition: definition): Generic;
declare function type<const def>(def: def): FluentType<InferDef<def>, InferDefIn<def>>;
declare function type<input, output>(def: SchemaInference<input> | string, operator: "=>", morph: (data: input, ctx: NarrowContext) => output): FluentType<Exclude<output, OmpErrors>, input>;
declare function type<const input, const output>(def: input, operator: "|>", out: output): FluentType<InferDef<output>, InferDefIn<input>>;
declare function type<const expression extends readonly unknown[]>(...definition: expression): FluentType<InferDef<expression>, InferDefIn<expression>>;
interface ParsedStringKeyword<parsed> extends FluentType<string> {
	readonly parse: FluentType<parsed, string>;
}
interface PreformattedKeyword extends FluentType<string, string> {
	readonly preformatted: FluentType<string>;
}
interface Base64Keyword extends FluentType<string> {
	readonly url: FluentType<string>;
}
interface DateStringKeyword extends ParsedStringKeyword<Date> {
	readonly iso: ParsedStringKeyword<Date>;
	readonly epoch: ParsedStringKeyword<Date>;
}
interface IpKeyword extends FluentType<string> {
	readonly v4: FluentType<string>;
	readonly v6: FluentType<string>;
}
interface UuidKeyword extends FluentType<string> {
	readonly v1: FluentType<string>;
	readonly v2: FluentType<string>;
	readonly v3: FluentType<string>;
	readonly v4: FluentType<string>;
	readonly v5: FluentType<string>;
	readonly v6: FluentType<string>;
	readonly v7: FluentType<string>;
	readonly v8: FluentType<string>;
}
interface NormalizeKeyword extends PreformattedKeyword {
	readonly NFC: PreformattedKeyword;
	readonly NFD: PreformattedKeyword;
	readonly NFKC: PreformattedKeyword;
	readonly NFKD: PreformattedKeyword;
}
interface ParseKeyword {
	readonly number: FluentType<number, string>;
	readonly integer: FluentType<number, string>;
	readonly json: FluentType<unknown, string>;
	readonly date: FluentType<Date, string>;
	readonly url: FluentType<URL, string>;
	readonly boolean: FluentType<boolean, string>;
	readonly bigint: FluentType<bigint, string>;
}
interface StringKeyword extends FluentType<string> {
	readonly alpha: FluentType<string>;
	readonly alphanumeric: FluentType<string>;
	readonly base64: Base64Keyword;
	readonly capitalize: PreformattedKeyword;
	readonly creditCard: FluentType<string>;
	readonly date: DateStringKeyword;
	readonly digits: FluentType<string>;
	readonly email: FluentType<string>;
	readonly hex: FluentType<string>;
	readonly integer: ParsedStringKeyword<number>;
	readonly ip: IpKeyword;
	readonly json: ParsedStringKeyword<unknown>;
	readonly lower: PreformattedKeyword;
	readonly normalize: NormalizeKeyword;
	readonly numeric: ParsedStringKeyword<number>;
	readonly regex: FluentType<string>;
	readonly semver: FluentType<string>;
	readonly trim: PreformattedKeyword;
	readonly upper: PreformattedKeyword;
	readonly url: ParsedStringKeyword<URL>;
	readonly uuid: UuidKeyword;
}
interface NumberKeyword extends FluentType<number> {
	readonly integer: FluentType<number>;
}
type Constructed<ctor> = ctor extends abstract new (...args: never[]) => infer instance ? instance : never;
type MatchDefault<input = unknown, output = unknown> = "assert" | "never" | "reject" | ((input: input, ...args: readonly unknown[]) => output);
type MatchCaseOutput<cases> = {
	[key in keyof cases]: cases[key] extends (...args: never[]) => infer output ? output : never;
}[keyof cases];
type Matcher<input = unknown, output = unknown> = FluentType<output, input> & (<const value extends input>(value: value, ...args: readonly unknown[]) => output | OmpErrors);
interface MatchParser<input = unknown, output = never> {
	<const cases extends Record<PropertyKey, unknown>>(cases: cases): MatchParser<input, output | MatchCaseOutput<cases>> | Matcher<input, output | MatchCaseOutput<cases>>;
	case<const definition, result>(definition: definition, resolver: (value: InferDef<definition>, ...args: readonly unknown[]) => result): MatchParser<input, output | result>;
	match<const cases extends Record<PropertyKey, unknown>>(cases: cases): MatchParser<input, output | MatchCaseOutput<cases>> | Matcher<input, output | MatchCaseOutput<cases>>;
	default<const result>(fallback: MatchDefault<input, result>): Matcher<input, output | result>;
	at<const key extends PropertyKey>(key: key): MatchParser<input, output>;
	at<const key extends PropertyKey, cases extends Record<PropertyKey, unknown>>(key: key, cases: cases): MatchParser<input, output | MatchCaseOutput<cases>> | Matcher<input, output | MatchCaseOutput<cases>>;
	strings<const cases extends Record<PropertyKey, unknown>>(cases: cases): MatchParser<input, output | MatchCaseOutput<cases>> | Matcher<input, output | MatchCaseOutput<cases>>;
	in<narrowed>(): MatchParser<narrowed, output>;
	in<const definition>(definition: definition): MatchParser<InferDef<definition>, output>;
}
interface DeclaredParser<declared> {
	type<const definition>(definition: definition): FluentType<declared, InferDefIn<definition>>;
}
declare namespace type {
	/** Error aggregate returned by failed validations (`result instanceof type.errors`). */
	export const errors: typeof OmpErrors;
	export type errors = OmpErrors;
	/** Build a union from zero or more definitions. */
	export function or<const definitions extends readonly unknown[]>(...definitions: definitions): FluentType<NaryOrOutput<definitions>, NaryOrInput<definitions>>;
	/** Build an array schema from an element definition. */
	export function array<const definition>(definition: definition): FluentType<InferDef<definition>[], InferDefIn<definition>[]>;
	/** Build a union from a runtime array of definitions. */
	export function union<const definitions extends readonly unknown[]>(definitions: definitions): FluentType<NaryOrOutput<definitions>, NaryOrInput<definitions>>;
	/** Build a tuple schema from a runtime array of definitions. */
	export function tuple<const definitions extends readonly unknown[]>(definitions: definitions): FluentType<InferDef<definitions>, InferDefIn<definitions>>;
	/** Build an open record schema from key and value definitions. */
	export function record<const key, const value>(key: key, value: value): FluentType<Record<Extract<InferDef<key>, PropertyKey>, InferDef<value>>, Record<Extract<InferDefIn<key>, PropertyKey>, InferDefIn<value>>>;
	/** Build an intersection from zero or more definitions. */
	export function and<const definitions extends readonly unknown[]>(...definitions: definitions): FluentType<NaryAndOutput<definitions>, NaryAndInput<definitions>>;
	/** Right-biased object merge over zero or more definitions. */
	export function merge<const definitions extends readonly unknown[]>(...definitions: definitions): FluentType<NaryMergeOutput<definitions>, NaryMergeInput<definitions>>;
	/** Compose Types, definitions, and morph callbacks from left to right. */
	export function pipe<const definitions extends readonly unknown[]>(...definitions: definitions): FluentType<NaryPipeOutput<definitions>, NaryPipeInput<definitions>>;
	/** String validator and its refinement/morph keyword module. */
	export const string: StringKeyword;
	/** Runtime parser keyword family. */
	export const parse: ParseKeyword;
	/** Number validator with integer refinement. */
	export const number: NumberKeyword;
	/** Schema-valued key representing any non-negative integer array index. */
	export const arrayIndex: FluentType<string, string>;
	/** Boolean validator. */
	export const boolean: FluentType<boolean, boolean>;
	/** Bigint validator. */
	export const bigint: FluentType<bigint, bigint>;
	/** Symbol validator. */
	export const symbol: FluentType<symbol, symbol>;
	/** Non-null object validator. */
	export const object: FluentType<object, object>;
	/** Unknown validator. */
	export const unknown: FluentType<unknown, unknown>;
	/** Alias of the unknown validator. */
	export const any: FluentType<unknown, unknown>;
	/** Validator that rejects every value. */
	export const never: FluentType<never, never>;
	/** ArkType's built-in keyword namespace, including invokable utility generics. */
	export const keywords: {
		number: {
			integer: FluentType<number, number>;
		};
		Map: FluentType<Map<unknown, unknown>, Map<unknown, unknown>>;
		Set: FluentType<Set<unknown>, Set<unknown>>;
		RegExp: FluentType<RegExp, RegExp>;
		File: FluentType<File, File>;
		Error: FluentType<Error, Error>;
		Function: FluentType<Function, Function>;
		Array: {
			liftFrom<const definition>(definition: definition): FluentType<InferDef<definition>[], InferDefIn<definition> | InferDefIn<definition>[]>;
		};
		Record<const key, const value>(key: key, value: value): FluentType<Record<Extract<InferDef<key>, PropertyKey>, InferDef<value>>, Record<Extract<InferDefIn<key>, PropertyKey>, InferDefIn<value>>>;
		Partial<const definition>(definition: definition): FluentType<Partial<InferDef<definition>>, Partial<InputObject<InferDefIn<definition>>>>;
		Required<const definition>(definition: definition): FluentType<Required<InferDef<definition>>, Required<InputObject<InferDefIn<definition>>>>;
		Pick<const definition, const keys extends readonly PropertyKey[]>(definition: definition, ...keys: keys): FluentType<Pick<InferDef<definition>, Extract<keys[number], keyof InferDef<definition>>>, Pick<InputObject<InferDefIn<definition>>, Extract<keys[number], keyof InputObject<InferDefIn<definition>>>>>;
		Omit<const definition, const keys extends readonly PropertyKey[]>(definition: definition, ...keys: keys): FluentType<Omit<InferDef<definition>, Extract<keys[number], keyof InferDef<definition>>>, Omit<InputObject<InferDefIn<definition>>, Extract<keys[number], keyof InputObject<InferDefIn<definition>>>>>;
		Merge<const left, const right>(left: left, right: right): FluentType<MergeTypes<InferDef<left>, InferDef<right>>, MergeTypes<InferDefIn<left>, InferDefIn<right>>>;
		object: {
			json: FluentType<unknown, unknown>;
		};
		unknown: {
			any: FluentType<unknown, unknown>;
		};
	};
	/** Date instance validator. */
	export const Date: FluentType<Date, Date>;
	/** Validate instances of `ctor`. */
	export function instanceOf<const ctor extends Constructor>(ctor: ctor): FluentType<Constructed<ctor>>;
	/** Validate one exact unit value. */
	export function unit<const value>(value: value): FluentType<value>;
	/** Union of literal values from a runtime array. */
	export function enumerated<const values extends readonly unknown[]>(...values: values): FluentType<values[number]>;
	/** Build a literal union from a runtime array. */
	export function enumeration<const values extends readonly unknown[]>(values: values): FluentType<values[number]>;
	/** Enumerate an enum-like object's forward values, excluding numeric reverse mappings. */
	export function valueOf<const values extends Record<PropertyKey, unknown>>(values: values): FluentType<values[keyof values]>;
	/** Fluent first-match dispatcher, also exported as standalone `match`. */
	export const match: MatchParser;
	/** Preserve a definition's literal type while authoring reusable modules. */
	export function define<const definition>(definition: definition): definition;
	/** Build a function whose arguments and optional declared return are validated. */
	export const fn: FnParser;
	/** Fix an externally declared static type while retaining runtime validation. */
	export const declare: <declared, _options = {}>() => DeclaredParser<declared>;
	/** Build a lazy named scope from aliases and recursive definitions. */
	export function scope(aliases: Record<string, unknown>, options?: ScopeOptions): TypeScope;
	/** Compile a named schema module whose definitions may reference each other. */
	export function module<const definitions extends Record<string, unknown>>(definitions: definitions, options?: ScopeOptions): {
		[name in keyof definitions]: Type<InferDef<definitions[name]>, InferDefIn<definitions[name]>>;
	};
	type GenericParameterSpec = string | readonly [
		name: string,
		constraint: unknown
	];
	/** Build a generic directly from an angle-bracket declaration. */
	export function generic<const definition>(parameters: `<${string}>`, definition: definition): Generic;
	/** Build a curried generic from named, optionally constrained parameters. */
	export function generic(...parameters: readonly GenericParameterSpec[]): GenericBuilder;
	/** Untyped builder for runtime-assembled definitions. */
	export function raw(def: unknown): BaseType;
	/**
	 * Return a validation-only schema that emits `json` verbatim — even when
	 * embedded in an object, array, or union.
	 *
	 * A `.toJsonSchema()` method override cannot survive nesting: a parent schema
	 * emits each child's IR directly and never calls the child's method, so the
	 * override silently disappears from the wire schema. This stores the override
	 * on the IR instead.
	 *
	 * # Errors
	 *
	 * Throws when `schema` has a default or output-changing morph/pipe. A refine
	 * can preserve validation and the input value, but silently discarding a
	 * transformed output would violate the returned {@link Type}.
	 */
	export function withJsonSchema<t, i = t>(schema: Type<t, i>, json: Record<string, unknown>): Type<t, i>;
	export {};
}
interface ScopeOptions {
	jitless?: boolean;
	clone?: false | ((input: unknown) => unknown);
	divisor?: SchemaConfig;
}
type ScopedBuilder = (<const definition>(definition: definition) => FluentType<InferDef<definition>, InferDefIn<definition>>) & typeof type;
interface TypeScope {
	readonly type: ScopedBuilder;
	readonly match: MatchParser;
	readonly json: Record<string, unknown>;
	define<const definition>(definition: definition): definition;
	resolve(name: string): BaseType;
	import(...names: readonly string[]): Record<string, unknown>;
	export(...names: readonly string[]): Record<string, BaseType>;
}
type BaseType = FluentType<unknown, unknown>;
declare const enum Effort {
	Minimal = "minimal",
	Low = "low",
	Medium = "medium",
	High = "high",
	XHigh = "xhigh",
	Max = "max",
	Persistent = "persistent"
}
interface ModelIdentity {
	/** Vendor lineage id, `"unknown"` when unclassified. */
	class: string;
	/** Product family within the class, when classified. */
	family?: string;
	/** Canonical `major.minor.patch`, when extracted. */
	revision?: string;
	/** Effort tier collapsed out of the id, when the id was an effort variant. */
	effort?: Effort | "off";
	/** Whether the id carried a thinking-variant suffix. */
	thinkingVariant?: boolean;
	/** Canonical logical id when it differs from the wire id. */
	logicalId?: string;
}
declare function isExecutable(filePath: string): boolean;
declare class PipeStreams {
	constructor();
	/** The run's retained streams, oldest first. */
	list(): Array<PipeStreamInfo>;
	/**
	 * Retained bytes of stream `id` from stream offset `from` on (all of them
	 * without it), or `null` for a stream the run never opened or no longer
	 * keeps.
	 */
	read(id: number, from?: number | undefined | null): PipeStreamChunk | null;
	/** `list()` after indexing redirected files' new bytes. */
	scan(): Promise<Array<PipeStreamInfo>>;
	/** Read complete lines by absolute line number. */
	readLines(id: number, request: PipeStreamLineRequest): Promise<PipeStreamLines | null>;
}
interface PipeStreamChunk {
	/**
	 * Stream offset of `data`'s first byte; past 0 once older bytes were
	 * dropped.
	 */
	start: number;
	/** Stream offset just past `data`: the next read's `from`. */
	end: number;
	/** The bytes `start..end`. */
	data: Buffer;
	/** Whether bytes may still arrive. */
	open: boolean;
}
interface PipeStreamInfo {
	/**
	 * Stream number: 0 = a job's own stdout+stderr, then pipes and redirected
	 * files from 1.
	 */
	id: number;
	kind: "output" | "pipe" | "file";
	/**
	 * Source text of the stage writing into the pipe, or of the command whose
	 * redirection opened the file.
	 */
	producer: string;
	/**
	 * Source text of the stage reading from the pipe, or the file's absolute
	 * path.
	 */
	consumer: string;
	/**
	 * Bytes written so far, including those no longer retained. A file opened
	 * for append excludes the bytes that predate the tap.
	 */
	total: number;
	/** Whether bytes may still arrive; for a file, whether the run goes on. */
	open: boolean;
	/**
	 * Run-trace node key (`unit:0:node`) of the stage writing into the pipe,
	 * or of the command whose redirection opened the file. Absent when the
	 * run has no trace or the writer's unit is not in it.
	 */
	node?: string;
	/**
	 * When it was last written, in ms since the UNIX epoch: a pipe's last
	 * write (its opening before any), a file's modification time (0 when
	 * unreadable).
	 */
	modified: number;
	/**
	 * Complete LF-terminated lines so far (absolute; for a file, as of the last
	 * scan).
	 */
	lines: number;
	/** Bytes after the last LF are pending. */
	partial: boolean;
	/** Smallest line number still readable (≥ 1). */
	firstKeptLine: number;
	/** A NUL byte was seen; no lines are read. */
	binary: boolean;
	/** The file was truncated or replaced; its continuation is this stream. */
	replacedBy?: number;
}
interface PipeStreamLineRequest {
	/** First wanted absolute line number (≥ 1). */
	from: number;
	max: number;
	/**
	 * Return the newest `max` complete lines numbered ≥ `from` instead of the
	 * first.
	 */
	newest?: boolean;
	/** Per-line byte cut; default 4096. */
	maxLineBytes?: number;
}
interface PipeStreamLines {
	id: number;
	/** Absolute number of `lines[0]` (meaningful when `lines` is non-empty). */
	from: number;
	lines: Array<string>;
	/** Absolute numbers of lines cut at `maxLineBytes`. */
	clipped: Array<number>;
	firstKeptLine: number;
	/** Watermark (`PipeStreamInfo.lines`) at read time. */
	total: number;
	partial: boolean;
	open: boolean;
	binary: boolean;
}
interface ShellConfig {
	shell: string;
	args: string[];
	env: Record<string, string>;
	prefix: string | undefined;
}
interface ShellConfigOptions {
	/** File path or runtime layer that supplied the active shell setting. */
	configSource?: string;
}
declare function getShellArgs(shell: string, env?: Record<string, string | undefined>): string[];
declare function isCmdShell(shell: string): boolean;
declare function isPowerShell(shell: string): boolean;
declare function isPosixShell(shell: string): boolean;
declare function resolveBasicShell(): string | undefined;
declare function resolveWindowsShell(env?: Record<string, string | undefined>): string;
declare function getShellConfig(customShellPath?: string, options?: ShellConfigOptions): ShellConfig;
declare function refreshShellConfigCache(): void;
declare function __resetShellConfigCacheForTests(): void;
type KnownApi = "openai-completions" | "openai-responses" | "openrouter" | "openai-codex-responses" | "azure-openai-responses" | "anthropic-messages" | "bedrock-converse-stream" | "google-generative-ai" | "google-vertex" | "google-interactions" | "kiro-api" | "ollama-chat" | "cursor-agent" | "gitlab-duo-agent" | "devin-agent" | "antigravity-acp" | "apple-foundation-models";
type Api = KnownApi | (string & {});
declare const MODEL_KINDS: readonly [
	"chat",
	"tiny",
	"image",
	"tts",
	"stt",
	"search",
	"judge",
	"embedding",
	"rerank",
	"video"
];
type ModelKind = (typeof MODEL_KINDS)[number];
declare const INPUT_MODALITIES: readonly [
	"text",
	"image",
	"audio",
	"video"
];
type InputModality = (typeof INPUT_MODALITIES)[number];
type WebSearchGrounding = "gemini" | "anthropic" | "codex" | "xai" | "openrouter" | "openai";
declare const SPEECH_FORMATS: readonly [
	"mp3",
	"wav",
	"pcm",
	"opus",
	"aac",
	"flac"
];
type SpeechFormat = (typeof SPEECH_FORMATS)[number];
type ThinkingControlMode = "effort" | "budget" | "google-level" | "anthropic-adaptive" | "anthropic-budget-effort";
interface ThinkingConfig {
	/** Provider-specific transport used to encode the selected effort. */
	mode: ThinkingControlMode;
	/**
	 * Supported depths, least → most intensive, then any opt-in mode. Never
	 * empty: a reasoning model without a controllable effort surface carries
	 * `thinking: undefined` instead of an empty list.
	 */
	efforts: readonly Effort[];
	/** Optional default effort applied when this model is selected. Falls back to global default if absent. */
	defaultLevel?: Effort;
	/**
	 * Effort → provider wire-value remap, baked at build time. Identity for
	 * efforts the map omits. Used by Anthropic adaptive thinking, OpenAI-
	 * compatible `reasoning_effort`, and Responses-style reasoning params.
	 */
	effortMap?: Partial<Record<Effort, string>>;
	/**
	 * Adaptive thinking accepts the `display` field (Opus 4.7+, Fable/Mythos
	 * 5). Also implies native interleaved thinking — no beta header needed.
	 */
	supportsDisplay?: boolean;
	/**
	 * Thinking signatures bind each block to its preceding conversation prefix.
	 * Requests that rewrite the prefix must opt into the provider's drop/error control.
	 */
	prefixBinding?: boolean;
	/**
	 * Per-effort upstream wire-id routing for collapsed effort-tier variants
	 * (`compat/collapse.ts`). Keyed by pi effort; `"off"` applies when
	 * thinking is disabled. Missing keys fall back to `requestModelId ?? id`.
	 */
	effortRouting?: Readonly<Partial<Record<Effort | "off", string>>>;
	/**
	 * Per-effort thinking budget in tokens, baked at build time for collapsed
	 * variants whose upstream expects an explicit `thinkingBudget` instead of a
	 * value derived from the generic ladder. Request mapping prefers caller `thinkingBudgets`, then this
	 * map, then the provider default ladder. Only meaningful for `mode: "budget"`.
	 */
	effortBudgets?: Readonly<Partial<Record<Effort, number>>>;
	/**
	 * When true, a thinking-off request MUST explicitly suppress thinking on
	 * the wire (google-level: `thinkingLevel: "MINIMAL"` + `includeThoughts:
	 * false`; budget: `thinkingBudget: 0`) instead of omitting thinkingConfig, for
	 * upstreams that re-apply a baked server default when the config is absent.
	 */
	suppressWhenOff?: boolean;
	/**
	 * Reasoning is mandatory upstream: the endpoint rejects disabled or
	 * omitted thinking (e.g. OpenRouter Gemini 3.x — "Reasoning is mandatory
	 * for this endpoint and cannot be disabled"). Request mapping clamps
	 * thinking-off to the lowest supported effort unless `suppressWhenOff`
	 * provides an explicit wire off-path.
	 */
	requiresEffort?: boolean;
	/**
	 * The catalog has no evidence this model reasons (unclassified id, no
	 * capability metadata). The provisional ladder follows the session/default
	 * effort until live discovery verifies its controls. A request without an
	 * effort goes out as non-reasoning (see
	 * `withoutUnverifiedThinking`).
	 */
	unverified?: boolean;
	/**
	 * The ladder is known but the host's wire dialect for it is not: a reasoning
	 * chat-completions model on a provider with no endpoint type, catalog entry
	 * or known host, and no rule- or config-set `thinkingFormat` /
	 * `reasoningDisableMode` (loopback servers included). Requests learn the
	 * host's on and off controls by probing; learned controls keep the flag so
	 * a direction not yet probed can still be learned.
	 */
	dialectUnverified?: boolean;
}
type Provider = string;
interface Usage {
	/** Non-cached conversation input tokens (matches the bucket the provider bills as new input). */
	input: number;
	/** Total conversation output tokens for the turn, including thinking, assistant text, and tool-call argument tokens. */
	output: number;
	/** Conversation tokens read from the prompt cache. */
	cacheRead: number;
	/** Conversation tokens written to the prompt cache (cache creation). */
	cacheWrite: number;
	/** Sum of input + output + cacheRead + cacheWrite plus provider-side orchestration tokens when reported. */
	totalTokens: number;
	/** Occupied context tokens, independent of the billable input/output buckets. */
	contextTokens?: number;
	/** Whether `contextTokens` was reported by the server (the default when omitted) or estimated locally. */
	contextTokensSource?: "server" | "estimate";
	/** Provider-side orchestration tokens, billed but not part of the conversation prompt/cache buckets. */
	orchestration?: {
		/** Non-cached orchestration input tokens. */
		input?: number;
		/** Orchestration tokens read from provider-side cache. */
		cacheRead?: number;
		/** Orchestration output tokens. */
		output?: number;
	};
	/** Copilot premium-request counter, when applicable. */
	premiumRequests?: number;
	/**
	 * Reasoning/thinking tokens included in `output`, when the provider reports them
	 * (OpenAI `output_tokens_details.reasoning_tokens`, Google `thoughtsTokenCount`).
	 * Always a subset of `output` — non-reasoning output is `output - reasoningTokens`.
	 *
	 * Providers that don't expose this leave it undefined rather than guessing;
	 * `undefined` means unknown, NOT zero.
	 */
	reasoningTokens?: number;
	/**
	 * Image tokens included in `input` / `output`, when an image model reports them; the rest is text.
	 * Image and text are priced differently. `undefined` means unknown, NOT zero.
	 */
	imageTokens?: {
		input?: number;
		output?: number;
	};
	/**
	 * Cache-write TTL breakdown (Anthropic only). When set, the components sum to
	 * `cacheWrite`. Absent providers do not populate this.
	 */
	cttl?: {
		ephemeral5m?: number;
		ephemeral1h?: number;
	};
	/**
	 * Server-side tool invocations made during this turn (Anthropic web_search /
	 * web_fetch, OpenAI built-in tools when reported). Counts requests, not tokens.
	 */
	server?: {
		webSearch?: number;
		webFetch?: number;
	};
	/** Provider-reported credit meter values for credit-based billing APIs. */
	credits?: {
		/** Uncommitted per-response credit cost, when reported. */
		cost?: number;
		/** Final committed credit cost, when reported. */
		committedCost?: number;
		/** Final committed ACU cost, when reported. */
		acuCost?: number;
	};
	/**
	 * GitHub Copilot server-reported AI-credit meter (`copilot_usage` frame).
	 * Absent when the server sent no billing frame (see {@link aiuMissing}); never zero for a missing frame.
	 * Kept apart from `cost` (a local dollar estimate) and `premiumRequests` (request
	 * billing). 1 AIU = 1 AI credit = $0.01.
	 */
	aiu?: {
		/** Server-reported `total_nano_aiu` (1 AIU = 1e9 nano-AIU). Authoritative per-request charge. */
		nano: number;
		/** Per-token-type share of `nano`, derived from the frame's `token_details`; only the types the server listed. */
		nanoByType?: {
			input?: number;
			cacheRead?: number;
			cacheWrite?: number;
			output?: number;
		};
	};
	/**
	 * Set when the model declares a billing frame (`reports-aiu`) and the call finished without one: its
	 * charge is unknown, not zero. Absent on calls that report no credits, on calls that failed before any
	 * token, and on transcripts recorded before the frame was read.
	 */
	aiuMissing?: boolean;
	/**
	 * Set when the provider finished without reporting token counts: the counts, `totalTokens` and `cost` are
	 * unknown, not zero. `contextTokens` and `credits` may still be reported. Absent on calls that failed before
	 * producing or billing anything.
	 */
	tokensMissing?: boolean;
	cost: {
		input: number;
		output: number;
		cacheRead: number;
		cacheWrite: number;
		total: number;
	};
}
type OpenAIReasoningFormat = "openai" | "openrouter" | "zai" | "kimi" | "qwen" | "qwen-chat-template" | "chat-template";
type OpenAIReasoningDisableMode = "omit" | "lowest-effort" | "none-effort" | "openrouter-enabled-false" | "cline-enabled-false" | "venice-disable-thinking" | "zai-thinking-disabled" | "qwen-enable-thinking-false" | "qwen-template-false" | "chat-template-thinking-false";
type OpenAIStreamMarkupHealingPattern = "kimi" | "dsml" | "qwen" | "thinking";
declare const SAMPLING_PARAMETER_NAMES: readonly [
	"temperature",
	"top_p",
	"top_k"
];
type SamplingParameterName = (typeof SAMPLING_PARAMETER_NAMES)[number];
interface OpenAICompat {
	/** Whether the provider supports the `store` field. Default: auto-detected from URL. */
	supportsStore?: boolean;
	/** Whether the provider supports the `developer` role (vs `system`). Default: auto-detected from URL. */
	supportsDeveloperRole?: boolean;
	/**
	 * Whether the provider's chat-completions endpoint accepts multiple
	 * leading `system`/`developer` messages. When false, ordered system
	 * prompts are coalesced into a single message joined by `\n\n` so
	 * strict chat templates (e.g. Qwen-served via vLLM, MiniMax) accept
	 * the request. Default: detected per provider/baseUrl. Canonical
	 * OpenAI/Azure/OpenRouter/Cerebras/Together/Fireworks/Groq/DeepSeek/
	 * Mistral/xAI/Z.ai/GitHub Copilot/Zenmux are treated as `true`;
	 * unknown or strict-template hosts default to `false`. Setting this
	 * to `true` preserves separate blocks, which is preferred for
	 * KV-cache reuse when the trailing prompt changes between calls.
	 */
	supportsMultipleSystemMessages?: boolean;
	/** Whether the provider supports `reasoning_effort`. Default: auto-detected from URL. */
	supportsReasoningEffort?: boolean;
	/** Do not infer a thinking dial when discovery supplies no explicit thinking configuration. */
	trustExplicitThinkingOnly?: boolean;
	/** Optional mapping from pi-ai reasoning levels to provider/model-specific `reasoning_effort` values. */
	reasoningEffortMap?: Partial<Record<Effort, string>>;
	/** Whether the provider supports `stream_options: { include_usage: true }` for token usage in streaming responses. Default: true. */
	supportsUsageInStreaming?: boolean;
	/** Which field to use for max tokens. Default: auto-detected from URL. */
	maxTokensField?: "max_completion_tokens" | "max_tokens";
	/** Whether tool results require the `name` field. Default: auto-detected from URL. */
	requiresToolResultName?: boolean;
	/** Whether a user message after tool results requires an assistant message in between. Default: auto-detected from URL. */
	requiresAssistantAfterToolResult?: boolean;
	/** Whether thinking blocks must be converted to text blocks with <thinking> delimiters. Default: auto-detected from URL. */
	requiresThinkingAsText?: boolean;
	/** Whether tool call IDs must be normalized to Mistral format (exactly 9 alphanumeric chars). Default: auto-detected from URL. */
	requiresMistralToolIds?: boolean;
	/** Format for reasoning/thinking parameter. `"kimi"` uses `thinking: { type, effort }`; other values select their provider-native reasoning fields. Default: `"openai"`. */
	thinkingFormat?: OpenAIReasoningFormat;
	/** Kimi Code transport selected by live per-model protocol metadata. User settings take precedence. */
	kimiApiFormat?: "openai" | "anthropic";
	/** Request-time disable encoding for the selected reasoning/thinking format. Default: derived from `thinkingFormat`. */
	reasoningDisableMode?: OpenAIReasoningDisableMode;
	/** Whether the provider rejects `reasoning.effort`/`reasoning_effort` even when the model reasons natively. Default: false unless reasoning effort is unsupported. */
	omitReasoningEffort?: boolean;
	/** Whether Responses requests should ask for encrypted reasoning replay items. Default: true. */
	includeEncryptedReasoning?: boolean;
	/** Whether replayed Responses history should strip native `type: "reasoning"` items before request encoding. Default: false. */
	filterReasoningHistory?: boolean;
	/** Optional `thinking.keep` value for Z.ai/Moonshot-style thinking params. Set false to suppress auto-detected keep. Default: auto-detected. */
	thinkingKeep?: "all" | false;
	/** Which reasoning content field to emit on assistant messages. Default: auto-detected. */
	reasoningContentField?: "reasoning_content" | "reasoning" | "reasoning_text";
	/** Decode Mistral thinking parts in streamed content and replay them as typed assistant content. */
	mistralReasoningContentParts?: boolean;
	/** Whether assistant tool-call messages must include reasoning content. Default: false. */
	requiresReasoningContentForToolCalls?: boolean;
	/** Whether all assistant messages must include reasoning content. Default: false. */
	requiresReasoningContentForAllAssistantTurns?: boolean;
	/** Whether the provider accepts a synthetic placeholder (e.g. ".") for missing reasoning_content on tool-call turns. Default: true. Set to false for providers like DeepSeek that validate the exact reasoning_content value. */
	allowsSyntheticReasoningContentForToolCalls?: boolean;
	/**
	 * Value emitted for the reasoning field on tool-call turns when the provider
	 * requires it (`requiresReasoningContentForToolCalls`) but no reasoning was
	 * captured. Default: "". For upstreams that validate the exact value.
	 */
	syntheticReasoningContentFallback?: string;
	/**
	 * Replay preserved thinking blocks as `reasoning_content` (or the configured
	 * `reasoningContentField`) on EVERY assistant turn that carried reasoning,
	 * regardless of whether the upstream provider validates the field. Local
	 * llama.cpp-style servers (llama.cpp, LM Studio, vLLM, sglang, Ollama in
	 * openai-completions mode) re-tokenize the full chat-template prompt every
	 * request; Qwen3 / DeepSeek-R1 / GLM templates reconstruct the `<think>`
	 * block from `reasoning_content`. Dropping the field re-renders the
	 * assistant turn without `<think>`, diverging from the slot's KV cache state
	 * and forcing full prompt re-processing (#3528). Default: auto-detected
	 * (loopback/private baseUrl or local provider id with thinking-enabled
	 * models).
	 */
	replayReasoningContent?: boolean;
	/**
	 * Send `preserve_thinking: true` so the Qwen3.6+ chat template renders
	 * `<think>...</think>` markup for EVERY assistant turn (not just turns
	 * after the last user message). Without it, the template strips the think
	 * block from older assistant turns:
	 *
	 * ```jinja
	 * {%- if (preserve_thinking is defined and preserve_thinking is true)
	 *        or (loop.index0 > ns.last_query_index) %}
	 *   <|im_start|>assistant\n<think>\n{rc}\n</think>\n\n{content}
	 * {%- else %}
	 *   <|im_start|>assistant\n{content}
	 * ```
	 *
	 * The cache from the original generation has `<think>...</think>` tokens,
	 * so once a new user message arrives the prior assistant turns become
	 * "older" and the stripped re-render diverges — full prompt re-processing
	 * on SWA models (#3541). Default: auto-detected (Qwen thinking format on
	 * a local llama.cpp-style backend, paired with `replayReasoningContent`).
	 * Non-Qwen templates ignore the flag, so the auto-detection is safe.
	 */
	qwenPreserveThinking?: boolean;
	/**
	 * Route the requested thinking effort onto the Qwen 3.8+ chat template's
	 * `reasoning_effort` kwarg (`low`/`medium`/`xhigh`; template default
	 * `xhigh`). Emitted inside `chat_template_kwargs` for both Qwen dialects
	 * (plus the top-level field on the `qwen` dialect, which newer llama.cpp
	 * builds map natively). Without it the qwen dialects only toggle
	 * `enable_thinking` and the template always thinks at its `xhigh` default.
	 * Default: auto-detected (Qwen 3.8+ id on a local llama.cpp-style backend).
	 */
	qwenTemplateReasoningEffort?: boolean;
	/** Whether assistant tool-call messages must include non-empty content. Default: false. */
	requiresAssistantContentForToolCalls?: boolean;
	/** Whether the provider supports the `tool_choice` parameter. Default: true. */
	supportsToolChoice?: boolean;
	/**
	 * Whether forced `tool_choice` values (`"required"` or named tools) are accepted.
	 * When false, request builders keep tools available but downgrade forced choices
	 * to provider-default auto selection. Default: true.
	 */
	supportsForcedToolChoice?: boolean;
	/**
	 * Whether the chat-completions endpoint accepts the object form that pins one
	 * named function (`{ type: "function", function: { name } }`). Some
	 * OpenAI-compatible hosts such as llama.cpp only accept string
	 * `tool_choice` values; request builders downgrade a named force to
	 * `"required"` when this is false. Default: true.
	 */
	supportsNamedToolChoice?: boolean;
	/**
	 * Drop reasoning fields (`reasoning_effort`, OpenRouter `reasoning`) for
	 * the request when `tool_choice` forces a tool call. Mirrors the Anthropic
	 * `disableThinkingIfToolChoiceForced` rule for backends like Kimi that
	 * 400 with `tool_choice 'specified' is incompatible with thinking
	 * enabled` whenever both are present. Default: auto-detected (Kimi).
	 */
	disableReasoningOnForcedToolChoice?: boolean;
	/**
	 * Drop reasoning fields (`reasoning_effort`, OpenRouter `reasoning`) for
	 * any request that sends `tool_choice`. Use for providers/models that accept
	 * tools and `tool_choice`, but reject `tool_choice` while thinking is enabled.
	 * Default: auto-detected (DeepSeek reasoning models).
	 */
	disableReasoningOnToolChoice?: boolean;
	/**
	 * Disable reasoning whenever the request advertises function tools.
	 * Use for model surfaces that reject every tools-plus-reasoning combination.
	 * Default: false.
	 */
	disableReasoningWithTools?: boolean;
	/** OpenRouter-specific routing preferences. Only used when baseUrl points to OpenRouter. */
	openRouterRouting?: OpenRouterRouting;
	/** Vercel AI Gateway routing preferences. Only used when baseUrl points to Vercel AI Gateway. */
	vercelGatewayRouting?: VercelGatewayRouting;
	/**
	 * Provider-specific wire model-id transform applied to the base id, overriding
	 * the provider-detected default. Discovery layers set this per model when the
	 * upstream roster declares the id's namespace (e.g. ClinePass free-tier models
	 * arrive pre-namespaced and use `"raw"`), so wire form follows data rather
	 * than id shape.
	 */
	wireModelIdMode?: "raw" | "cline-pass" | "firepass" | "fireworks" | "openrouter";
	/** Extra fields to include in request body (e.g. gateway routing hints for OpenClaw-style proxies). */
	extraBody?: Record<string, unknown>;
	/** Named neuron doses `/dose` offers for the model, each in its text form (`L43N1087+0.2`). */
	dosePresets?: Record<string, string>;
	/**
	 * Request header carrying the normalized prompt-cache key, so the host keeps a conversation on the
	 * worker holding its cached prefix (xAI `x-grok-conv-id`). Not sent when prompt caching is off.
	 * Declaring it turns the generic `x-session-id` off. Default: unset.
	 */
	promptCacheSessionHeader?: string;
	/**
	 * Request header carrying the conversation session id, independent of prompt caching (LiteLLM
	 * `x-litellm-session-id`). Declaring it turns the generic `x-session-id` off. Default: unset.
	 */
	sessionHeader?: string;
	/** Whether chat-completions payloads should include provider-specific prompt-cache markers. */
	cacheControlFormat?: "anthropic" | undefined;
	/**
	 * Whether this endpoint/model accepts OpenAI's explicit
	 * `prompt_cache_breakpoint` content markers and `prompt_cache_options`.
	 * Defaults to the exact first-party model generation allowlist.
	 */
	supportsPromptCacheBreakpoints?: boolean;
	/** The only currently supported minimum lifetime for explicit OpenAI cache breakpoints. */
	promptCacheBreakpointTtl?: "30m";
	/** Whether the provider supports the `strict` field in tool definitions. Default: auto-detected per provider/baseUrl (conservative for unknown providers). */
	supportsStrictMode?: boolean;
	/**
	 * Tool-schema dialect the endpoint validates `tools.function.parameters`
	 * against.
	 *
	 * `"moonshot-mfjs"` triggers Moonshot Flavored JSON Schema normalization
	 * (collapse `const`→`enum`, infer `type` on bare enums, strip unsupported
	 * validators/`prefixItems`) because Moonshot/Kimi native hosts reject
	 * standard JSON Schema constructs with HTTP 400.
	 *
	 * `"grammar"` triggers grammar-sampler normalization (widen bare boolean
	 * `true`/`{}` subschemas in genuine subschema slots into a value-accepting
	 * union of primitives) because grammar-constrained backends (llama.cpp, LM
	 * Studio, vLLM) build a GBNF grammar from the JSON Schema and 400 with
	 * `Unrecognized schema: true` on a bare boolean subschema (issue #5914).
	 * Boolean `additionalProperties`/`unevaluatedProperties` are preserved — the
	 * grammar converter reads them as closed/open-object semantics, and
	 * `additionalProperties: false` pins the strict object shape.
	 *
	 * `"google"` rewrites schemas into Google's Gemini dialect
	 * (`normalizeSchemaForGoogle`: scalar `type`, `nullable`, no unsupported
	 * keywords) for Gemini models behind an OpenAI-compatible host (GitHub
	 * Copilot), which 400s on JSON Schema `type` arrays.
	 *
	 * `"typed-root"` declares `type: "object"` on a root that omits it (a bare
	 * `anyOf` of objects) and sends that tool non-strict, because Stencil's DeepSeek
	 * route 400s with `schema must be a JSON Schema of 'type: "object"'` (issue #24278).
	 * Chat completions only. xAI must not use it: it rejects a typed root union.
	 *
	 * Default: auto-detected — `"moonshot-mfjs"` on Moonshot native hosts
	 * (api.moonshot.ai / api.kimi.com) and Kimi-family model ids on any host,
	 * since proxies (OpenRouter, custom gateways) forward schemas to Moonshot
	 * verbatim; `"grammar"` on local OpenAI-compatible backends. Set `"none"`
	 * to opt a host out.
	 */
	toolSchemaFlavor?: "moonshot-mfjs" | "grammar" | "google" | "typed-root" | "none";
	/**
	 * Stream-watchdog first-event timeout in ms.
	 * Set to `0` to allow unbounded prompt processing. Default: auto-detected
	 * (disabled for local serving engines; a loopback base URL alone keeps
	 * the transport default).
	 */
	streamFirstEventTimeoutMs?: number;
	/**
	 * Stream-watchdog idle-timeout floor in ms for slow reasoning hosts.
	 * Default: auto-detected (GLM coding-plan hosts, direct DeepSeek reasoning).
	 */
	streamIdleTimeoutMs?: number;
	/** Whether the host honors `prompt_cache_retention: "24h"` on the Responses API. Default: auto-detected (api.openai.com). */
	supportsLongPromptCacheRetention?: boolean;
	/** Whether tool schemas must be sent either all strict or all non-strict. Undefined keeps the existing per-tool mixed behavior. */
	toolStrictMode?: "all_strict" | "none";
	/** Whether request shaping may send reasoning params at all. Default: auto-detected (disabled for GitHub Copilot chat-completions). */
	supportsReasoningParams?: boolean;
	/** Capture and replay `reasoning_opaque` with its summary on chat completions. Default: false unless enabled by provider policy. */
	reasoningOpaqueReplay?: boolean;
	/** Treat `rt1.…` reasoning-field payloads as encrypted traces: hold them out of thinking text, store as redacted thinking, replay on the reasoning field. Default: false unless enabled by provider policy. */
	encryptedReasoningTrace?: boolean;
	/** Whether Responses requests may include `reasoning.summary`. Default: true except on known incompatible hosts. */
	supportsReasoningSummary?: boolean;
	/** Whether to chain OpenAI Responses turns using stored response ids. Unset uses the official-endpoint default; env and call options take precedence. */
	statefulResponses?: boolean;
	/**
	 * Whether the endpoint accepts explicit sampling parameters (`temperature`,
	 * `top_p`, `top_k`, `min_p`, penalties). OpenAI proprietary reasoning models
	 * (o-series, gpt-5+) reject them with `400 Unsupported parameter:
	 * 'temperature' is not supported with this model` on every serving host
	 * (official, Azure, GitHub Copilot). When unset, auto-detected from the
	 * model id. Default: true. Issue #5606.
	 */
	supportsSamplingParams?: boolean;
	/** Which sampling knobs the route accepts when sampling is supported. Defaults to temperature and top_p. */
	samplingParameters?: readonly SamplingParameterName[];
	/**
	 * Whether presence/frequency penalties and stop sequences may be sent.
	 * First-party xAI `/v1/responses` rejects penalty fields for every model.
	 * xAI reasoning models also reject them (and `stop`) on chat completions.
	 * When unset, auto-detected. Default: true.
	 */
	supportsPenaltyAndStopParams?: boolean;
	/** Always send a max-token field when the caller did not provide one. Default: auto-detected (Kimi-family models derive TPM limits from max_tokens). */
	alwaysSendMaxTokens?: boolean;
	/** Whether Responses-API tool-call/result history must be strictly paired. Default: auto-detected (Azure OpenAI, GitHub Copilot). */
	strictResponsesPairing?: boolean;
	/** Whether the Responses API accepts the `detail: "original"` image hint. Default: true for OpenAI, Azure OpenAI, and Codex; false for other hosts. Explicit overrides win. */
	supportsImageDetailOriginal?: boolean;
	/** Whether the Responses API accepts the native `video_read` tool and `input_video_reference` user inputs. Default: rule-detected (`true` for GPT-6.3 Astra on Responses APIs). */
	supportsVideoRead?: boolean;
	/**
	 * Whether the Responses endpoint accepts `configuration_update` input items
	 * that change `reasoning.effort` mid-conversation while the request-level
	 * effort stays pinned for prompt caching (GPT-6 family). Default:
	 * rule-detected (`true` for GPT-6 models on any host, `false` otherwise).
	 * Set `false` for custom `openai-responses` / `openai-codex-responses`
	 * endpoints that reject the item type with HTTP 400; effort changes are then
	 * sent as the top-level `reasoning.effort`.
	 */
	supportsConfigurationUpdate?: boolean;
	/**
	 * Whether the Responses WebSocket accepts `response.steer`, which queues user
	 * input into the in-flight response (GPT-6 family). Default: rule-detected.
	 * Set `false` for proxies that reject the event; steering then waits for the
	 * next request boundary.
	 */
	supportsSteering?: boolean;
	/**
	 * Whether system prompts go out as leading `developer` input items instead of
	 * the top-level `instructions` field, which GPT-6.2 and later never
	 * prompt-cache. Default: rule-detected (`true` for GPT-6.2+ on any host).
	 * Set `false` for proxies that reject `developer` items.
	 */
	uncachedInstructions?: boolean;
	/** Whether streamed reasoning deltas for the same field may repeat the full cumulative text snapshot. Default: false. */
	reasoningDeltasMayBeCumulative?: boolean;
	/**
	 * Break DeepSeek chat-template special tokens (`<｜…｜>`, `｜DSML｜`) quoted in outgoing
	 * message text, so the encoder neither rejects them (V4.1's image-placeholder
	 * guard) nor parses them as token IDs. Rule-owned: the DeepSeek class.
	 */
	neutralizeDeepseekSpecialTokens?: boolean;
	/** Drop assistant thinking blocks from replayed chat-completions history. Default: false. */
	stripThinkingHistory?: boolean;
	/** Heal leaked chat-template/tool-call/thinking markup from visible content deltas. Default: auto-detected. */
	streamMarkupHealingPattern?: OpenAIStreamMarkupHealingPattern;
	/** Whether this wire may revise already-streamed text (`stream-revision` axis). Unassigned: append-only. */
	streamRevision?: "none" | "possible";
	/** Treat an empty length-finished stream as a context-window error. Default: auto-detected. */
	emptyLengthFinishIsContextError?: boolean;
	/** Normalize tool call ids to OpenAI's 40-character limit. Default: auto-detected. */
	usesOpenAIToolCallIdLimit?: boolean;
	/**
	 * Compat deltas applied when a request actually engages thinking mode
	 * (reasoning requested and not disabled, model reasoning-capable, and not
	 * suppressed by a forced tool choice). `buildModel` materializes the full
	 * alternate view as `compat.whenThinking`; handlers pointer-swap, never
	 * spread. Default: auto-detected (OpenCode gateways, #1071/#1484).
	 */
	whenThinking?: Partial<Omit<OpenAICompat, "whenThinking">>;
	/** Kimi K3 drives reasoning through native `reasoning_effort` on Moonshot-native hosts. */
	nativeKimiK3Reasoning?: boolean;
	/** GLM-5.2 accepts Z.ai's `reasoning_effort` dialect alongside binary thinking. */
	zaiReasoningEffortDialect?: boolean;
	/** Send `thinking.clear_thinking: false` so Z.ai keeps earlier assistant reasoning in context. */
	zaiPreservedThinking?: boolean;
	/** Clamp the requested max output tokens to the model's advertised ceiling. */
	clampOutputToModelMax?: boolean;
	/** Strip image inputs before encoding (text-only serving of a multimodal id). */
	stripImageInput?: boolean;
	/** Server-side router: the response `model` names the model that served the turn. Default: false. */
	modelRouter?: boolean;
}
interface AnthropicCompat {
	/** Whether thinking requests may include `context_management` and its beta header. Default: true. */
	supportsContextManagement?: boolean;
	/**
	 * Whether the model and host support Anthropic on-demand compaction
	 * (`compact-2026-09-04` requests and signed replay). Enabled on Opus 4.6+,
	 * Sonnet 4.6+, Fable/Mythos 5+ on supported hosts. Default: false.
	 */
	supportsServerCompaction?: boolean;
	/**
	 * Whether the model supports message threads (`message-threads-2026-08-12`):
	 * later turns continue a server-held conversation and send only new
	 * messages. Enabled on Claude 4.5+ for the first-party provider; the
	 * transport still requires the official endpoint unless the caller opts in.
	 * Default: false.
	 */
	supportsMessageThreads?: boolean;
	/**
	 * Whether the model is served by the first-party Anthropic provider (its
	 * default route is the official API). Rule-owned on the provider; the
	 * compaction transport pairs it with a per-request effective-URL check
	 * because reroutes leave it stale-true. Vertex is selected by its provider
	 * contract instead. Default: false.
	 */
	firstPartyProvider?: boolean;
	/**
	 * Whether the provider honors Claude Code's `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS`
	 * kill switch, which withholds pre-release fields (`context_management`, beta
	 * tool fields, task budgets, structured-output format, `thinking.block_binding`,
	 * server compaction) with their betas. Rule-owned on the
	 * provider whose `ANTHROPIC_*` env routing Claude Code shares. Default: false.
	 */
	honorsClaudeCodeBetaKillSwitch?: boolean;
	/**
	 * Whether requests may carry `output_config.effort` (and its effort beta
	 * header). Vertex AI rejects the field/header. Default: true.
	 */
	supportsOutputEffort?: boolean;
	/**
	 * Stream-watchdog idle-timeout fallback in ms for slow reasoning hosts.
	 * Set to 0 to disable the inter-event idle watchdog entirely, matching
	 * `OpenAICompat.streamIdleTimeoutMs`.
	 *
	 * When unset, direct Anthropic streams use `PI_STREAM_IDLE_TIMEOUT_MS`,
	 * then the legacy `PI_OPENAI_STREAM_IDLE_TIMEOUT_MS` alias, then 300s.
	 */
	streamIdleTimeoutMs?: number;
	/**
	 * Drop the top-level `strict: true` field on tool definitions. Vertex AI's
	 * Anthropic-compatible endpoint rejects unknown tool fields with
	 * `tools.<n>.custom.strict: Extra inputs are not permitted`.
	 */
	disableStrictTools?: boolean;
	/**
	 * The endpoint is Amazon Bedrock's Anthropic Messages API (`/anthropic` on
	 * bedrock-runtime or bedrock-mantle). Requests drop tool `strict`, fit
	 * `metadata.user_id` to Bedrock's request-metadata pattern, and may use
	 * on-demand compaction. Detected from the model `baseUrl`; set it in
	 * models.yml `compat` for a route the URL check cannot see (a proxy, an
	 * `ANTHROPIC_BASE_URL` reroute) or to `false` to opt out.
	 */
	bedrockMessagesApi?: boolean;
	/**
	 * Map adaptive thinking (`thinking: { type: "adaptive" }`) to
	 * `{ type: "enabled", budget_tokens }`. Vertex AI rejects the `adaptive`
	 * tag with `Input tag 'adaptive' ... does not match any of the expected
	 * tags: 'disabled', 'enabled'`.
	 */
	disableAdaptiveThinking?: boolean;
	/** Whether tools may include Anthropic's per-tool eager_input_streaming flag. Default: true for the canonical Anthropic API. */
	supportsEagerToolInputStreaming?: boolean;
	/** Whether long prompt-cache retention (`ttl: "1h"`) is supported. Default: true for canonical Anthropic API. */
	supportsLongCacheRetention?: boolean;
	/**
	 * Whether mid-conversation `role: "system"` messages are accepted in the
	 * `messages` array. When unset, auto-detected from model and deployment policy.
	 */
	supportsMidConversationSystem?: boolean;
	/** Whether turn-scoped system messages accept `clear_at`. */
	supportsTurnScopedSystem?: boolean;
	/** Whether tool availability can change through system-message tool references. */
	supportsMidConversationToolChanges?: boolean;
	/**
	 * Which tools a mid-conversation tool change may define again under the same name: any, or only
	 * those an earlier change `added` (the model ignores a new definition of a top-level one). Unset:
	 * none, so a declared tool keeps its definition until the head folds.
	 */
	toolRedefinition?: "any" | "added";
	/** Whether effort can change through a per-message `output_config`. */
	supportsPerMessageEffort?: boolean;
	/**
	 * Whether the model writes progress updates between tool calls and the
	 * endpoint accepts `thinking.display: "updates"` (beta
	 * `thinking-display-updates-2026-08-18`), which returns those updates as
	 * text while keeping reasoning omitted.
	 */
	supportsThinkingDisplayUpdates?: boolean;
	/**
	 * Whether the endpoint accepts `thinking.display: "titles"` (beta
	 * `thinking-display-titles-2026-12-01`), which streams short status titles
	 * in place of each thinking block's summary.
	 */
	supportsThinkingDisplayTitles?: boolean;
	/**
	 * Whether the model withholds each thinking summary until that block's
	 * reasoning ends and sends empty `thinking_delta` events meanwhile. The
	 * stream watchdog then counts those events as progress.
	 */
	sendsThinkingHeartbeat?: boolean;
	/**
	 * Whether strict tool schemas have no limit on optional and union-typed
	 * parameters (Claude models later than 5.5).
	 */
	uncappedStrictSchemas?: boolean;
	/**
	 * Whether the endpoint accepts `thinking.block_binding` and reports
	 * `input_transformations` under the thinking-binding-controls beta.
	 */
	supportsThinkingBindingControls?: boolean;
	/**
	 * Whether the model replaces `thinking: { type: "disabled" }` with
	 * `thinking: { type: "between_tools" }` (Claude Sonnet 5.5). The disabled
	 * form is rejected with a 400; `between_tools` skips up-front thinking and
	 * only allows progress updates between tool calls.
	 */
	supportsBetweenToolsThinking?: boolean;
	/**
	 * Whether the model accepts a forced `tool_choice` (`{ type: "any" }` or
	 * `{ type: "tool", name }`). Claude Fable/Mythos 5 reject forced tool use
	 * outright ("tool_choice forces tool use is not compatible with this model");
	 * the request builder downgrades forced choices to `auto` when this is false.
	 * When unset, auto-detected from the model id. Default: true.
	 */
	supportsForcedToolChoice?: boolean;
	/**
	 * Whether the Anthropic endpoint honors `tool_choice: { type: "none" }`.
	 * MiniMax's Anthropic-compatible endpoint supports only `auto` and ignores
	 * `none` (still emitting `tool_use` when `tools` are attached); when false,
	 * `toolChoice: "none"` omits both `tools` and `tool_choice` instead.
	 * Default: unset (honors `{ type: "none" }`).
	 */
	supportsNoneToolChoice?: boolean;
	/**
	 * Whether the model accepts sampling parameters (`temperature`, `top_p`,
	 * `top_k`). Opus 4.7+ and Fable/Mythos reject them with a 400. When unset,
	 * auto-detected from the model id. Default: true.
	 */
	supportsSamplingParams?: boolean;
	/**
	 * Include a non-standard `id` field (aliasing `tool_use_id`) on
	 * `tool_result` blocks. Z.AI's Anthropic-compatible proxy deserializes
	 * tool results into a class that reads `.id` (issue #814). Default:
	 * auto-detected (Z.AI hosts).
	 */
	requiresToolResultId?: boolean;
	/**
	 * Allow configured Claude Code fingerprint headers to replace generated
	 * OAuth defaults on non-official Anthropic endpoints.
	 */
	allowAnthropicHeaderOverrides?: boolean;
	/**
	 * Replay unsigned `thinking` blocks from prior assistant turns as native
	 * thinking instead of demoting them to text. Official Anthropic enforces
	 * signature-based thinking-chain integrity, so unsigned blocks must stay
	 * text there; compatible reasoning endpoints (Z.AI, DeepSeek, …) emit
	 * unsigned blocks and expect them back as `type: "thinking"` (#2005).
	 * Default: auto-detected from provider/baseUrl and `model.reasoning`.
	 */
	replayUnsignedThinking?: boolean;
	/**
	 * Whether a thinking-mode history must carry a `thinking` block on EVERY
	 * assistant turn of the current turn. DeepSeek's Anthropic endpoint rejects
	 * the whole request (`The content[].thinking in the thinking mode must be
	 * passed back to the API.`) when any assistant turn after the last user text
	 * lacks one, including turns another upstream in the same gateway model group
	 * produced without reasoning. Presence is all it validates (the block text may
	 * be a placeholder, the signature may be empty), and only `thinking` counts —
	 * `redacted_thinking` does not, and that endpoint rejects the block outright.
	 * A model group that may fail over to such an endpoint must set this: the
	 * stricter member defines the replay contract for the group.
	 * Default: false (official Anthropic and lax proxies tolerate a turn without
	 * thinking and the block is not invented for them).
	 */
	requiresThinkingPresence?: boolean;
	/**
	 * Whether the endpoint requires `thinking.type: "enabled"` whenever the
	 * model reasons. Use for models that reject omitted or disabled thinking.
	 */
	requiresThinkingEnabled?: boolean;
	/**
	 * Prefix Anthropic built-in tool names (`web_search`, `code_execution`, ...)
	 * when they are ordinary client tools. Some Anthropic-compatible gateways
	 * intercept those exact names as server tools and return raw search/result
	 * blocks instead of normal `tool_use` calls.
	 */
	escapeBuiltinToolNames?: boolean;
	/**
	 * The configured endpoint enforces Anthropic's signature protocol on
	 * replayed thinking blocks — either the official API itself or a proxy
	 * that forwards to it (GitHub Copilot, ZenMux, Cloudflare AI Gateway's
	 * `/anthropic` route, Google Vertex's `publishers/anthropic/…`).
	 * Downstream transforms strip stale cross-model thinking signatures on
	 * these endpoints so the signing proxy doesn't 400 with
	 * `Invalid signature in thinking block` (#4297), and adaptive-thinking
	 * models keep the interleaved-thinking beta on them (#6717). Known hosts
	 * are auto-detected from provider id and baseUrl; set this to mark an
	 * opaque signing proxy the URL list can't recognize. Superset of
	 * {@link ResolvedAnthropicCompat.officialEndpoint}.
	 */
	signingEndpoint?: boolean;
	/**
	 * Inject the Claude Code identity instruction on OAuth requests. Haiku 3.5
	 * predates the framing and rejects it; class rules set `false` there.
	 */
	injectClaudeCodeInstruction?: boolean;
	/** Strip image inputs before encoding (text-only serving of a multimodal id). */
	stripImageInput?: boolean;
	/**
	 * Largest width or height a single image block may carry. The canonical
	 * Anthropic API rejects anything larger with `At least one of the image
	 * dimensions exceed max allowed size: 8000 pixels`, and the rejection
	 * poisons every retry and model fallback because the block stays in
	 * context, so the request builder downscales to this value first. Hosts
	 * with a different image contract override it. Default: 8000.
	 */
	maxImageDimension?: number;
	/**
	 * Largest base64 payload a single image block may carry, in bytes. The
	 * canonical Anthropic API measures the encoded string, not the decoded
	 * bytes (`image exceeds 10 MB maximum: 14012300 bytes > 10485760 bytes`),
	 * and an image inside {@link maxImageDimension} can still cross it, so
	 * payload size is clamped on its own. Hosts with a different image
	 * contract override it. Default: 10485760.
	 */
	maxImagePayloadBytes?: number;
	/**
	 * Drop the enabled `thinking` config and replayed thinking blocks when the
	 * conversation is not thinking-led (a proxy contract for non-interleaved
	 * budget models), and replay history without thinking blocks on every turn
	 * that sends `thinking: { type: "disabled" }`. Default: false.
	 */
	stripThinkingHistory?: boolean;
	/**
	 * Wire form of a disabled-thinking turn: omit the field, send
	 * `{ type: "disabled" }`, keep adaptive thinking, send
	 * `{ type: "between_tools" }`, or omit the field and pin effort to `low` for a
	 * model that always thinks. Unset keeps the direct-provider behavior.
	 */
	disabledThinking?: "omit" | "disabled" | "adaptive" | "between-tools" | "low-effort";
	/** The model is a fast-mode SKU: send `speed: "fast"` with the fast-mode beta. Default: false. */
	fastMode?: boolean;
	/**
	 * Host header that also carries the conversation session id. Sent alongside
	 * `x-session-id` and `X-Claude-Code-Session-Id`, never instead of them; a
	 * caller-set value wins. Default: unset.
	 */
	additiveSessionHeader?: "x-client-session-id";
}
interface BedrockCompat {
	/** Explicit disabled-thinking wire form; unset preserves the provider's existing behavior. */
	disabledThinking?: AnthropicCompat["disabledThinking"];
	/** Whether this endpoint accepts no checkpoints, automatic caching, or explicit cachePoint blocks. */
	promptCacheMode?: "none" | "automatic" | "explicit";
	/** Whether this wire may revise already-streamed text (`stream-revision` axis). Unassigned: append-only. */
	streamRevision?: "none" | "possible";
	/** Whether the model can return a readable reasoning summary (Converse `reasoning.summary`). */
	supportsReasoningSummary?: boolean;
	/** Whether explicit cachePoint blocks accept `ttl: "1h"`; omitted TTL means Bedrock's 5-minute default. */
	supportsLongPromptCacheRetention?: boolean;
	/**
	 * Bedrock-enforced minimum prompt-prefix tokens for an effective checkpoint.
	 * Capability metadata only: emitters must not estimate local token counts.
	 * Zero means no explicit checkpoints.
	 */
	promptCacheMinimumTokens?: number;
	/**
	 * Bedrock-enforced maximum explicit cache checkpoints per request.
	 * Capability metadata only; zero means no explicit checkpoints.
	 */
	promptCacheMaximumCheckpoints?: number;
	/**
	 * Stream-watchdog idle-timeout fallback in ms; 0 disables the idle watchdog.
	 * Undefined defers to `PI_STREAM_IDLE_TIMEOUT_MS`, then the legacy
	 * `PI_OPENAI_STREAM_IDLE_TIMEOUT_MS` alias, then the 300s default.
	 */
	streamIdleTimeoutMs?: number;
	/**
	 * Whether the served model accepts explicit sampling parameters
	 * (`temperature`, `topP`, …). Class rules set `false` for model lines that
	 * reject them on every host. Unassigned: accepted.
	 */
	supportsSamplingParams?: boolean;
	/**
	 * Whether the model accepts a forced `toolChoice` (`any` / `tool`). Claude
	 * Opus/Sonnet 5.5 reject it outright; the request builder downgrades forced
	 * choices to `auto` when this is false. Default: true.
	 */
	supportsForcedToolChoice?: boolean;
	/**
	 * Whether the endpoint accepts thinking-binding controls (`thinking.block_binding`,
	 * the `thinking-binding-controls-2026-08-01` beta and the `/input_transformations`
	 * response path) on prefix-bound models. Only consulted when
	 * `thinking.prefixBinding` is set; `false` omits the controls while keeping the
	 * local prefix-binding safeguards. Default: true.
	 */
	supportsThinkingBindingControls?: boolean;
	/**
	 * Whether the model supports a compaction-only Bedrock Runtime
	 * InvokeModelWithResponseStream request. Ordinary turns still use Converse.
	 */
	supportsServerCompaction?: boolean;
}
interface ResolvedBedrockCompat {
	/** See {@link BedrockCompat.disabledThinking}. */
	disabledThinking?: BedrockCompat["disabledThinking"];
	promptCacheMode: NonNullable<BedrockCompat["promptCacheMode"]>;
	/** See {@link BedrockCompat.streamRevision}. */
	streamRevision?: BedrockCompat["streamRevision"];
	/** See {@link BedrockCompat.supportsReasoningSummary}. */
	supportsReasoningSummary?: BedrockCompat["supportsReasoningSummary"];
	supportsLongPromptCacheRetention: boolean;
	promptCacheMinimumTokens: number;
	promptCacheMaximumCheckpoints: number;
	/** See {@link BedrockCompat.supportsSamplingParams}. */
	supportsSamplingParams?: boolean;
	supportsForcedToolChoice: boolean;
	/** See {@link BedrockCompat.supportsThinkingBindingControls}. */
	supportsThinkingBindingControls: boolean;
	/** See {@link BedrockCompat.supportsServerCompaction}; false unless the Bedrock model-card policy opts in. */
	supportsServerCompaction: boolean;
	/**
	 * Stream-watchdog idle-timeout fallback in ms for hosts with no keepalive
	 * events; 0 disables the idle watchdog. Undefined defers to
	 * `PI_STREAM_IDLE_TIMEOUT_MS`, then the legacy
	 * `PI_OPENAI_STREAM_IDLE_TIMEOUT_MS` alias, then the 300s default.
	 */
	streamIdleTimeoutMs?: number;
}
interface OpenRouterRouting {
	/** List of provider slugs to exclusively use for this request (e.g., ["amazon-bedrock", "anthropic"]). */
	only?: string[];
	/** List of provider slugs to try in order (e.g., ["anthropic", "openai"]). */
	order?: string[];
}
interface VercelGatewayRouting {
	/** List of provider slugs to exclusively use for this request (e.g., ["bedrock", "anthropic"]). */
	only?: string[];
	/** List of provider slugs to try in order (e.g., ["anthropic", "openai"]). */
	order?: string[];
	/** Enables Vercel AI Gateway's provider-aware automatic prompt caching. */
	caching?: "auto";
	/** Stable Responses input-item prefix to anchor for automatic caching. */
	cacheAnchorItems?: number;
	/** Requested automatic-cache lifetime for the Responses API. */
	cacheTtl?: "5m" | "1h";
}
type ResolvedToolStrictMode = NonNullable<OpenAICompat["toolStrictMode"]> | "mixed";
interface ResolvedOpenAISharedCompat {
	supportsDeveloperRole: boolean;
	supportsStrictMode: boolean;
	supportsReasoningEffort: boolean;
	trustExplicitThinkingOnly?: boolean;
	reasoningEffortMap: Partial<Record<Effort, string>>;
	supportsReasoningParams: boolean;
	supportsSamplingParams: boolean;
	samplingParameters: readonly SamplingParameterName[];
	supportsPenaltyAndStopParams: boolean;
	thinkingFormat: OpenAIReasoningFormat;
	/** Kimi Code transport selected by live per-model protocol metadata. */
	kimiApiFormat?: OpenAICompat["kimiApiFormat"];
	reasoningDisableMode: OpenAIReasoningDisableMode;
	omitReasoningEffort: boolean;
	includeEncryptedReasoning: boolean;
	filterReasoningHistory: boolean;
	disableReasoningOnForcedToolChoice: boolean;
	disableReasoningOnToolChoice: boolean;
	disableReasoningWithTools?: boolean;
	supportsToolChoice: boolean;
	supportsForcedToolChoice: boolean;
	supportsNamedToolChoice: boolean;
	reasoningContentField?: OpenAICompat["reasoningContentField"];
	mistralReasoningContentParts?: boolean;
	requiresReasoningContentForToolCalls: boolean;
	requiresReasoningContentForAllAssistantTurns: boolean;
	allowsSyntheticReasoningContentForToolCalls: boolean;
	/** See {@link OpenAICompat.syntheticReasoningContentFallback}. */
	syntheticReasoningContentFallback?: string;
	replayReasoningContent: boolean;
	qwenPreserveThinking: boolean;
	qwenTemplateReasoningEffort: boolean;
	requiresThinkingAsText: boolean;
	requiresMistralToolIds: boolean;
	requiresToolResultName: boolean;
	requiresAssistantAfterToolResult: boolean;
	/**
	 * Append a user/developer message that directly follows a tool result to
	 * that result's content instead of sending it as its own turn. Rule-owned:
	 * Gemini 4 Neon ends about half of the requests that close on user text
	 * after a function response with an empty `MALFORMED_RESPONSE`.
	 */
	foldUserAfterToolResult: boolean;
	/**
	 * Pre-wrap tool result text in a JSON object string (`{"output":…}` /
	 * `{"error":…}`). Rule-owned: OpenRouter translates raw string tool outputs
	 * into Gemini's `functionResponse.response` Struct with a loose parser that
	 * extracts `{…}`, `}…{`, JSONL, and `k: "v"` fragments and drops surrounding text.
	 */
	wrapToolResultJson: boolean;
	/**
	 * Replay each call of a multi-call assistant turn as its own assistant
	 * message followed by its result. Rule-owned: vLLM's Llama 3 chat templates
	 * reject an assistant message with more than one tool call.
	 */
	splitToolCalls: boolean;
	requiresAssistantContentForToolCalls: boolean;
	streamMarkupHealingPattern?: OpenAIStreamMarkupHealingPattern;
	/** See {@link OpenAICompat.streamRevision}. */
	streamRevision?: OpenAICompat["streamRevision"];
	/** See {@link OpenAICompat.streamFirstEventTimeoutMs}. */
	streamFirstEventTimeoutMs?: number;
	reasoningDeltasMayBeCumulative: boolean;
	emptyLengthFinishIsContextError: boolean;
	usesOpenAIToolCallIdLimit: boolean;
	promptCacheSessionHeader?: OpenAICompat["promptCacheSessionHeader"];
	sessionHeader?: OpenAICompat["sessionHeader"];
	/**
	 * Whether this model accepts explicit OpenAI prompt-cache breakpoints.
	 * Built catalog models always materialize this false-by-default value;
	 * optionality preserves hand-authored resolved compat fixtures.
	 */
	supportsPromptCacheBreakpoints?: boolean;
	/** Minimum cache lifetime supported by explicit OpenAI prompt-cache breakpoints. */
	promptCacheBreakpointTtl?: "30m";
	/** The model sits behind OpenRouter (routing prefs and max-token omission apply). */
	isOpenRouterHost: boolean;
	/** Whether this endpoint needs a max-token field even when caller did not set one. */
	alwaysSendMaxTokens: boolean;
	/** Clamp a requested output-token count to the model's advertised ceiling. */
	clampOutputToModelMax: boolean;
	openRouterRouting?: OpenAICompat["openRouterRouting"];
	/** Provider-specific wire model-id transform applied to the base id. */
	wireModelIdMode: "raw" | "cline-pass" | "firepass" | "fireworks" | "openrouter";
	/** See {@link OpenAICompat.toolSchemaFlavor}. Read by both wire paths when converting tools. */
	toolSchemaFlavor?: OpenAICompat["toolSchemaFlavor"];
	/** Strip image inputs before encoding (text-only serving of a multimodal id). */
	stripImageInput: boolean;
	/** Flatten/reject leftover root `anyOf`/`oneOf` unions in strict tool schemas (xAI's function-calling validator 400s on them). */
	rejectRootObjectUnion: boolean;
	/** Retry without strict tools when the host rejects a strict grammar as too large (OpenRouter-Anthropic compiled-grammar overflow). */
	retryWithoutStrictOnGrammarError: boolean;
}
type ResolvedOpenAICompat = ResolvedOpenAISharedCompat & Required<Omit<OpenAICompat, "supportsDeveloperRole" | "supportsReasoningEffort" | "trustExplicitThinkingOnly" | "reasoningEffortMap" | "supportsReasoningParams" | "supportsReasoningSummary" | "statefulResponses" | "supportsSamplingParams" | "samplingParameters" | "supportsPenaltyAndStopParams" | "thinkingFormat" | "kimiApiFormat" | "reasoningDisableMode" | "omitReasoningEffort" | "includeEncryptedReasoning" | "filterReasoningHistory" | "disableReasoningOnForcedToolChoice" | "disableReasoningOnToolChoice" | "disableReasoningWithTools" | "supportsToolChoice" | "supportsForcedToolChoice" | "supportsNamedToolChoice" | "reasoningContentField" | "mistralReasoningContentParts" | "requiresReasoningContentForToolCalls" | "requiresReasoningContentForAllAssistantTurns" | "allowsSyntheticReasoningContentForToolCalls" | "syntheticReasoningContentFallback" | "replayReasoningContent" | "qwenPreserveThinking" | "qwenTemplateReasoningEffort" | "requiresThinkingAsText" | "requiresMistralToolIds" | "requiresToolResultName" | "requiresAssistantAfterToolResult" | "requiresAssistantContentForToolCalls" | "stripThinkingHistory" | "streamMarkupHealingPattern" | "reasoningDeltasMayBeCumulative" | "emptyLengthFinishIsContextError" | "usesOpenAIToolCallIdLimit" | "dosePresets" | "promptCacheSessionHeader" | "sessionHeader" | "supportsPromptCacheBreakpoints" | "promptCacheBreakpointTtl" | "openRouterRouting" | "isOpenRouterHost" | "supportsStrictMode" | "supportsLongPromptCacheRetention" | "alwaysSendMaxTokens" | "clampOutputToModelMax" | "wireModelIdMode" | "vercelGatewayRouting" | "extraBody" | "toolStrictMode" | "toolSchemaFlavor" | "streamFirstEventTimeoutMs" | "streamIdleTimeoutMs" | "streamRevision" | "cacheControlFormat" | "thinkingKeep" | "strictResponsesPairing" | "supportsImageDetailOriginal" | "supportsVideoRead" | "supportsConfigurationUpdate" | "supportsSteering" | "uncachedInstructions" | "stripImageInput" | "modelRouter" | "whenThinking">> & {
	/** Present when true (`model-router #true`); unset for non-router models to keep bundled rows unchanged. */
	modelRouter?: boolean;
	vercelGatewayRouting?: OpenAICompat["vercelGatewayRouting"];
	extraBody?: OpenAICompat["extraBody"];
	cacheControlFormat?: OpenAICompat["cacheControlFormat"];
	thinkingKeep?: OpenAICompat["thinkingKeep"];
	streamIdleTimeoutMs?: number;
	stripThinkingHistory?: boolean;
	dosePresets?: OpenAICompat["dosePresets"];
	/** The configured `baseUrl` is the official OpenAI API (provider `openai`); unset otherwise. */
	officialEndpoint?: boolean;
	toolStrictMode: ResolvedToolStrictMode;
	/** The model sits behind Vercel AI Gateway. */
	isVercelGatewayHost: boolean;
	/** Send the normalized prompt-cache key as top-level `prompt_cache_key` on chat completions. */
	supportsPromptCacheKey: boolean;
	dropThinkingWhenReasoningEffort: boolean;
	/** Complete alternate view for thinking-engaged requests; swap pointers, never spread. */
	whenThinking?: ResolvedOpenAICompat;
};
interface ResolvedOpenAIResponsesCompat extends ResolvedOpenAISharedCompat {
	supportsLongPromptCacheRetention: boolean;
	strictResponsesPairing: boolean;
	supportsImageDetailOriginal: boolean;
	/** Whether the Responses endpoint accepts the native `video_read` tool and `input_video_reference` user inputs. */
	supportsVideoRead?: boolean;
	supportsObfuscationOptOut: boolean;
	/**
	 * Whether `reasoning.context: "all_turns"` (full cross-turn reasoning
	 * replay) is accepted. Rule-owned: gpt-5.4+ wire generation on the Codex
	 * transport; earlier ids reject the value.
	 */
	supportsAllTurnsReasoningContext: boolean;
	/**
	 * Whether a `configuration_update` input item may change `reasoning.effort`
	 * mid-conversation while the request-level effort stays byte-stable for
	 * prompt caching. Rule-owned: the GPT-6 family; earlier models do not
	 * support the item type.
	 */
	supportsConfigurationUpdate: boolean;
	/**
	 * Whether the WebSocket transport may send `response.steer` to deliver user
	 * input into the in-flight response. Rule-owned: GPT-6 family.
	 */
	supportsSteering: boolean;
	/**
	 * Whether the model never prompt-caches the top-level `instructions` field,
	 * so system prompts ride as leading `developer` input items on every host.
	 * Rule-owned: GPT-6.2 and later (openai/codex#62312); a host that rejects
	 * `developer` items opts out in its provider rules or `models.yml` compat.
	 */
	uncachedInstructions: boolean;
	/**
	 * Whether the model accepts developer-role `additional_tools` input items, which make tools
	 * callable from their position in the conversation. Lets a request add tools mid-conversation
	 * while top-level `tools` stays byte-stable. Rule-owned: GPT-5.4 and later; used on official
	 * endpoints only.
	 */
	supportsAdditionalTools: boolean;
	/** Which tools an `additional_tools` item may define again; see {@link AnthropicCompat.toolRedefinition}. */
	toolRedefinition?: AnthropicCompat["toolRedefinition"];
	/** Inject the `# Juice: 0 !important` developer item when reasoning is forced off (gpt-5.6+). */
	requiresReasoningOffJuiceInstruction: boolean;
	/**
	 * Whether `reasoning.summary` may be sent. First-party xAI `/v1/responses`
	 * rejects the field; handlers pass `null` so the wire omits it instead of
	 * filling `"auto"`.
	 */
	supportsReasoningSummary: boolean;
	/** Optional chaining override; unset falls back to officialEndpoint at request time. */
	statefulResponses?: boolean;
	/**
	 * Whether the host can store Responses results server-side (`store: true`).
	 * Rule-owned: hosts that keep generating after a client disconnect so a
	 * dropped stream can resume via `GET /responses/{id}`. Storage is opt-in
	 * per request (`storeResponses` stream option, else
	 * `PI_MUSE_STORE_RESPONSES`); stored runs retain prompts and outputs on the provider.
	 */
	storeResponses: boolean;
	/**
	 * Prefix the `openai-responses` handler puts on every function-tool name it
	 * declares or replays, and strips from returned calls through the request's
	 * wire-name table. Rule-owned: hosts that reject requests declaring certain
	 * exact tool names (Muse Code). Unset sends names unchanged. Other
	 * Responses-family handlers do not read it.
	 */
	toolNamePrefix?: string;
	/**
	 * `reasoning.summary` level sent when reasoning is engaged and the caller did
	 * not choose one. Rule-owned: host/model pairs whose `"auto"` summaries come
	 * back sparse; see the KDL rules for current assignments. Unset keeps
	 * `"auto"`. Ignored while `supportsReasoningSummary` is false.
	 */
	reasoningSummaryDefault?: "auto" | "detailed" | "concise";
	/**
	 * Whether the host binds native history items (`encrypted_content`, item
	 * ids) to the connection that issued them, so a new process must rebuild
	 * prior turns from message content until its first successful response.
	 * Rule-owned: GitHub Copilot.
	 */
	connectionBoundNativeHistory: boolean;
	streamIdleTimeoutMs?: number;
	vercelGatewayRouting?: OpenAICompat["vercelGatewayRouting"];
	/** The model sits behind Vercel AI Gateway's Responses endpoint. */
	isVercelGatewayHost: boolean;
	/**
	 * The configured endpoint is first-party OpenAI (`provider === "openai"` on
	 * an `api.openai.com` or unset baseUrl), or the Codex backend
	 * (`openai-codex-responses` on the default Codex baseUrl). Gates platform
	 * OpenAI's official-only Responses behavior (default-on stateful
	 * `previous_response_id` chaining and the `text.verbosity` field; the Codex
	 * adapter is not governed by either gate) and host request-size budgets.
	 */
	officialEndpoint: boolean;
	/** Run Harmony-protocol leak detection/mitigation on streamed output. */
	harmonyLeakMitigation: boolean;
	/** Responses-surface prompt-cache marker dialect (OpenRouter-Anthropic `cache_control`). */
	cacheControlFormat?: OpenAICompat["cacheControlFormat"];
}
type ResolvedOpenRouterCompat = ResolvedOpenAICompat & ResolvedOpenAIResponsesCompat;
type ResolvedAnthropicCompat = Required<Omit<AnthropicCompat, "streamIdleTimeoutMs" | "bedrockMessagesApi" | "disabledThinking" | "toolRedefinition" | "stripThinkingHistory" | "fastMode" | "additiveSessionHeader" | "maxImageDimension" | "maxImagePayloadBytes" | "supportsNoneToolChoice">> & {
	/** Disabled-thinking wire form; undefined keeps the direct-provider behavior. */
	disabledThinking?: AnthropicCompat["disabledThinking"];
	/** Which declared tools a mid-conversation change may define again; undefined means none. */
	toolRedefinition?: AnthropicCompat["toolRedefinition"];
	/** Strip thinking history on non-thinking-led and disabled-thinking turns; undefined behaves as false. */
	stripThinkingHistory?: AnthropicCompat["stripThinkingHistory"];
	/** Fast-mode SKU; undefined behaves as false. */
	fastMode?: AnthropicCompat["fastMode"];
	/** Additive host session header; undefined sends none. */
	additiveSessionHeader?: AnthropicCompat["additiveSessionHeader"];
	/** Opt-out when an Anthropic endpoint ignores `tool_choice: { type: "none" }`; undefined honors `none`. */
	supportsNoneToolChoice?: AnthropicCompat["supportsNoneToolChoice"];
	/**
	 * Largest width or height a single image block may carry. Undefined defers
	 * to the canonical Anthropic API limit applied by the request builder.
	 */
	maxImageDimension?: number;
	/**
	 * Largest base64 image payload a single block may carry, in bytes.
	 * Undefined defers to the canonical Anthropic API limit applied by the
	 * request builder.
	 */
	maxImagePayloadBytes?: number;
	/**
	 * Bedrock's Anthropic Messages API (see {@link AnthropicCompat.bedrockMessagesApi}).
	 * `true` when detected or configured; otherwise unset, so rows baked before
	 * this field keep matching.
	 */
	bedrockMessagesApi?: boolean;
	/**
	 * Stream-watchdog idle-timeout fallback in ms for slow reasoning hosts; 0 disables the idle watchdog.
	 * Undefined defers to `PI_STREAM_IDLE_TIMEOUT_MS`, then the legacy
	 * `PI_OPENAI_STREAM_IDLE_TIMEOUT_MS` alias, then 300s.
	 */
	streamIdleTimeoutMs?: number;
	/**
	 * The configured endpoint is the official first-party Anthropic API
	 * (https + exact `api.anthropic.com` host; a missing baseUrl counts as
	 * official because dispatch defaults there). Gates OAuth framing, custom
	 * env headers, and cache-TTL shaping without per-request URL parsing.
	 */
	officialEndpoint: boolean;
	/**
	 * The model is served by the first-party Anthropic provider. Unlike
	 * `officialEndpoint` (URL-derived per deployment), this is provider
	 * identity for compaction gating, always paired with a per-request
	 * effective-URL check.
	 */
	firstPartyProvider: boolean;
};
interface DevinCompat {
	/**
	 * Trust only explicit `thinking` metadata; never derive a thinking surface
	 * from model identity. A reasoning model with no explicit routed thinking
	 * resolves to `thinking: undefined` (`reasoning: true`, no controllable
	 * effort) instead of a fabricated minimal/low/medium/high ladder.
	 */
	trustExplicitThinkingOnly?: boolean;
	/**
	 * Server-side router model. Providers must resolve the router through
	 * `AssignModel` and send the returned assignment JWT with the chat request.
	 */
	modelRouter?: boolean;
	/** Whether the upstream model supports native parallel tool calls. */
	supportsParallelToolCalls?: boolean;
	/** See {@link BedrockCompat.supportsSamplingParams}. */
	supportsSamplingParams?: boolean;
	/**
	 * Smallest explicit `temperature` this wire accepts. Cascade rejects
	 * `temperature: 0` with an opaque `invalid_argument` while any positive
	 * value works, so callers that pin 0 for deterministic decoding (session
	 * titles, memory extraction) would fail and silently fall back to another
	 * model. Unset sends the caller's value through unchanged.
	 */
	temperatureFloor?: number;
}
type ResolvedDevinCompat = Required<Omit<DevinCompat, "supportsSamplingParams" | "temperatureFloor">> & Pick<DevinCompat, "supportsSamplingParams" | "temperatureFloor">;
interface GoogleCompat {
	/** Whether functionCall/functionResponse parts carry the `id` field. */
	supportsFunctionPartId?: boolean;
	/** Add the bypass sentinel to every unsigned Gemini function call. */
	requiresSkipThoughtSignature?: boolean;
	/** Add the bypass sentinel when a Gemini turn's first function call is unsigned. */
	requiresSkipThoughtSignatureOnFirstFunctionCall?: boolean;
	/**
	 * Send the bypass sentinel base64-encoded. For gateways that decode
	 * `thoughtSignature` as bytes and reject the raw literal.
	 */
	base64SkipThoughtSignature?: boolean;
	/** Whether multimodal (non-text) functionResponse parts are accepted (Gemini 3+). */
	multimodalFunctionResponse?: boolean;
	/**
	 * Accepts `toolConfig.functionCallingConfig.streamFunctionCallArguments` (Vertex,
	 * Gemini 3+), so a call's arguments can stream as `partialArgs` instead of the
	 * stream going silent until the whole call is generated. Sent only when the
	 * caller opts in (`StreamOptions.streamFunctionCallArguments`).
	 */
	streamFunctionCallArguments?: boolean;
	/** Stream-watchdog first-event timeout in ms; 0 disables it. */
	streamFirstEventTimeoutMs?: number;
	/** Stream-watchdog idle-timeout floor in ms. */
	streamIdleTimeoutMs?: number;
	/** Strip image inputs before encoding (text-only serving of a multimodal id). */
	stripImageInput?: boolean;
	/**
	 * Largest width or height a single image may carry for a Claude reader on
	 * this host (see {@link AnthropicCompat.maxImageDimension}). Setting this or
	 * {@link maxImagePayloadBytes} turns on Claude's image clamp, many-image
	 * cap included; unset leaves images as sent.
	 */
	maxImageDimension?: number;
	/**
	 * Largest base64 payload a single image may carry, in bytes (see
	 * {@link AnthropicCompat.maxImagePayloadBytes}).
	 */
	maxImagePayloadBytes?: number;
	/** See {@link BedrockCompat.supportsSamplingParams}. */
	supportsSamplingParams?: boolean;
	/** Sampling knobs reported by discovery, when known. */
	samplingParameters?: readonly SamplingParameterName[];
}
type ResolvedGoogleCompat = Required<Omit<GoogleCompat, "streamFirstEventTimeoutMs" | "streamIdleTimeoutMs" | "supportsSamplingParams" | "samplingParameters" | "base64SkipThoughtSignature" | "streamFunctionCallArguments" | "maxImageDimension" | "maxImagePayloadBytes">> & {
	streamFirstEventTimeoutMs?: number;
	streamIdleTimeoutMs?: number;
	supportsSamplingParams?: boolean;
	samplingParameters?: readonly SamplingParameterName[];
	base64SkipThoughtSignature?: boolean;
	streamFunctionCallArguments?: boolean;
	maxImageDimension?: number;
	maxImagePayloadBytes?: number;
};
interface OllamaCompat {
	/** Omit assistant thinking when the deployment rejects it in history. */
	stripThinkingHistory?: boolean;
	/** See {@link BedrockCompat.supportsSamplingParams}. */
	supportsSamplingParams?: boolean;
	/** See {@link OpenAICompat.streamMarkupHealingPattern}. Default: `thinking`. */
	streamMarkupHealingPattern?: OpenAIStreamMarkupHealingPattern;
}
type ResolvedOllamaCompat = Required<Pick<OllamaCompat, "stripThinkingHistory">> & Pick<OllamaCompat, "supportsSamplingParams" | "streamMarkupHealingPattern">;
interface GoogleInteractionsCompat {
	/**
	 * Accepts `generation_config.stream_function_call_arguments` (v1beta, Gemini 3+),
	 * so a call's arguments can stream as `arguments_delta` chunks instead of the
	 * stream going silent until the whole call is generated. Sent only when the
	 * caller opts in (`StreamOptions.streamFunctionCallArguments`).
	 */
	streamFunctionCallArguments?: boolean;
}
type ResolvedGoogleInteractionsCompat = Required<GoogleInteractionsCompat>;
type CompatConfigOf<TApi extends Api> = TApi extends "openai-completions" | "openrouter" | "openai-responses" | "azure-openai-responses" | "openai-codex-responses" | "openai-images" ? OpenAICompat : TApi extends "anthropic-messages" ? AnthropicCompat : TApi extends "bedrock-converse-stream" ? BedrockCompat : TApi extends "devin-agent" ? DevinCompat : TApi extends "google-generative-ai" | "google-vertex" ? GoogleCompat : TApi extends "google-interactions" ? GoogleInteractionsCompat : TApi extends "ollama-chat" ? OllamaCompat : undefined;
type CompatOf<TApi extends Api> = TApi extends "openrouter" ? ResolvedOpenRouterCompat : TApi extends "openai-completions" ? ResolvedOpenAICompat : TApi extends "openai-images" ? ResolvedOpenAICompat | undefined : TApi extends "openai-responses" | "azure-openai-responses" | "openai-codex-responses" ? ResolvedOpenAIResponsesCompat : TApi extends "anthropic-messages" ? ResolvedAnthropicCompat : TApi extends "bedrock-converse-stream" ? ResolvedBedrockCompat : TApi extends "devin-agent" ? ResolvedDevinCompat : TApi extends "google-generative-ai" | "google-vertex" ? ResolvedGoogleCompat : TApi extends "google-interactions" ? ResolvedGoogleInteractionsCompat : TApi extends "ollama-chat" ? ResolvedOllamaCompat : undefined;
interface SnapcompactShapeConfig {
	variant: string;
	frameSize?: number;
}
interface RemoteCompactionConfig<TApi extends Api = Api> {
	/** Enables provider-native compaction for providers not enabled by built-in policy. */
	enabled?: boolean;
	/** Adapter family used by the configured compaction endpoint. */
	api?: TApi;
	/** Absolute V1 compact endpoint URL; when omitted, the adapter derives it from the model base URL. */
	endpoint?: string;
	/** Enables Responses-stream V2 compaction for models verified to support `compaction_trigger`. */
	v2StreamingEnabled?: boolean;
	/** Absolute Responses-stream endpoint URL for V2 compaction; overrides `streamingEndpoint`. */
	v2Endpoint?: string;
	/** Absolute provider streaming endpoint URL used by V2 compaction when no dedicated endpoint is set. */
	streamingEndpoint?: string;
	/** Model id sent to the compaction endpoint when it differs from the active model id. */
	model?: string;
}
interface TokenCost {
	input: number;
	output: number;
	cacheRead: number;
	cacheWrite: number;
}
type ModelPricingStatus = "fixed" | "free" | "included" | "variable" | "unknown";
interface LongContextTokenCost extends TokenCost {
	inputThreshold: number;
	/** Whether the long-context tier starts exactly at `inputThreshold`. */
	inputThresholdInclusive?: boolean;
}
interface PeakPricingWindow {
	weekdays: readonly number[];
	startMinute: number;
	endMinute: number;
}
interface EffectiveTokenCost extends TokenCost {
	effectiveFrom: number;
	longContext?: LongContextTokenCost;
}
interface TimeBasedCost {
	offPeakMultiplier: number;
	peakWindows: readonly PeakPricingWindow[];
	effectiveRates?: readonly EffectiveTokenCost[];
}
type ModelPromptCache = Partial<Record<"short" | "long", number>>;
interface ModelCost extends TokenCost {
	longContext?: LongContextTokenCost;
	timeBased?: TimeBasedCost;
}
interface PriorityLane {
	/** Logical id the lane was listed under; `buildModel` prices it under this id's catalog rules. */
	id: string;
	/** Standard wire id → the same model's fast-lane wire id. Wire ids without an entry run at standard speed. */
	routes: Readonly<Record<string, string>>;
	/** Lane rate card. */
	cost: ModelCost;
}
declare const MODEL_TOKENIZERS: readonly [
	"claude-v3",
	"claude-v47",
	"claude-v5",
	"claude-v5-sonnet",
	"qwen3",
	"deepseek-v3",
	"kimi-k2",
	"glm5",
	"qwen2",
	"minimax",
	"llama4",
	"cl100k",
	"o200k",
	"gemma3",
	"gemma4",
	"gemini4"
];
type ModelTokenizer = (typeof MODEL_TOKENIZERS)[number];
interface ModelAccountAccess {
	/**
	 * Codex `available_access_programs.cyber`: cyber access programs this account
	 * may request on the model (`standard`, `daybreak_blue`, `daybreak_red`).
	 * Absent when the backend reported no program metadata.
	 */
	cyberPrograms?: readonly string[];
	/**
	 * Service-tier ids this account's own catalog advertised for the model
	 * (Codex `service_tiers[].id`). Tier entitlements differ per account
	 * (Ultrafast is plan-gated), while {@link Model.serviceTiers} is the union
	 * across accounts, so requests and credential selection read this list for
	 * the account in hand. Absent when the account's catalog listed no tiers.
	 */
	serviceTiers?: readonly string[];
}
interface CursorModelParameter {
	id: string;
	value: string;
}
interface CursorModelRoute {
	modelId: string;
	parameters: readonly CursorModelParameter[];
	maxMode?: boolean;
}
interface Model<TApi extends Api = Api> {
	id: string;
	/** Role-specific runner capability; omitted for ordinary chat models. */
	kind?: ModelKind;
	/**
	 * Verbatim configured kind (models.yml, `modelOverrides`, runtime
	 * registrations). `buildModel` applies it over catalog `kind` rules on every
	 * rebuild, so a configured runner keeps its role.
	 */
	kindConfig?: ModelKind;
	/** Input modalities the user configured; they outrank catalog `input-modalities` rules in every rebuild. */
	inputConfig?: InputModality[];
	/** Grounding transport supported by this chat model. */
	webSearch?: WebSearchGrounding;
	/** Cheaper same-provider model to run hosted web search in this model's place (model id or provider/id). */
	webSearchModel?: string;
	/** Whether this chat model can carry the Responses `image_generation` tool itself. */
	hostedImage?: boolean;
	/** Same-provider image model to generate images in this model's place (model id or provider/id). */
	imageModel?: string;
	/**
	 * Structured model identity resolved by the compat engine: vendor lineage
	 * class, product family, and revision. Baked into models.json rows and
	 * materialized by `buildModel` for discovered/custom specs.
	 */
	identity: ModelIdentity;
	/**
	 * Whether provider-bound private-use glyphs require reversible ASCII tokenization.
	 * Materialized by `buildModel`; request handlers read this capability instead of
	 * inferring it from the transport API.
	 */
	requiresGlyphTokenization?: boolean;
	/** Whether this model requires Cursor's tool-schema combiner projection. */
	requiresCursorToolSchemaProjection?: boolean;
	/** Whether Cursor history rebuilds this model's reasoning from its stored thinking blocks. */
	replaysCursorThinkingFromContent?: boolean;
	/** Whether advertised tool schemas occupy every model request's context (false for deferred catalogs). */
	toolSchemasInContext?: boolean;
	/** Whether this model requires tool-result images hoisted into sibling user content blocks. */
	requiresToolResultImageHoisting?: boolean;
	/**
	 * Whether the host continues a trailing assistant message verbatim instead of
	 * treating it as a completed turn (Ollama, on both its native and OpenAI-compat
	 * endpoints). Callers that need a committed output prefix (session titling)
	 * read this before appending one. Rule-owned via `supports-assistant-prefill`.
	 */
	supportsAssistantPrefill?: boolean;
	/**
	 * Model id to send on the wire when it differs from `id`. Used by catalog
	 * variants that present one upstream model under several local entries —
	 * e.g. GitHub Copilot long-context variants (`claude-opus-4.7-1m` requests
	 * upstream `claude-opus-4.7`; the tier is a client-side context budget, not
	 * a served model id). Providers MUST serialize `requestModelId ?? id`;
	 * everything local (selection, caching, usage attribution) keys on `id`.
	 */
	requestModelId?: string;
	/**
	 * Fast lane served under its own wire ids rather than a request field
	 * (Devin's `-fast` / `-priority` / `-lightning` uids). Discovery folds the
	 * lane's row into this one; the `priority` service tier (`/fast`) sends the
	 * routed wire id and bills the lane's card.
	 */
	priorityLane?: PriorityLane;
	/**
	 * `reasoning.mode` to send on OpenAI Responses-family requests. Set on
	 * generated pro aliases (`gpt-5.6-*-pro` on `openai`/`openai-codex`) that
	 * pair a base wire id (`requestModelId`) with OpenAI's pro reasoning
	 * serving path. Absent everywhere else; providers omit the wire field.
	 */
	reasoningMode?: "pro";
	name: string;
	api: TApi;
	provider: Provider;
	/**
	 * Discovery backend whose catalog policy applies when it differs from the
	 * credential-bearing provider id. Persisted so cached and rebuilt custom
	 * providers retain their transport backend's policy.
	 */
	providerType?: string;
	baseUrl: string;
	reasoning: boolean;
	/**
	 * Local text counter resolved from the model identity or supplied
	 * explicitly by a catalog/discovery source. Absent leaves local counting to
	 * the consumer's fallback policy.
	 */
	tokenizer?: ModelTokenizer;
	input: InputModality[];
	/**
	 * Decoder family used for image inputs when it has narrower format support
	 * than OMP's general image pipeline. `stb` local backends reject WebP.
	 */
	imageInputDecoder?: "stb";
	/**
	 * Most images one request may carry, from user configuration. Replaces the
	 * catalog's `image-count-budget` for hosts no rule names, such as a custom
	 * gateway in front of a vendor with a higher limit.
	 */
	imageCountBudget?: number;
	/**
	 * Snapcompact frame shape for this model, from user or extension
	 * configuration. Replaces the model line's eval default (a gateway may
	 * serve a model whose readers or network path favor another shape); an
	 * explicit `snapcompact.shape` setting still wins, and the frame stays
	 * within the host's `image-max-edge`.
	 */
	snapcompactShape?: SnapcompactShapeConfig;
	/**
	 * Native provider tool-call support. `false` is the only unsupported signal:
	 * `true` and `undefined` both mean callers may use native tools. Catalog and
	 * discovery sources should set this sparsely when an upstream explicitly
	 * reports that native tool calling is unsupported.
	 */
	supportsTools?: boolean;
	/** Whether a request may dose the model's MLP neurons, as its host's model list reports. */
	supportsDoses?: boolean;
	/** Whether this model accepts the GA OpenAI Responses `{ type: "computer" }` native tool. */
	supportsComputerUse?: boolean;
	/** Verbatim explicit computer-use support from the spec; undefined when `buildModel` inferred the runtime value. */
	supportsComputerUseConfig?: boolean;
	/** GitLab Duo Workflow root namespace selected during catalog discovery. */
	gitlabDuoWorkflowRootNamespaceId?: string;
	/** Cursor `max_mode` request flag returned by `GetUsableModels` for premium models that require max mode. */
	cursorMaxMode?: boolean;
	/**
	 * Per-wire-id `max_mode` markers for the members a collapsed Cursor row
	 * routes to, recorded by `collapseVariants` from live `GetUsableModels`
	 * rows. {@link cursorMaxMode} on a collapsed row is an OR across members,
	 * so it cannot tell a `-low` route that needs no max mode from an Opus
	 * `-fast` route that does; transports look the routed wire id up here
	 * first. Absent on raw rows (their own `cursorMaxMode` already describes
	 * their single wire id) and on bundled snapshots that predate discovery.
	 */
	cursorMaxModeRoutes?: Readonly<Record<string, boolean>>;
	/**
	 * Per-account availability recorded by multi-account discovery: provider
	 * account key (Codex: ChatGPT `chatgpt_account_id`) → that account's entitlements on this model. An account appears
	 * only when its own catalog lists the model, so credential selection can
	 * route account-gated models (e.g. `gpt-daybreak-blue-latest`) straight to eligible accounts. Absent on bundled/config rows.
	 */
	accountAccess?: Readonly<Record<string, ModelAccountAccess>>;
	/** Cursor `RequestedModel.parameters` for this model's default variant. */
	cursorModelParameters?: readonly CursorModelParameter[];
	/**
	 * Per-wire-id Cursor routes recovered from `AvailableModels`. Generic effort
	 * collapse retains these while routing selects one key at request time.
	 */
	cursorModelRoutes?: Readonly<Record<string, CursorModelRoute>>;
	/** Cursor's account-relative model price/multiplier; not a per-token USD rate. */
	cursorPrice?: number;
	/** Cursor requires data retention to invoke this model. */
	cursorRequiresDataRetention?: boolean;
	/** Cursor explicitly reports support for its Agent surface. */
	cursorSupportsAgent?: boolean;
	/** Cursor explicitly reports support for sandboxed execution. */
	cursorSupportsSandboxing?: boolean;
	cost: ModelCost;
	/**
	 * Prompt-cache entry lifetime per retention tier, in seconds. Populated only
	 * for providers whose cache-expiry and replay behavior has been validated
	 * for cache warming (direct Anthropic: 5m / 1h). A missing entry means the
	 * provider's cache behavior is unknown — such models are never warmed.
	 * Custom models and provider overrides opt in via models.yml `promptCache`.
	 */
	promptCache?: ModelPromptCache;
	/**
	 * Verbatim configured lifetimes (models.yml, `modelOverrides`, runtime
	 * registrations). `buildModel` applies them over catalog `prompt-cache`
	 * rules on every rebuild; `{}` keeps warming disabled.
	 */
	promptCacheConfig?: ModelPromptCache;
	/**
	 * Interpretation of an all-zero token-rate card. Omitted zero-rate cards
	 * are unknown; any non-zero rate is always treated as fixed pricing.
	 */
	pricingStatus?: Exclude<ModelPricingStatus, "fixed">;
	/** Premium Copilot requests charged per user-initiated request (defaults to 1). */
	premiumMultiplier?: number;
	/** Speech runners: voice sent when the caller names none (gateways may reject a voiceless request). */
	voice?: string;
	/** Speech runners: the only output formats the endpoint returns; absent means any {@link SpeechFormat}. */
	speechFormats?: SpeechFormat[];
	contextWindow: number | null;
	/** Preserve the host's supplied window instead of applying inferred expansion or reference-price caps. */
	contextWindowAuthoritative?: boolean;
	/** The long-context price tier does not cap the runtime context window when extended context is off. */
	longContextWindowUncapped?: boolean;
	/** Optional larger prompt window available when extended context is enabled. */
	maxContextWindow?: number;
	maxTokens: number | null;
	/**
	 * When `true`, providers MUST omit `max_output_tokens` (Responses) /
	 * `max_tokens` / `max_completion_tokens` (Completions) from the outbound
	 * request and let the upstream API decide the per-response cap. `maxTokens`
	 * is still used locally for budgeting (compaction, context promotion); only
	 * the wire field is suppressed.
	 *
	 * Use this for proxies (notably Ollama) that forward to a backend whose true
	 * output limit OMP cannot discover — sending the wrong value triggers 400s
	 * from the upstream provider.
	 */
	omitMaxOutputTokens?: boolean;
	/**
	 * `side-turn-cache` of this model as its gateway, extension, or `models.yml`
	 * states it, ahead of the rules. Read through `compat/side-turn-cache.ts`.
	 */
	sideTurnCache?: "always" | "turn-end" | "never";
	/** `handoff-session` as the gateway serving this row reports it, ahead of the local rules. */
	handoffSession?: "fork" | "live";
	headers?: Record<string, string>;
	/**
	 * Materialize config-backed headers immediately before a request. Catalog
	 * inspection never invokes this hook; transports receive a cloned model
	 * whose `headers` is a plain resolved record and whose hook is removed.
	 */
	resolveHeaders?: (signal?: AbortSignal) => Promise<Record<string, string> | undefined>;
	/**
	 * Streaming transport override. When `"pi-native"`, `streamSimple` routes
	 * the request to the model's `baseUrl` via the auth-gateway's
	 * `POST /v1/pi/stream` endpoint instead of dispatching the per-API
	 * provider client. The `baseUrl` must point at an `omp auth-gateway`
	 * (or compatible) host; `headers.Authorization` (or `apiKey` resolved by
	 * the registry) carries the gateway bearer.
	 *
	 * Used by containerized omp installs (e.g. robomp slots) to route every
	 * LLM call through a sidecar gateway that holds the real provider
	 * credentials. The provider's roster and model metadata (pricing, context
	 * window, thinking config, …) come from the gateway's `GET /v1/pi/models`
	 * (`piNativeModelManagerOptions`), falling back to the local catalog when
	 * the gateway predates that route.
	 */
	transport?: "pi-native";
	/** Standard Responses is opt-in and catalog-gated; either model/request false vetoes true. Codex keeps its independent policy. */
	preferWebsockets?: boolean;
	/**
	 * Codex discovery's `use_responses_lite` (codex-rs sends Responses Lite for these models).
	 * Informational: omp's turns and compaction both use full Responses unless `PI_CODEX_RESPONSES_LITE` opts in.
	 */
	useResponsesLite?: boolean;
	/** Explicit Codex `supported_reasoning_levels` evidence. Absent lists defer to the bundled policy. */
	supportsPersistentThinking?: boolean;
	/** Codex turn budget for a user-selected persistent turn, in seconds. */
	persistentTurnBudget?: {
		budgetSeconds: number;
		refreshIntervalSeconds?: number;
	};
	/**
	 * Service-tier ids the provider advertises for this model (Codex discovery
	 * `service_tiers[].id`, or an OpenAI-compatible `/v1/models` row's
	 * `service_tiers`, e.g. `priority`, `ultrafast`). Absent when the provider
	 * publishes no per-model tier list.
	 */
	serviceTiers?: readonly string[];
	/** Preferred model to switch to when context promotion is triggered (model id or provider/id). */
	contextPromotionTarget?: string;
	/** Preferred model to use only for compaction (model id or provider/id); the active session model is unchanged. */
	compactionModel?: string;
	/** Provider-native compaction endpoint configuration. */
	remoteCompaction?: RemoteCompactionConfig<TApi>;
	/** Provider-assigned priority value (lower = higher priority). */
	priority?: number;
	/**
	 * Per-service-tier cost multipliers baked from the `service-tier-cost`
	 * catalog axis (e.g. `{ priority: 2.5 }`). Absent tiers use the API-generic
	 * defaults, and a tier with no published price stays at 1x.
	 */
	serviceTierCost?: Readonly<Partial<Record<"flex" | "priority" | "ultrafast", number>>>;
	/**
	 * Provider-supplied one-line blurb for this model. Set only when an upstream
	 * ships one (Devin's `GetCliModelConfigs`); never synthesized locally.
	 */
	description?: string;
	/** Upstream marks this model as newly released. */
	isNew?: boolean;
	/** Upstream marks this model as beta / preview quality. */
	isBeta?: boolean;
	/** Authenticated catalog marks this as the account's default; the startup pick prefers it over `default-model`. */
	isProviderDefault?: boolean;
	/** Upstream marks this model as one of its recommended picks. */
	isRecommended?: boolean;
	/** Canonical thinking capability metadata for this model. */
	thinking?: ThinkingConfig;
	/** Intelligence score delivered by the model catalog. */
	int?: number | null;
	/** Catalog-estimated output speed in tokens per second. */
	tps?: number | null;
	/**
	 * Fully-resolved compatibility record, materialized once by `buildModel`.
	 * Protocol handlers read fields; they never detect, resolve, or allocate.
	 */
	compat: CompatOf<TApi>;
	/** Verbatim sparse compat from the spec (user/config intent), for introspection only. */
	compatConfig?: CompatConfigOf<TApi>;
	/**
	 * Which shape to use when exposing the Codex `apply_patch` tool to this model.
	 * Generated catalog policy sets `"freeform"` for first-party GPT-5 Responses
	 * models that support OpenAI custom tools with a Lark grammar. The freeform
	 * variant sends a raw patch string with no JSON envelope.
	 * - `"function"` or undefined: JSON function-tool with `{input: string}` (spec §1.2).
	 */
	applyPatchToolType?: "freeform" | "function";
	/**
	 * Edit-tool description density for this model. `"compact"` selects the
	 * terse mode prompt (all operations and invariants preserved) for hosts
	 * where per-request prompt bytes are the dominant cost. Generated catalog
	 * policy sets it; the edit tool falls back to the full prompt when unset.
	 */
	editPromptVariant?: "full" | "compact";
	/**
	 * Force OAuth-style request shaping for providers whose API key prefix doesn't
	 * match an OAuth token (e.g. routing Anthropic traffic through a proxy that
	 * expects Claude Code framing). When true, the streaming layer sets
	 * `options.isOAuth = true` for the underlying provider call.
	 */
	isOAuth?: boolean;
	/**
	 * Amazon Bedrock Guardrail id or ARN attached to every Converse request for
	 * this model. Set from `providers.amazon-bedrock.guardrailIdentifier`; the
	 * streaming layer forwards it as `options.guardrailIdentifier` so accounts
	 * that gate `bedrock:InvokeModel*` on the `bedrock:GuardrailIdentifier`
	 * condition key stop returning an explicit deny.
	 */
	guardrailIdentifier?: string;
	/** Bedrock guardrail version. Defaults to `"DRAFT"` at request time when unset. */
	guardrailVersion?: string;
	/** Bedrock guardrail trace verbosity. */
	guardrailTrace?: "enabled" | "disabled" | "enabled_full";
	/**
	 * Bedrock invocation-log tags attached to every Converse request for this
	 * model. Set from `providers.<provider>.requestMetadata`; the Bedrock
	 * transport reads it directly and validates it against AWS's limits.
	 */
	requestMetadata?: Record<string, string>;
}
interface RichTextPixelSize {
	readonly w: number;
	readonly h: number;
}
type RichTextAtom = {
	readonly type: "secret";
	readonly id: string;
	readonly n?: number;
	readonly ephemeral?: boolean;
	readonly ref?: string;
} | {
	readonly type: "image";
	readonly n: number;
	/** Session-scoped wire reference number (`$$IMG<ref>$$`), assigned at submission. */
	readonly ref?: number;
	readonly dims?: RichTextPixelSize;
	readonly blob?: string;
	readonly link?: string;
} | {
	readonly type: "video";
	readonly n: number;
	/** Session-scoped wire reference number (`$$VID<ref>$$`), assigned at submission. */
	readonly ref?: number;
	readonly dims?: RichTextPixelSize;
	readonly blob?: string;
	readonly link?: string;
} | {
	readonly type: "audio";
	readonly n: number;
	/** Session-scoped wire reference number (`$$AUD<ref>$$`), assigned at submission. */
	readonly ref?: number;
	readonly duration?: number;
	/** Normalized 0–1 amplitude peaks for waveform rendering in composer chips and hovercards. */
	readonly waveform?: readonly number[];
	readonly link?: string;
} | {
	readonly type: "paste";
	readonly n: number;
	/** Session-scoped wire reference number (`$$ATT<ref>$$`), assigned at submission for wrapped attachments. */
	readonly ref?: number;
	readonly content: RichText;
	readonly wrapped?: boolean;
} | {
	readonly type: "model";
	readonly selector: string;
	readonly agent?: string;
	readonly name: string;
} | {
	readonly type: "skill";
	readonly name: string;
	readonly path?: string;
} | {
	readonly type: "mention";
	readonly url: string;
	readonly category: string;
	readonly label: string;
	readonly fallbackLabel?: string;
	readonly agent?: string;
};
type RichTextNode = {
	readonly type: "md";
	readonly data: string;
} | RichTextAtom;
type RichTextPart = string | RichTextNode;
type RichText = RichTextPart | readonly RichText[];
type ShellTraceBytes = string | number[];
type ShellTraceNodeKind = "and_or" | "pipeline" | "simple" | "brace" | "subshell" | "if" | "while" | "until" | "for" | "arith_for" | "select" | "case" | "arith" | "cond" | "func_def" | "coproc" | "assign" | "word";
type ShellTraceResolved = "function" | "intrinsic" | "tool" | "native" | "device" | "self_shell" | "external" | "not_found" | "none";
type ShellTraceState = "pending" | "running" | "ok" | "fail" | "skipped";
interface ShellTraceRedir {
	fd: number;
	op: string;
	target: ShellTraceBytes;
}
interface ShellTraceDiag {
	code: string;
	message: ShellTraceBytes;
}
interface ShellTraceNode {
	k: ShellTraceNodeKind;
	/** Byte span relative to the unit source. */
	lo: number;
	hi: number;
	/** Parent node id; absent for the root. */
	p?: number;
	state: ShellTraceState;
	/** CmdStart count. */
	runs?: number;
	/** CmdStart − CmdEnd. */
	live?: number;
	/** Status of the last CmdEnd. */
	st?: number;
	/** CmdEnds with a non-zero status. */
	fails?: number;
	/** Sum of `dur_ns` over the ended runs. */
	ns?: number;
	/** `t_ns` of the last CmdStart, relative to RunStart. */
	at?: number;
	/** Last CmdExpanded argv (each arg ≤ 256 bytes, ≤ 64 args). */
	argv?: ShellTraceBytes[];
	/** The full argv length when `argv` was cut. */
	argc?: number;
	/** Last CmdExpanded assigns. */
	env?: [
		ShellTraceBytes,
		ShellTraceBytes
	][];
	res?: ShellTraceResolved;
	redirs?: ShellTraceRedir[];
	/** Pipestatus of the last CmdEnd. */
	pipe?: number[];
	/** Last IterStart n. */
	iter?: number;
	/** LoopEnd iterations. */
	iters?: number;
	/** Last Branch decision. */
	taken?: boolean;
	/** A Background event named this node. */
	bg?: boolean;
	/** Last Spawn pid. */
	pid?: number;
	/** Actual last command completion timestamp and trace revision. */
	end_ns?: number;
	end_seq?: number;
}
interface ShellTraceUnit {
	/** Byte offset of the unit inside `script`; absent when the unit is not part of the script. */
	at?: number;
	/** 1-based script line. */
	line: number;
	/** Exact UTF-8 source byte length, including heredocs; absent in older traces. */
	bytes?: number;
	/** The unit's source; present only for unlocated units (an eval or function body). */
	source?: ShellTraceBytes;
	/** Opaque canonical native syntax archive. Only omp-shell may interpret it. */
	syntax?: unknown;
	/** Compiler-known wrapper bytes removed from this unit's displayed source. */
	projection?: number;
	/** Script a callout (`timeout`, `git`, `xargs`, …) ran for its operands, or a script file run in place of the program a command named (`ENOEXEC`); its calling command stands for it. */
	callout?: boolean;
	/** Command (unit index, node id) that ran this unit's script when the script is not literal in it: `eval "$x"`, `.`, a nested shell's file. */
	runner?: {
		unit: number;
		node: number;
	};
	nodes: ShellTraceNode[];
}
interface ShellTraceCommandTag {
	/** Actual engine field: descendant vprocs without a root run queue use 0.
	 * Do not reject those tags; capture generation and explicit fork events
	 * establish run ownership, while vpid/seq distinguish the producer. */
	run: number;
	vpid: number;
	seq: number;
}
interface ShellTraceOutputContributor {
	t_ns: number;
	bytes: number[];
	command?: ShellTraceCommandTag;
	vpid?: number;
	u?: number;
	n?: number;
}
interface ShellTraceHistoryEvent {
	/** Trace revision, including coalesced output growth. */
	seq: number;
	/** Measured monotonic engine/host nanoseconds since RunStart, like node.at. */
	t_ns: number;
	/** Original engine event sequence; absent for Output callbacks. */
	event_seq?: number;
	/** Zero-based actual minimizer segment submission; lifecycle entries remain real engine events. */
	segment?: number;
	/** The last real root RunEnd finalized the entire logical segmented call. */
	logicalEnd?: boolean;
	/** Actual host outcome after output/close draining, without replacing engine status. */
	logicalStatus?: number;
	/** Actual emitting vproc, present on semantic entries even without a command tag. */
	vpid?: number;
	kind: "CmdStart" | "CmdExpanded" | "CmdEnd" | "Pipeline" | "Branch" | "IterStart" | "LoopEnd" | "Background" | "FuncEnter" | "FuncExit" | "Assign" | "RunStart" | "RunEnd" | "Output" | "Diag" | "Exit" | "ErrExit" | "Spawn";
	u?: number;
	n?: number;
	command?: ShellTraceCommandTag;
	status?: number;
	dur_ns?: number;
	pipestatus?: number[];
	argv?: ShellTraceBytes[];
	assigns?: [
		ShellTraceBytes,
		ShellTraceBytes
	][];
	resolved?: ShellTraceResolved;
	redirs?: ShellTraceRedir[];
	name?: ShellTraceBytes;
	value?: ShellTraceBytes;
	full_len?: number;
	scope?: string;
	iteration?: number;
	iterations?: number;
	taken?: boolean;
	construct?: string;
	/** `Output` text is always a string (undecodable bytes arrive as U+FFFD); `Diag` text is run bytes. */
	text?: ShellTraceBytes;
	contributors?: ShellTraceOutputContributor[];
	/** Final visible capture descriptor; merged stderr uses stdout's descriptor. */
	fd?: number;
	pid?: number;
}
interface ShellTrace {
	v: 1;
	/** Semantic/output revision, including assignments/coalesced bytes; monotonic poll key. */
	seq: number;
	/** Root RunEnd status; absent while running. */
	status?: number;
	/** Actual root vproc, even if history trimming removed its RunStart. */
	rootVpid?: number;
	/** Run clock (ns since RunStart) at the last folded event. */
	t_ns: number;
	/** The command text given at construction. */
	script: string;
	/** Compiled units, in announce order. Scripts read at runtime (`.`, `eval`, a nested
	 * shell's file) are kept for their first 1,024 syntax nodes and 64 KiB of source; every
	 * later such unit, and every function defined in one, shares one unit without source,
	 * syntax or nodes, whose events are not journaled. */
	units: ShellTraceUnit[];
	/** Newest ≤20,000 semantic/output records, ≤2 MiB visible output and ≤8 MiB retained payload.
	 * Adjacent output from the same execution may coalesce; its seq changes
	 * when text grows. Consumers must replace the full journal on revision. */
	history?: ShellTraceHistoryEvent[];
	/** True when any replay record or output byte was evicted. */
	historyTruncated?: boolean;
	/** The last ≤ 8 diagnostics. */
	diags?: ShellTraceDiag[];
}
type TspTone = "neutral" | "accent" | "info" | "success" | "warning" | "error" | "pending" | "muted" | "user";
type TspTapeState = "run" | "ok" | "err";
interface TspTapeCommand {
	/** Epoch ms it began. */
	t0: number;
	/** Epoch ms it ended; absent while it runs. */
	t1?: number;
	state: TspTapeState;
	/** The program its literal command word names (`rg`, `python3`); absent when that word expands at run time. */
	name?: string;
	/** Its source on one line: `rg -n 'fn main' src`. */
	label: string;
	/** How many times it ran, when more than once. */
	runs?: number;
}
interface AgentProgress {
	index: number;
	id: string;
	agent: string;
	status: "pending" | "running" | "completed" | "failed" | "aborted";
	task: string;
	description?: string;
	lastIntent?: string;
	currentTool?: string;
	currentToolArgs?: string;
	/** Argument key selected for the display preview, when known. */
	currentToolArgsKey?: string;
	/** Intent the model attached to the current call; undefined when that call carried none. */
	currentToolIntent?: string;
	currentToolStartMs?: number;
	/** Slowest finished and oldest running bash invocations, for the Work Tape's highlight. */
	currentToolCommands?: TspTapeCommand[];
	recentTools: {
		tool: string;
		args: string;
		argsKey?: string;
		intent?: string;
		isError?: boolean;
		/** Lines an edit call added and removed, by its diff; absent for other calls and failed ones. */
		added?: number;
		removed?: number;
		/** Long-running bash invocation selected from the finished call's trace. */
		commands?: TspTapeCommand[];
		endMs: number;
	}[];
	recentOutput: string[];
	toolCount: number;
	/** Count of assistant requests (assistant message_end events) across the run. Drives the soft request budget guard. */
	requests: number;
	/** Cumulative input + output + cacheWrite tokens across all turns. Excludes cacheRead (re-reads cached context every turn, making cumulative sum misleading). */
	tokens: number;
	/**
	 * Current per-turn occupied context: the latest assistant message's
	 * provider-reported `usage.contextTokens` when present, else its billable
	 * `totalTokens` minus orchestration tokens (the same accounting session
	 * compaction uses). This is the number to compare against `contextWindow` —
	 * what compaction decides on, what the user typically reads as "how full
	 * is the context". Distinct from `tokens`, which is a lifetime
	 * billing-volume counter.
	 */
	contextTokens?: number;
	/** Model's context window in tokens, when known. Lets the UI render `<curr>/<window>` gauges. */
	contextWindow?: number;
	/** Cumulative billing cost in USD, accumulated incrementally from message_end events. */
	cost: number;
	durationMs: number;
	/** Resolved model display string in the form `<provider>/<id>`, optionally suffixed with `:<thinkingLevel>` when the level was set explicitly. Undefined when the model could not be resolved. */
	resolvedModel?: string;
}
interface DpopPublicJwk {
	kty: "EC";
	crv: "P-256";
	x: string;
	y: string;
}
interface DpopPrivateJwk extends DpopPublicJwk {
	d: string;
}
type OAuthCredentials = {
	refresh: string;
	access: string;
	expires: number;
	enterpriseUrl?: string;
	projectId?: string;
	email?: string;
	accountId?: string;
	apiEndpoint?: string;
	/**
	 * GitHub Copilot: the account meters usage in AI credits
	 * (`token_based_billing`), so requests record no premium-request estimate.
	 * Read at login and from each Copilot quota fetch; absent when unknown.
	 */
	tokenBasedBilling?: boolean;
	/**
	 * Organization/workspace the token is scoped to (e.g. an Anthropic org
	 * UUID). Lets one account email hold
	 * credentials for multiple subscriptions.
	 */
	orgId?: string;
	/** Human-readable organization name for display (may embed the email). */
	orgName?: string;
	/**
	 * Account residency region (e.g. `"eu"`), when the provider is
	 * region-partitioned. Captured at login; refreshed identity may update it
	 * when the account migrates, while failed lookups preserve the stored value.
	 * Residency selects the API host, not inference eligibility. For Kiro, the
	 * API region the login routes to.
	 */
	region?: string;
	/**
	 * Kiro AWS SSO-OIDC client binding (IAM Identity Center / Builder ID). Refresh
	 * must reuse the registered client at `oidc.{kiroOidcRegion}`; a row without
	 * `kiroClientId` is a Google/GitHub sign-in refreshed by the Kiro auth service.
	 */
	kiroClientId?: string;
	kiroClientSecret?: string;
	kiroOidcRegion?: string;
	/** Kiro profile ARN the login routes by; absent for Builder ID. Embeds the AWS account id, so never displayed. */
	kiroProfileArn?: string;
	/**
	 * DPoP (RFC 9449) private key the refresh token is bound to, generated at
	 * sign-in. Every refresh signs a proof with it.
	 */
	dpopKey?: DpopPrivateJwk;
	/** Latest `DPoP-Nonce` the token endpoint issued, so the next refresh skips its challenge. */
	dpopNonce?: string;
	/**
	 * Epoch ms of the interactive login that minted this grant. Set by
	 * `AuthStorage.oauth.login`; token refreshes preserve it. Providers with an
	 * absolute grant lifetime (Anthropic expires the whole refresh-token
	 * family ~30 days after authorization regardless of rotation) estimate
	 * re-login deadlines from it when {@link refreshExpires} is unknown.
	 */
	authorizedAt?: number;
	/**
	 * Epoch ms the server says the refresh token, and with it the login, ends.
	 * Set at login from the token response; a refresh can only bring it forward
	 * (see `mergeRefreshedCredential`).
	 */
	refreshExpires?: number;
	/**
	 * Space-separated scopes the token endpoint granted at login (`scope` in
	 * the token response), when the rule maps them. Lets callers skip features
	 * a narrower grant cannot use, such as Anthropic's 1-year login without
	 * `user:file_upload`. Absent on rows minted before scopes were recorded.
	 */
	scope?: string;
};
interface UsageModelShare {
	modelId: string;
	usedPercentage: number;
}
type ApiKeyCredential = {
	type: "api_key";
	key: string;
	source?: "login";
};
type OAuthCredential = {
	type: "oauth";
} & OAuthCredentials;
type AuthCredential = ApiKeyCredential | OAuthCredential;
interface StoredAuthCredential {
	id: number;
	provider: string;
	credential: AuthCredential;
	disabledCause: string | null;
}
type CacheControlEphemeral = {
	type: "ephemeral";
	ttl?: "1h" | "5m";
	/** Claude Code prompt-caching-scope beta: shares the breakpoint across sessions. */
	scope?: "global";
};
type Base64ImageSource = {
	type: "base64";
	media_type: "image/jpeg" | "image/png" | "image/gif" | "image/webp";
	data: string;
};
type URLImageSource = {
	type: "url";
	url: string;
};
type FileImageSource = {
	type: "file";
	file_id: string;
};
type ImageSource = Base64ImageSource | URLImageSource | FileImageSource;
type TextBlockParam = {
	type: "text";
	text: string;
	cache_control?: CacheControlEphemeral | null;
};
type ImageBlockParam = {
	type: "image";
	source: ImageSource;
	cache_control?: CacheControlEphemeral | null;
};
type ToolUseBlockParam = {
	type: "tool_use";
	id: string;
	name: string;
	input: unknown;
	cache_control?: CacheControlEphemeral | null;
};
type ToolResultBlockParam = {
	type: "tool_result";
	tool_use_id: string;
	content?: string | Array<TextBlockParam | ImageBlockParam>;
	is_error?: boolean;
	cache_control?: CacheControlEphemeral | null;
};
type ServerToolUseBlockParam = {
	type: "server_tool_use";
	id: string;
	name: string;
	input?: Record<string, unknown> | null;
	[key: string]: unknown;
};
type WebSearchToolResultBlockParam = {
	type: "web_search_tool_result";
	tool_use_id: string;
	content: unknown;
	[key: string]: unknown;
};
type ToolSearchToolResultBlockParam = {
	type: "tool_search_tool_result";
	tool_use_id: string;
	content: unknown;
	[key: string]: unknown;
};
type ToolChangeReferenceParam = {
	type: "tool_reference";
	name: string;
};
type ToolChangeDefinitionParam = {
	type: "tool_definition";
	definition: Tool;
};
type ToolAdditionBlockParam = {
	type: "tool_addition";
	tool: ToolChangeReferenceParam | ToolChangeDefinitionParam;
};
type ToolRemovalBlockParam = {
	type: "tool_removal";
	tool: ToolChangeReferenceParam;
};
type ThinkingBlockParam = {
	type: "thinking";
	thinking: string;
	signature: string;
};
type RedactedThinkingBlockParam = {
	type: "redacted_thinking";
	data: string;
};
type FallbackBlockParam = {
	type: "fallback";
	from: {
		model: string;
	};
	to: {
		model: string;
	};
};
type CompactionBlockParam = {
	type: "compaction";
	content: string;
	/** Opaque signed tool changes from a compaction response. */
	tool_changes?: Record<string, unknown>[];
	signature?: string;
	encrypted_content?: string | null;
	cache_control?: CacheControlEphemeral | null;
};
type ContentBlockParam = TextBlockParam | ImageBlockParam | ToolUseBlockParam | ToolResultBlockParam | ServerToolUseBlockParam | WebSearchToolResultBlockParam | ToolSearchToolResultBlockParam | ToolAdditionBlockParam | ToolRemovalBlockParam | ThinkingBlockParam | RedactedThinkingBlockParam | FallbackBlockParam | CompactionBlockParam;
type MessageParam = {
	role: "user" | "assistant" | "system";
	content: string | ContentBlockParam[];
	/** Turn-scoped system-message lifetime. */
	clear_at?: "never" | "next_user_message";
	/** Per-message effort override. */
	output_config?: OutputConfig;
};
type ToolInputSchema = {
	type: "object";
	properties?: unknown | null;
	required?: string[] | null;
	[k: string]: unknown;
};
type Tool = {
	name: string;
	description?: string;
	input_schema: ToolInputSchema;
	cache_control?: CacheControlEphemeral | null;
	/** Structured-outputs beta: enforce the schema as a strict grammar. */
	strict?: boolean;
	/** Fine-grained tool streaming beta: stream tool input as it is generated. */
	eager_input_streaming?: boolean;
	/** Withhold this tool until a later `tool_addition` block references it. */
	defer_loading?: boolean;
};
type ToolChoiceAuto = {
	type: "auto";
	disable_parallel_tool_use?: boolean;
};
type ToolChoiceAny = {
	type: "any";
	disable_parallel_tool_use?: boolean;
};
type ToolChoiceTool = {
	type: "tool";
	name: string;
	disable_parallel_tool_use?: boolean;
};
type ToolChoiceNone = {
	type: "none";
};
type ToolChoice = ToolChoiceAuto | ToolChoiceAny | ToolChoiceTool | ToolChoiceNone;
type Metadata = {
	user_id?: string | null;
};
type ThinkingBlockBinding = {
	prefix_mismatch_behavior: "drop_block" | "error";
};
type ThinkingDisplay = "summarized" | "omitted" | "updates" | "titles";
type ThinkingConfigEnabled = {
	type: "enabled";
	budget_tokens: number;
	/** Opus 4.7+ reasoning display mode. */
	display?: ThinkingDisplay;
	/** Preserved-thinking prefix mismatch policy. */
	block_binding?: ThinkingBlockBinding;
};
type ThinkingConfigDisabled = {
	type: "disabled";
};
type ThinkingConfigAdaptive = {
	type: "adaptive";
	/** Opus 4.7+ reasoning display mode. */
	display?: ThinkingDisplay;
	/** Preserved-thinking prefix mismatch policy. */
	block_binding?: ThinkingBlockBinding;
};
type ThinkingConfigBetweenTools = {
	type: "between_tools";
};
type ThinkingConfigParam = ThinkingConfigEnabled | ThinkingConfigDisabled | ThinkingConfigAdaptive | ThinkingConfigBetweenTools;
type OutputConfig = {
	/** Adaptive-thinking effort level (effort beta). */
	effort?: "low" | "medium" | "high" | "xhigh" | "max" | null;
	/** Structured format, excluded on compaction requests. */
	format?: unknown;
	/** Task-budgets beta. */
	task_budget?: TokenTaskBudget | null;
};
type FallbackParam = {
	model: string;
	max_tokens?: number;
	thinking?: ThinkingConfigParam;
	output_config?: OutputConfig;
	speed?: "fast";
};
type CompactionEdit = {
	type: "compact_20260112";
	/** `input_tokens` is the only trigger; `value` must be at least 50,000. */
	trigger?: {
		type: "input_tokens";
		value: number;
	};
	pause_after_compaction?: boolean;
	/** Replaces the API's default summarization prompt entirely. */
	instructions?: string;
};
type ContextManagement = {
	edits: Array<{
		type: "clear_thinking_20251015";
		keep: "all";
	} | CompactionEdit>;
};
type OnDemandCompaction = {
	type: "summarize";
	instructions?: string;
};
type ThreadParam = {
	type: "create";
} | {
	type: "continue";
	previous_message_id: string;
};
type MessageCreateParams = {
	model: string;
	messages: MessageParam[];
	max_tokens: number;
	system?: string | TextBlockParam[];
	temperature?: number;
	top_p?: number;
	top_k?: number;
	stop_sequences?: string[];
	stream?: boolean;
	tools?: Tool[];
	tool_choice?: ToolChoice;
	metadata?: Metadata;
	thinking?: ThinkingConfigParam;
	output_config?: OutputConfig;
	/** Fast-mode beta: realization of priority service tier. */
	speed?: "fast";
	/** Claude Code context-management beta. */
	context_management?: ContextManagement;
	/** On-demand compaction request, mutually exclusive with context_management. */
	compaction?: OnDemandCompaction;
	/** Google Cloud rawPredict carries Anthropic beta names in the body. */
	anthropic_beta?: string[];
	/**
	 * Server-side fallback beta chain — up to three fallback models the API
	 * retries when a classifier blocks the primary. Required companion beta
	 * header: `server-side-fallback-2026-06-01`.
	 */
	fallbacks?: FallbackParam[];
	/** Fallback credit token redeemed from a prior refusal (`fallback-credit-2026-06-01` / `fallback-credit-2026-07-01`). */
	fallback_credit_token?: string;
	/** Message threads beta: start or continue a server-held conversation. */
	thread?: ThreadParam;
	/** Cache-diagnosis beta (`cache-diagnosis-2026-04-07`): the response this request follows. */
	diagnostics?: {
		previous_message_id: string | null;
	};
};
type MessageCreateParamsStreaming = MessageCreateParams & {
	stream: true;
};
type StopDetails = {
	type: string;
	category?: string | null;
	explanation?: string | null;
	fallback_credit_token?: string | null;
	fallback_has_prefill_claim?: boolean | null;
};
declare const kStreamingPartialJson: unique symbol;
interface TokenTaskBudget {
	type: "tokens";
	total: number;
	remaining?: number;
}
type MessageAttribution = "user" | "agent";
type NativeToolMarker = {
	type: "computer";
} | {
	type: "video_read";
	execution: "client";
};
type ServiceTier = "auto" | "default" | "flex" | "scale" | "priority" | "ultrafast";
declare const SERVICE_TIER_FAMILIES: readonly [
	"openai",
	"anthropic",
	"google",
	"devin"
];
type ServiceTierFamily = (typeof SERVICE_TIER_FAMILIES)[number];
type ServiceTierByFamily = Partial<Record<ServiceTierFamily, ServiceTier>>;
interface ProviderRetry {
	/** Epoch ms the wait began. */
	at: number;
	/** 1-based number of the attempt that failed. */
	attempt: number;
	/** Attempts the provider makes before surfacing the failure; undefined when it does not bound them. */
	maxAttempts?: number;
	/** HTTP status of the failed attempt, when it got a response. */
	status?: number;
	/** First line of the failure (at most 200 characters), when it has one. */
	reason?: string;
	/** Wait before the next attempt (ms). */
	delayMs: number;
}
interface NeuronDose {
	readonly layer: number;
	readonly neuron: number;
	readonly dose: number;
}
interface ModelDoses {
	readonly modelId: string;
	readonly neurons: readonly NeuronDose[];
}
interface TextContent {
	type: "text";
	text: string;
	textSignature?: string;
	/**
	 * Where `text` of a signed Anthropic Messages turn differs from what the model
	 * wrote: it copied defused markup, which is stored restored
	 * (`utils/tool-markup-defuse.ts`). Replay puts the spaces back, so the turn's
	 * signature still covers its text. Never sent to a provider.
	 */
	restoredMarkup?: RestoredMarkup;
}
interface RestoredMarkup {
	/** Length of the text they were taken out of; any other length means the text was rewritten since. */
	length: number;
	/** Ascending offsets into that text, one per space. */
	offsets: number[];
}
interface ThinkingContent {
	type: "thinking";
	thinking: string;
	thinkingSignature?: string;
	itemId?: string;
	/**
	 * `true`: `thinking` is a provider-written summary of the model's reasoning
	 * (OpenAI Responses `summary_text`, Gemini thought summaries). `false`: the
	 * wire delivered it as the reasoning itself, not marked as a summary
	 * (chat-completions reasoning fields, Responses `reasoning_text`, Devin
	 * `thinking`); whether that is the full trace is vouched for per family by
	 * the catalog's `portable-reasoning`. Unset when provenance is unknown,
	 * including turns recorded before parsers set it. Only `false` blocks
	 * replay natively on another host.
	 */
	summary?: boolean;
	/**
	 * `true`: the block is narration — prose the model addressed to the user
	 * between tool calls, which the provider returned as a signed thinking block
	 * (Anthropic connector-text summarization). It stays a thinking block for
	 * replay; user-facing surfaces present it as answer text.
	 */
	narration?: boolean;
	/**
	 * `true`: the block came back from a request whose thinking config, as
	 * actually sent (after any per-model fallback), returns no reasoning text:
	 * Anthropic `display: "updates"` or Sonnet 5.5's `type: "between_tools"`.
	 * There a block with text is a progress update the model wrote for the user
	 * between tool calls; user-facing surfaces show it as a status line, not
	 * reasoning. Under `summarized`, updates are indistinguishable from
	 * reasoning and stay unflagged. Replay is unaffected.
	 */
	progressUpdate?: boolean;
	/**
	 * `true`: `thinking` holds short status titles, one per line, that the provider
	 * wrote in place of a summary (Anthropic `thinking.display: "titles"`). They
	 * describe the reasoning without carrying it, so only the signed block replays.
	 */
	titles?: boolean;
	/**
	 * How long the model spent on this block (ms), from its `thinking_start` to its
	 * `thinking_end` on the stream ({@link AssistantMessageEventStream} stamps it), so a
	 * transcript replayed from history still reads the time. Unset for a block cut off
	 * before it ended, or recorded before it was measured. Never sent to a provider.
	 */
	duration?: number;
}
interface RedactedThinkingContent {
	type: "redactedThinking";
	data: string;
}
interface AnthropicFallbackContent {
	type: "fallback";
	from: {
		model: string;
	};
	to: {
		model: string;
	};
}
interface AnthropicServerToolContent {
	type: "anthropicServerTool";
	block: {
		type: "server_tool_use";
		id: string;
		name: "web_search" | "tool_search_tool_regex" | "tool_search_tool_bm25";
		input?: Record<string, unknown> | null;
		[key: string]: unknown;
	} | {
		type: "web_search_tool_result" | "tool_search_tool_result";
		tool_use_id: string;
		content: unknown;
		[key: string]: unknown;
	};
}
interface ProviderFileReference {
	provider: "openai" | "anthropic" | "google";
	id?: string;
	uri?: string;
	expiresAt?: number;
}
interface ImageContent {
	type: "image";
	data: string;
	mimeType: string;
	/**
	 * OpenAI-only resolution hint. `"original"` preserves native resolution
	 * (required for snapcompact frames, whose glyphs do not survive the
	 * default `auto` downscale). Providers without a detail knob ignore it.
	 */
	detail?: "auto" | "low" | "high" | "original";
	/** Provider-native file reference preferred only by its matching provider. */
	providerFile?: ProviderFileReference;
	/**
	 * Optional https mirror of `data`, served by a caller-run blob server.
	 * Providers whose API fetches remote images send this URL instead of the
	 * base64 payload; every other provider ignores it. `data` remains the
	 * source of truth — the URL must serve exactly those bytes, and callers
	 * are responsible for keeping it stable across turns (prefix caches hash
	 * the URL string, and Anthropic silently forgets images when a resent
	 * turn differs byte-wise).
	 */
	url?: string;
}
interface AudioContent {
	type: "audio";
	/** Base64-encoded audio bytes. */
	data: string;
	/** Audio media type (e.g. `audio/mpeg`, `audio/wav`, `audio/mp4`, `audio/ogg`, `audio/webm`, `audio/pcm`). */
	mimeType: string;
	/** Optional audio format descriptor (required for headerless `audio/pcm`). */
	format?: {
		type: string;
		sampleRate?: number;
	};
	/** Probed duration in seconds, when available. */
	durationSeconds?: number;
	/** Local path or `local://` session URL where the source file is kept. */
	sourcePath?: string;
}
interface VideoReferenceContent {
	type: "video";
	/** Client video identifier (1..64 UTF-8 bytes) referenced by `input_video_reference` and `video_read` calls. */
	videoId: string;
	/** Local path or `local://` session URL where the video file is kept. */
	sourcePath: string;
	/** Container MIME type (e.g. `video/mp4`). */
	mimeType: string;
	/** Contact-sheet preview image used for UI display and fallback on models that cannot take the video. */
	preview?: ImageContent;
	/** Base64 bytes, loaded only into a request to a model that takes inline video; never stored in history. */
	data?: string;
	/** Optional probed stream metadata. */
	metadata?: {
		durationSeconds?: number;
		width?: number;
		height?: number;
		sourceFps?: number;
		hasAudio?: boolean;
		/** File size in bytes. */
		fileSize?: number;
	};
}
type UserContentBlock = TextContent | ImageContent | AudioContent | VideoReferenceContent;
type ComputerAction = {
	type: "click";
	button: "left" | "right" | "wheel" | "back" | "forward";
	x: number;
	y: number;
	keys?: string[] | null;
} | {
	type: "double_click";
	x: number;
	y: number;
	keys: string[] | null;
} | {
	type: "drag";
	path: Array<{
		x: number;
		y: number;
	}>;
	keys?: string[] | null;
} | {
	type: "keypress";
	keys: string[];
} | {
	type: "move";
	x: number;
	y: number;
	keys?: string[] | null;
} | {
	type: "screenshot";
} | {
	type: "scroll";
	x: number;
	y: number;
	scroll_x: number;
	scroll_y: number;
	keys?: string[] | null;
} | {
	type: "type";
	text: string;
} | {
	type: "wait";
};
interface ComputerSafetyCheck {
	id: string;
	code?: string | null;
	message?: string | null;
}
interface ComputerToolCallMetadata {
	type: "computer";
	providerItemId: string;
	actions: ComputerAction[];
	pendingSafetyChecks: ComputerSafetyCheck[];
}
interface VideoMetadataToolCallMetadata {
	type: "video_metadata";
	providerItemId: string;
	execution: "client" | "server";
	videoId?: string;
	fileId?: string;
}
interface VideoReadFrameCrop {
	x: number;
	y: number;
	width: number;
	height: number;
}
interface VideoReadFrameSize {
	width: number;
	height: number;
}
interface VideoReadFrameOptions {
	fps: number;
	crop?: VideoReadFrameCrop | null;
	size?: VideoReadFrameSize | null;
}
interface VideoReadToolCallMetadata {
	type: "video_read";
	providerItemId: string;
	execution: "client" | "server";
	videoId?: string;
	fileId?: string;
	startSeconds: number;
	endSeconds: number;
	modalities: ("frames" | "audio")[];
	frames?: VideoReadFrameOptions | null;
	compression?: number | null;
}
type ToolCallProviderMetadata = ComputerToolCallMetadata | VideoMetadataToolCallMetadata | VideoReadToolCallMetadata;
type ComputerScreenshotRef = {
	type: "computer_screenshot";
	image_url: string;
	file_id?: never;
} | {
	type: "computer_screenshot";
	file_id: string;
	image_url?: never;
};
interface ComputerToolResultMetadata {
	type: "computer";
	screenshot: ComputerScreenshotRef;
	acknowledgedSafetyChecks: ComputerSafetyCheck[];
}
interface VideoMetadataWireOutput {
	duration_seconds: number;
	width: number;
	height: number;
	source_fps?: number | null;
	has_audio: boolean;
}
interface VideoMetadataToolResultMetadata {
	type: "video_metadata";
	execution: "client" | "server";
	output: VideoMetadataWireOutput | string;
}
interface VideoReadFrameWireOutput {
	timestamp_seconds: number;
	image_url: string;
}
interface VideoReadAudioWireOutput {
	start_seconds: number;
	audio_url: string;
}
interface VideoReadMediaWireOutput {
	frames?: VideoReadFrameWireOutput[] | null;
	audio?: VideoReadAudioWireOutput | null;
}
interface VideoReadToolResultMetadata {
	type: "video_read";
	execution: "client" | "server";
	output: VideoReadMediaWireOutput | string;
	/** Text sent to the model after the result, whose output has no field for it. */
	note?: string;
}
type ToolResultProviderMetadata = ComputerToolResultMetadata | VideoMetadataToolResultMetadata | VideoReadToolResultMetadata;
interface ToolCall {
	type: "toolCall";
	id: string;
	name: string;
	arguments: Record<string, unknown>;
	[kStreamingPartialJson]?: string;
	thoughtSignature?: string;
	intent?: string;
	/**
	 * Verbatim in-band syntax block that produced this synthetic `ptc_*` call.
	 * Present only for owned prompt/tool-call formats; provider-native calls omit it.
	 */
	rawBlock?: string;
	/**
	 * Original wire-level name when the tool was invoked via OpenAI's custom-tool
	 * mechanism (e.g., `apply_patch`). Set by `openai-responses` on receive so
	 * the history-replay path can re-emit the call as `custom_tool_call` with
	 * its paired tool-result as `custom_tool_call_output`. Absent for regular
	 * JSON function tools.
	 */
	customWireName?: string;
	/** Responses API namespace for namespaced function and custom tools. */
	namespace?: string;
	/** Provider-native metadata required to execute and faithfully replay this call. */
	providerMetadata?: ToolCallProviderMetadata;
}
type StopReason = "stop" | "length" | "toolUse" | "error" | "aborted";
interface OpenAIResponsesHistoryPayload {
	type: "openaiResponsesHistory";
	provider?: string;
	dt?: boolean;
	items: Array<Record<string, unknown>>;
	/**
	 * Set on a turn whose request was retried after the server refused replayed
	 * encrypted reasoning (key rotation, another credential). That retry carried
	 * no encrypted reasoning from earlier turns, and later requests omit it too,
	 * so the refused blobs are never sent again.
	 */
	encryptedReasoningFloor?: boolean;
}
type AnthropicOutputEffort = "low" | "medium" | "high" | "xhigh" | "max";
type AnthropicToolChange = {
	type: "tool_addition";
	name: string;
	definition?: Tool$1;
} | {
	type: "tool_removal";
	name: string;
};
interface AnthropicMessagePayload {
	type: "anthropicMessage";
	clearAt?: "never" | "next_user_message";
	effort?: AnthropicOutputEffort;
	toolChanges?: AnthropicToolChange[];
}
interface AnthropicRequestControls {
	/**
	 * `context.messages.length` of the request that produced this response, i.e. the
	 * response's own index. A record found at another index belongs to a history that was
	 * rewritten before it (compaction, dropped messages) and is not replayed as controls.
	 */
	messageIndex: number;
	/** Present when the request kept a stable tool declaration (`supportsMidConversationToolChanges`). Source tool names, not wire names. */
	tools?: {
		/** Top-level `tools` in wire order. */
		declared: string[];
		/** Subset of `declared` sent with `defer_loading: true`. */
		deferred: string[];
		/** Tools active at the end of the request, in `context.tools` order. */
		active: string[];
		/** Definitions this request sent by value after its history, as sent, so later requests replay them. */
		redefined?: Tool$1[];
	};
	/** Present when the request kept a stable effort (`supportsPerMessageEffort`); `null` = API default. */
	effort?: {
		topLevel: AnthropicOutputEffort | null;
		tail: AnthropicOutputEffort | null;
	};
}
interface AnthropicCompactionPayload {
	type: "anthropicCompaction";
	/** Provider that produced the summary; only that provider replays it natively. */
	provider: string;
	content: string;
	/** Signature of an on-demand block; replayed verbatim. */
	signature?: string;
	/** Net tool changes across the summarized range; covered by the signature, replayed verbatim. */
	toolChanges?: Record<string, unknown>[];
	/** Legacy threshold block state (`compact-2026-01-12`); replay-only. */
	encryptedContent?: string;
	/**
	 * Harness-appended file metadata (`<files>` section) kept out of the
	 * byte-identical block. The converter replaces the summary message with the
	 * block and skips its text, so it replays this as a user message after the
	 * block's retained tail: before the first message created after the summary.
	 */
	filesText?: string;
	/**
	 * File metadata of earlier summaries whose replay position lies inside this
	 * summary's retained tail. Retained messages must reach the API unchanged,
	 * so each keeps replaying where it did: before the first message created
	 * after `after` (the earlier summary's commit time).
	 */
	retainedFiles?: AnthropicCompactionFiles[];
	/**
	 * Set on summaries whose retained tail replays unchanged: file metadata
	 * after the tail, earlier metadata at `retainedFiles`. Summaries persisted
	 * without it keep their original layout (metadata after the first retained
	 * turn), since later thinking was signed against those bytes.
	 */
	exactTail?: true;
}
interface AnthropicCompactionFiles {
	text: string;
	/** Replays before the first message created after this time (ms). */
	after: number;
}
interface CursorHistoryPayload {
	type: "cursorHistory";
	/** Wire route the records were written under, as sent (requested model, details id, max mode, parameters). */
	wireRoute: string;
	/** Digest of the turn's opening user message, content and paired tool results when recorded; a rewritten turn rebuilds instead. */
	digest: string;
	/** Record bytes (UTF-8 JSON) in conversation order; each blob id is the SHA-256 of its bytes. */
	records: string[];
}
interface AntigravityCliCheckpoint {
	steps: number;
	generations: number;
	executions: number;
}
interface AntigravityCliPayload {
	type: "antigravityCli";
	/** agy conversation (ACP session) the step ran in. */
	conversationId: string;
	/** Structural digest of the transcript through this message. */
	digest: string;
	/** Present on the step that ended agy's turn. */
	checkpoint?: AntigravityCliCheckpoint;
}
type ProviderPayload = OpenAIResponsesHistoryPayload | AnthropicMessagePayload | AnthropicCompactionPayload | CursorHistoryPayload | AntigravityCliPayload;
interface ProviderInputTransformation {
	type: string;
	path?: string;
	reason?: string;
	[key: string]: unknown;
}
interface UserMessage {
	role: "user";
	content: string | UserContentBlock[];
	/** Structured prompt; projected to provider content only at the request boundary. */
	richText?: readonly RichTextPart[];
	/** Original sender and body of a parent-agent IRC steer, for transcript presentation only. */
	parentIrc?: {
		from: string;
		body: string;
	};
	/** True if the message was injected by the system (e.g., auto-continue). */
	synthetic?: boolean;
	/** True when injected mid-turn as a steer; consumed by the agent's pre-LLM transform to wrap it for emphasis. Never rendered. */
	steering?: boolean;
	/** The user wrote this input during a live voice call; it does not return the answer to the screen. */
	duringLiveCall?: true;
	/** True when the provider delivered this steer into the response it was streaming (`response.steer`). Display-only; never sent. */
	liveSteered?: boolean;
	/** Timestamp of a client-side history rewrite represented by this message. */
	historyRewriteAt?: number;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** Provider-specific opaque payload used to reconstruct transport-native history. */
	providerPayload?: ProviderPayload;
	timestamp: number;
}
interface DeveloperMessage {
	role: "developer";
	content: string | UserContentBlock[];
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** True if the message was injected by the system (e.g., auto-continue) and initiates a fresh run rather than continuing the current one. */
	synthetic?: boolean;
	/** True when the synthetic prompt was a deliberate operator action (`.`, `c` continue shortcut) rather than an automatic continuation — its timestamp is the turn's prompt time. */
	userInitiated?: boolean;
	/** Provider-specific opaque payload used to reconstruct transport-native history. */
	providerPayload?: ProviderPayload;
	/**
	 * Set only on the message the OpenAI Responses provider inserts for a developer-role
	 * `additional_tools` input item (see {@link ResponsesToolControls}); never stored.
	 */
	additionalTools?: Tool$1[];
	timestamp: number;
}
interface ResponsesToolControls {
	/**
	 * `context.messages.length` of the request that produced this response, i.e. the response's
	 * own index. A record found at another index belongs to a rewritten history and is not replayed.
	 */
	messageIndex: number;
	/** Top-level `tools` in wire order. */
	declared: string[];
	/** Tools this request added in an `additional_tools` item placed right before its response. */
	added: string[];
	/** Tools that item defined again, as sent, so later requests replay them. */
	redefined?: Tool$1[];
}
type AssistantRetryRecoveryKind = "credential" | "model" | "wait" | "plain";
type AssistantRetryRecovery = {
	kind: "auto-retry";
	status: "recovered";
	attempt: number;
	recoveredAt: string;
	recovery: AssistantRetryRecoveryKind;
	note: string;
	supersededBy?: {
		timestamp: number;
		responseId?: string;
		provider: string;
		model: string;
	};
} | {
	kind: "auto-retry";
	status: "superseded";
	attempt: number;
	recovery: AssistantRetryRecoveryKind;
	note: string;
};
interface ContextSnapshot {
	promptTokens: number;
	nonMessageTokens: number;
	/**
	 * Estimated tool-schema tokens included in `nonMessageTokens` (0 when the
	 * model defers schemas server-side). Lets a later model whose schema policy
	 * differs rebase the provider anchor instead of inheriting its schemas.
	 */
	toolSchemaTokens?: number;
	/** Estimated prompt tokens removed by local history rewrites after this provider snapshot was recorded. */
	historyRewriteTokensRemoved?: number;
	/**
	 * Compaction epoch current when this snapshot's provider request was recorded.
	 * A later compaction bumps the session epoch, so an anchor whose epoch is
	 * older than the current in-flight snapshot describes pre-compaction history
	 * and must not override the rebased estimate.
	 */
	compactionEpoch?: number;
	lastMessageTimestamp?: number;
}
interface RefusalStreamEvent {
	/** Monotonic milliseconds from the request start specified by the timeline's clock. */
	elapsedMs: number;
	event: string;
	index?: number;
	blockType?: string;
	deltaType?: string;
	/** UTF-16 code units in the observed primary block-start or delta string; zero is meaningful. */
	chars?: number;
	toolName?: string;
	toolId?: string;
	messageId?: string;
	stopReason?: string;
	category?: string;
	inputTokens?: number;
	cacheReadTokens?: number;
	cacheWriteTokens?: number;
	outputTokens?: number;
	reasoningTokens?: number;
	replayed?: boolean;
	incomplete?: boolean;
}
interface RefusalTimeline {
	/** SSE decoder dispatch versus an already-decoded transport iterator (not reconstructed SSE). */
	readonly source: "sse" | "sdk";
	/** Dispatch of the returned response's fetch, or messages.create for an opaque transport. */
	readonly clock: "fetch" | "client";
	/** Epoch milliseconds at this response's clock origin (performance.timeOrigin + monotonic start). */
	readonly startedAt: number;
	readonly events: readonly RefusalStreamEvent[];
}
interface AssistantMessage {
	role: "assistant";
	content: (TextContent | ThinkingContent | RedactedThinkingContent | AnthropicFallbackContent | AnthropicServerToolContent | ImageContent | ToolCall)[];
	api: Api;
	provider: Provider;
	model: string;
	/** Stored credential row that produced this turn; absent for external or unknown keys. */
	credentialId?: number;
	contextSnapshot?: ContextSnapshot;
	retryRecovery?: AssistantRetryRecovery;
	responseId?: string;
	/** Provider request id (Anthropic's `request-id` response header); provider support asks for it when a request is refused or fails. */
	requestId?: string;
	/** Payload-free stream observations of this refused response; present only with dumpRefusals. */
	refusalTimeline?: RefusalTimeline;
	/**
	 * Name of the upstream provider an aggregator routed this request to, as
	 * reported in the response (e.g. OpenRouter's top-level `provider` field:
	 * `"OpenAI"`, `"Anthropic"`, `"Together"`). Distinct from `provider`, which
	 * is the configured gateway we called (`"openrouter"`). Undefined for direct
	 * providers that expose no such field.
	 */
	upstreamProvider?: string;
	/**
	 * Concrete model that produced this turn when it is knowable independently
	 * of the requested id: reported by a router that selected one, or recovered
	 * from a signed thinking block (Anthropic signatures name the serving
	 * model). Compared against `model` to notice a gateway serving something
	 * other than what was requested.
	 */
	upstreamModel?: string;
	/**
	 * Service tier the provider reported serving this turn, when the API echoes
	 * one (`response.service_tier`), falling back to the tier the request carried
	 * when the response omits the echo. Absent when the provider reports no tier
	 * or the echo cannot be trusted (proxies). This is the tier the turn actually
	 * ran on, which is what cost, premium-request, and speed accounting key on —
	 * the session's live setting may already have changed.
	 */
	serviceTier?: ServiceTier;
	usage: Usage;
	/**
	 * Visible output tokens a history rewrite (shake) has since removed from
	 * `content`. `usage.output` still counts them, so a replay estimate subtracts
	 * them to keep the turn's reasoning without recharging the removed text.
	 */
	elidedOutputTokens?: number;
	stopReason: StopReason;
	stopDetails?: StopDetails | null;
	errorMessage?: string;
	/** Stable recovery-classification text when errorMessage includes display-only diagnostics. */
	errorClassificationMessage?: string;
	/** True only when an exact request-body-read timeout failed on a full Responses replay, not a previous-response delta. */
	requestBodyReadTimeoutFullReplay?: boolean;
	/** Per-tool abort messages used when an aborted assistant turn needs different placeholder results per tool call. */
	toolCallAbortMessages?: Record<string, string>;
	/** HTTP status surfaced by the provider when the request failed. Populated by every provider's catch block alongside `errorMessage` so consumers (auth retry, telemetry, UI) can branch without regex-scraping the message. */
	errorStatus?: number;
	/** Structured machine-readable error classifier; see `utils/error-id.ts` for bit layout and helpers. */
	errorId?: number;
	/**
	 * True when the failure is a usage limit the provider stated for `model` alone
	 * (a per-model quota pool): credential bookkeeping blocks only that model and
	 * the credential's other models keep serving. Set from `AIError.markModelScopedLimit`.
	 */
	errorModelScoped?: boolean;
	/**
	 * True when the agent loop ended the turn with this error itself (for example, after the model
	 * kept missing a soft tool requirement), so no provider request failed.
	 */
	errorFromAgentLoop?: boolean;
	/**
	 * True when the run threw this error and nothing marks it as a provider failure (no HTTP status,
	 * no error kind): a bug, hook, or gate in the harness, not a failed request. The agent logs its stack.
	 */
	errorInternal?: boolean;
	/**
	 * True when the provider rejected the request because it requires a shorter
	 * history, even if the request fits the local context window. Routes directly
	 * to history compaction without retry, fallback-model switch, or context promotion.
	 */
	errorRequiresCompaction?: boolean;
	/**
	 * Stable identifiers for request features the provider silently dropped
	 * during this turn (e.g. `"priority"`). Set when a server-side rejection
	 * triggered an in-provider fallback retry that succeeded without the
	 * feature. Callers can use this to sync user-facing toggles back to the
	 * server's actual state.
	 */
	disabledFeatures?: string[];
	/** Provider-reported input rewrites such as dropped bound-thinking blocks. */
	inputTransformations?: ProviderInputTransformation[];
	/**
	 * Controls an Anthropic request declared, recorded on its response so later
	 * requests over the same transcript replay a byte-identical prefix.
	 */
	requestControls?: AnthropicRequestControls;
	/** Tool declaration an OpenAI Responses request kept stable; see {@link ResponsesToolControls}. */
	responsesToolControls?: ResponsesToolControls;
	/** Provider-specific opaque payload used to reconstruct transport-native history. */
	providerPayload?: ProviderPayload;
	/** In-memory fallback credit handle attached when a refusal response carries a fallback credit token. */
	fallbackCreditHandle?: AnthropicFallbackCreditHandle;
	/** On a refusal: how many of other models' reasoning blocks the refused request replayed as text. */
	demotedReasoningBlocks?: number;
	timestamp: number;
	duration?: number;
	ttft?: number;
	/** Local wall-clock time the response finished streaming (ms since epoch); stamped by the session at message_end so prompt→yield timing never depends on provider-reported duration. */
	completedAt?: number;
	/** Retries the provider made on its own before this response, oldest first; stamped by the session at message_end. */
	providerRetries?: ProviderRetry[];
	/**
	 * Longest silence of the stream (ms): the widest gap between data frames after the
	 * first, or from the last one (the response headers, when no frame came) to the end.
	 * Stamped by the session at message_end, only when it reached the session's notice threshold.
	 */
	longestSilenceMs?: number;
}
interface ToolResultMessage<TDetails = unknown> {
	role: "toolResult";
	toolCallId: string;
	toolName: string;
	content: UserContentBlock[];
	details?: TDetails;
	isError: boolean;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** Timestamp when output was pruned (ms since epoch). Undefined if unpruned. */
	prunedAt?: number;
	/**
	 * Timestamp when output was structurally compacted (ms since epoch). Kept
	 * separate from `prunedAt` so a tighter pass can still escalate it to full elision.
	 */
	compactedAt?: number;
	/**
	 * Timestamp when this tool result and its paired toolCall block were collapsed
	 * out of LLM context together (ms since epoch). Persisted for transcript display,
	 * omitted from provider requests and token counts.
	 */
	collapsedAt?: number;
	/**
	 * Set when this result is the stub left behind by collapsing a paired
	 * `toolCall` exchange: the call keeps an empty argument object and this
	 * result carries a one-line note. Unlike `collapsedAt`, a stub still reaches
	 * the provider — dropping it would orphan the kept `toolCall` — so it is
	 * excluded from collapse planning without being hidden from the request.
	 */
	collapsedStub?: boolean;
	/** Provider-native metadata required to faithfully replay this result. */
	providerMetadata?: ToolResultProviderMetadata;
	/**
	 * Tool-declared: this result carried no information worth retaining once
	 * consumed (zero matches, elapsed wait). Compaction passes may elide it.
	 * Never set together with isError.
	 */
	useless?: boolean;
	/**
	 * Tool-declared: the call was a poll with nothing to wait for. The loop guard
	 * counts repeated empty polls toward its threshold even when the poll tool
	 * is exempt. Never set together with isError.
	 */
	noop?: boolean;
	timestamp: number;
}
type Message = (UserMessage | DeveloperMessage | AssistantMessage | ToolResultMessage) & {
	/** When shake rewrote this part of the prefix for subsequent turns. */
	shakeRewriteAt?: number;
};
type TJsonSchema = Record<string, unknown>;
type TSchema = Type | TJsonSchema;
interface ToolCallExample<TArgs = Record<string, unknown>> {
	caption?: string;
	call: TArgs;
}
interface ToolCompareExample<TArgs = Record<string, unknown>> {
	caption?: string;
	bad: TArgs;
	good: TArgs;
}
interface ToolNoteExample {
	caption: string;
	note?: string;
}
type ToolExample<TArgs = Record<string, unknown>> = ToolCallExample<TArgs> | ToolCompareExample<TArgs> | ToolNoteExample;
interface CustomToolFormat {
	syntax: "lark" | "regex";
	definition: string;
}
interface Tool$1<TParameters extends TSchema = TSchema> {
	name: string;
	description: string;
	parameters: TParameters;
	/** If true, tool is strictly typed and validated against the parameters schema before execution */
	strict?: boolean;
	/** Withhold this Anthropic tool until a `tool_addition` message references it. */
	deferLoading?: boolean;
	/**
	 * Optional grammar constraint for OpenAI custom-tool emission.
	 * When set, providers that support grammar-constrained tools (currently only
	 * `openai-responses` against models with the right capability flag) may emit
	 * this tool as `{type: "custom", format: {type: "grammar", …}}` instead of a
	 * JSON function tool. Other providers ignore the field.
	 */
	customFormat?: CustomToolFormat;
	/**
	 * Optional wire-level name used when this tool is emitted as a custom tool
	 * (e.g. OpenAI's `{type: "custom"}` shape). Models trained on specific tool
	 * names — like GPT-5 on `apply_patch` — need to see that exact name on the
	 * wire, but it may differ from the harness-internal `name`. The agent-loop
	 * dispatcher matches both `name` and `customWireName` so returned tool
	 * calls route correctly. Absent for regular JSON function tools.
	 */
	customWireName?: string;
	/** Selects a provider-native hosted tool instead of a JSON-schema function tool. */
	native?: NativeToolMarker;
	/**
	 * The tool's string arguments are an edit payload whose parser reads `@@:open`, `@@:find`,
	 * `@@:rep` … rows as headers (omp's sloppy edit). A request offering such a tool shows every
	 * model those headers defused, and what the model copies into this tool's arguments stays
	 * defused: the payload's parser takes a copied header as text, never as another file or
	 * operation. Other tools get the original bytes. The parser takes one zero-width space out of
	 * every defused header it reads, so a payload that bypassed the request's defusing (written by
	 * code, an eval cell's tool call) loses one from a header it holds literally.
	 */
	editPayload?: boolean;
	/**
	 * Illustrative calls/notes; the AI layer renders them into an `<examples>`
	 * block in the model's native tool-call syntax and appends to the wire
	 * description. Author `call`/`bad`/`good` as plain argument objects WITHOUT
	 * `i` — when intent tracing injects `i` into the schema, the renderer adds
	 * a placeholder `i` automatically. Type each tool's `examples` against its
	 * own schema (e.g. `readonly ToolExample<typeof schema["type"]>[]`).
	 */
	examples?: readonly ToolExample[];
}
type AssistantMessageEvent = {
	type: "start";
	contentIndex?: undefined;
	partial: AssistantMessage;
} | {
	type: "text_start";
	contentIndex: number;
	partial: AssistantMessage;
} | {
	type: "text_delta";
	contentIndex: number;
	delta: string;
	partial: AssistantMessage;
} | {
	type: "text_end";
	contentIndex: number;
	content: string;
	partial: AssistantMessage;
} | {
	type: "thinking_start";
	contentIndex: number;
	partial: AssistantMessage;
} | {
	type: "thinking_delta";
	contentIndex: number;
	delta: string;
	partial: AssistantMessage;
} | {
	type: "thinking_end";
	contentIndex: number;
	content: string;
	partial: AssistantMessage;
} | {
	type: "image_end";
	contentIndex: number;
	content: ImageContent;
	partial: AssistantMessage;
} | {
	type: "toolcall_start";
	contentIndex: number;
	partial: AssistantMessage;
} | {
	type: "toolcall_delta";
	contentIndex: number;
	delta: string;
	partial: AssistantMessage;
} | {
	type: "toolcall_end";
	contentIndex: number;
	toolCall: ToolCall;
	partial: AssistantMessage;
} | {
	type: "done";
	contentIndex?: undefined;
	reason: Extract<StopReason, "stop" | "length" | "toolUse">;
	message: AssistantMessage;
} | {
	type: "error";
	contentIndex?: undefined;
	reason: Extract<StopReason, "aborted" | "error">;
	error: AssistantMessage;
};
interface AnthropicFallbackCreditHandle {
	token: string;
	prefillClaim?: boolean | null;
	/** The refused request's body, replayed with the credit token on the fallback model. */
	params: MessageCreateParamsStreaming;
	betas?: readonly string[];
	betaHeader?: string;
	expiresAt: number;
	/** The refused response's content, in `AssistantMessage` block form. */
	refusedContent?: AssistantMessage["content"];
	/** How many of other models' reasoning blocks the refused request replayed as text. */
	demotedReasoningBlocks?: number;
}
type ModelResolutionSource = "bundled" | "cache" | "models.dev" | "provider";
interface ToolCounters {
	readonly total: number;
	readonly ok: number;
	readonly error: number;
	readonly skipped: number;
	readonly blocked: number;
	readonly timeout: number;
	readonly aborted: number;
	readonly totalLatencyMs: number;
}
interface AgentRunSummary {
	readonly chats: {
		readonly total: number;
		/** Bucketed by raw {@link StopReason}; absent reasons omitted. */
		readonly byStopReason: Readonly<Record<string, number>>;
		readonly totalLatencyMs: number;
	};
	readonly tools: {
		readonly total: number;
		readonly ok: number;
		readonly error: number;
		readonly skipped: number;
		readonly blocked: number;
		readonly timeout: number;
		readonly aborted: number;
		readonly totalLatencyMs: number;
		/** Per-tool-name counters; keys sorted by name on snapshot. */
		readonly byName: Readonly<Record<string, ToolCounters>>;
	};
	readonly usage: {
		readonly inputTokens: number;
		readonly outputTokens: number;
		readonly cachedInputTokens: number;
		readonly cacheWriteTokens: number;
		readonly reasoningOutputTokens: number;
		readonly totalTokens: number;
	};
	readonly cost: {
		readonly estimatedUsd: number;
		/** Sorted, deduped. */
		readonly unavailableReasons: readonly string[];
	};
	readonly errors: {
		readonly total: number;
		readonly byType: Readonly<Record<string, number>>;
	};
	readonly stepCount: number;
}
interface AgentRunCoverage {
	readonly toolsAvailable: readonly string[];
	readonly toolsInvoked: readonly string[];
	readonly toolsUnused: readonly string[];
	readonly modelsUsed: readonly string[];
	readonly providersUsed: readonly string[];
}
interface CustomAgentMessages {
}
type AgentMessage = Message | (CustomAgentMessages[keyof CustomAgentMessages] & Pick<Message, "shakeRewriteAt">);
interface AgentToolResult<T = any, _TInput = unknown> {
	content: UserContentBlock[];
	details?: T;
	isError?: boolean;
	/** Provider-native metadata that must survive into history replay unchanged. */
	providerMetadata?: ToolResultProviderMetadata;
	/** Marks the result as contextually useless: safe for compaction to elide once consumed (e.g. zero matches, wait timeout). Ignored when isError is set. */
	useless?: boolean;
	/** Marks a poll with nothing to wait for. The loop guard counts it like any other call, exemption or not. Ignored when isError is set. */
	noop?: boolean;
}
type ToolLoadMode = "essential" | "discoverable";
type AgentEvent = {
	type: "agent_start";
	/**
	 * Calls of the unpaired assistant tail a continued run executes before its
	 * first model request. They run without a new assistant `message_end`.
	 */
	resumedToolCallIds?: string[];
} | {
	type: "agent_end";
	messages: AgentMessage[];
	/** Present iff `AgentTelemetryConfig` was supplied on this run. */
	telemetry?: AgentRunSummary;
	coverage?: AgentRunCoverage;
} | {
	type: "turn_start";
} | {
	type: "turn_end";
	message: AgentMessage;
	toolResults: ToolResultMessage[];
} | {
	type: "message_start";
	message: AgentMessage;
} | {
	type: "message_update";
	message: AgentMessage;
	assistantMessageEvent: AssistantMessageEvent;
} | {
	type: "message_end";
	message: AgentMessage;
} | {
	type: "tool_execution_start";
	toolCallId: string;
	toolName: string;
	args: any;
	intent?: string;
} | {
	type: "tool_execution_update";
	toolCallId: string;
	toolName: string;
	args: any;
	partialResult: any;
} | {
	type: "tool_stream_update";
	toolCallId: string;
	toolName: string;
	update: unknown;
} | {
	type: "tool_execution_end";
	toolCallId: string;
	toolName: string;
	result: any;
	isError?: boolean;
};
interface SessionEntryBase {
	type: string;
	id: string;
	parentId: string | null;
	timestamp: string;
}
interface CompactionEntry<T = unknown> extends SessionEntryBase {
	type: "compaction";
	summary: string;
	shortSummary?: string;
	firstKeptEntryId: string;
	tokensBefore: number;
	/** Last entry covered by native replay; later entries may precede the compaction record. */
	providerReplayThroughEntryId?: string;
	/** Extension-specific data (e.g., ArtifactIndex, version markers for structured compaction) */
	details?: T;
	/** Hook-provided data to persist across compaction */
	preserveData?: Record<string, unknown>;
	/** True if generated by an extension, undefined/false if pi-generated (backward compatible) */
	fromExtension?: boolean;
	/**
	 * Dead-end warning from the post-pass progress guard: the pass completed
	 * but freed too little for maintenance to continue. Rendered on the
	 * compaction divider.
	 */
	warning?: string;
}
interface BranchSummaryEntry<T = unknown> extends SessionEntryBase {
	type: "branch_summary";
	fromId: string;
	summary: string;
	/** Extension-specific data (not sent to LLM) */
	details?: T;
	/** True if generated by an extension, false if pi-generated */
	fromExtension?: boolean;
}
interface IdleCompactionInfo {
	readonly trigger: "idle-timer" | "cold-resume" | "model-switch";
	readonly fallbackFrom?: string;
}
interface CustomMessage<T = unknown> {
	role: "custom";
	customType: string;
	content: string | (TextContent | ImageContent)[];
	display: boolean;
	details?: T;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** Rendered and saved, never sent to the model (like `!!` bash rows). */
	excludeFromContext?: boolean;
	timestamp: number;
}
interface HookMessage<T = unknown> {
	role: "hookMessage";
	customType: string;
	content: string | (TextContent | ImageContent)[];
	display: boolean;
	details?: T;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	timestamp: number;
}
interface BranchSummaryMessage {
	role: "branchSummary";
	summary: string;
	fromId: string;
	timestamp: number;
}
interface CompactionSummaryMessage {
	role: "compactionSummary";
	/** Runtime replay state: a spoken delegation was still open at the retained-history boundary. */
	liveVoiceOpen?: true;
	summary: string;
	shortSummary?: string;
	tokensBefore: number;
	/** Estimated context tokens after the rewrite (display metadata). */
	tokensAfter?: number;
	/** Harness compaction method that produced this summary (display metadata). */
	method?: string;
	idle?: IdleCompactionInfo;
	providerPayload?: ProviderPayload;
	/** Runtime-only ordered archive blocks for snapcompact: old text region,
	 *  imaged middle, then new text region. When present, `summary` is already
	 *  the final lead-in text (no legacy wrapper applied). */
	blocks?: (TextContent | ImageContent)[];
	/** User-written prompts of the summarized span, shown before `blocks` (see `retained-prompts.md`). Kept apart
	 *  from `blocks` so a copy of the message still carries them and a text-only reader can swap the archive. */
	retainedPrompts?: TextContent[];
	/** Snapcompact image blocks, kept for display counts / legacy consumers. */
	images?: ImageContent[];
	/** Post-pass dead-end warning attached to this compaction (progress guard). */
	warning?: string;
	/**
	 * Thinking-binding rewrite marker when it must differ from `timestamp`: a
	 * natively replayed summary predates it before the retained tail so that
	 * tail's bound thinking stays valid. `timestamp` remains the commit time,
	 * which is what invalidates the tail's pre-compaction usage reports.
	 */
	historyRewriteAt?: number;
	timestamp: number;
}
interface CustomAgentMessages {
	custom: CustomMessage;
	hookMessage: HookMessage;
	branchSummary: BranchSummaryMessage;
	compactionSummary: CompactionSummaryMessage;
}
declare const ThinkingLevel: {
	readonly Inherit: "inherit";
	readonly Off: "off";
	readonly Minimal: Effort.Minimal;
	readonly Low: Effort.Low;
	readonly Medium: Effort.Medium;
	readonly High: Effort.High;
	readonly XHigh: Effort.XHigh;
	readonly Max: Effort.Max;
	readonly Persistent: Effort.Persistent;
};
type ThinkingLevel = (typeof ThinkingLevel)[keyof typeof ThinkingLevel];
interface CompactionResult<T = unknown> {
	summary: string;
	/** Short PR-style summary for display purposes. */
	shortSummary?: string;
	firstKeptEntryId: string;
	tokensBefore: number;
	/** Hook-specific data (e.g., ArtifactIndex, version markers for structured compaction) */
	details?: T;
	/** Hook-provided data to persist alongside compaction entry. */
	preserveData?: Record<string, unknown>;
	/**
	 * Last entry the provider-native replay history covers. Set when a remote
	 * compaction could only fit the history before the kept tail; later entries
	 * replay normally after the native history.
	 */
	providerReplayThroughEntryId?: string;
}
type GoalStatus = "active" | "paused" | "budget-limited" | "complete" | "dropped";
interface Goal {
	id: string;
	objective: string;
	status: GoalStatus;
	tokenBudget?: number;
	tokensUsed: number;
	timeUsedSeconds: number;
	createdAt: number;
	updatedAt: number;
}
type FormSpanStyle = "code" | "strong" | "em" | "mark";
interface FormSpan {
	text: string;
	style?: FormSpanStyle;
}
interface ChoiceOption {
	value: string;
	label: FormSpan[];
	checked: boolean;
	disabled: boolean;
}
interface ChoiceField {
	kind: "choice";
	name: string;
	multi: boolean;
	/** From a `<select>`: a single select draws as a one-row dropdown instead of option rows. */
	select: boolean;
	/**
	 * The UI adds a free-text "Other" answer: set for radio and checkbox groups of
	 * two or more options that don't already offer one of their own.
	 */
	other: boolean;
	/** The control's own label; empty for radio/checkbox groups, whose question is the surrounding text. */
	label: FormSpan[];
	options: ChoiceOption[];
	required: boolean;
}
interface TextField {
	kind: "text";
	name: string;
	/** The `<input type>` (`text`, `number`, `url`, …); `textarea` for textareas. */
	type: string;
	multiline: boolean;
	label: FormSpan[];
	value: string;
	placeholder: string;
	required: boolean;
	min?: number;
	max?: number;
	pattern?: string;
	minLength?: number;
	maxLength?: number;
	/** Visible rows a textarea asked for (`rows`), 1 for inputs. */
	rows: number;
}
type FormField = ChoiceField | TextField;
type FormBlock = {
	kind: "text";
	spans: FormSpan[];
	heading: boolean;
} | {
	kind: "list";
	items: FormSpan[][];
	ordered: boolean;
} | {
	kind: "pre";
	text: string;
} | {
	kind: "table";
	rows: FormSpan[][][];
	headerRows: number;
}
/** An `<img>`: `src` is an http(s) or `data:` URL, a `file:` URL or a local path (see `media.ts`). */
 | {
	kind: "image";
	src: string;
	alt: string;
}
/**
 * An inline `<svg>`, serialized whole; `last` when nothing follows it in the input, so a streamed prefix may
 * still be writing it.
 */
 | {
	kind: "svg";
	markup: string;
	alt: string;
	last: boolean;
}
/** A Mermaid diagram: `<pre class="mermaid">` or `<pre><code class="language-mermaid">`. */
 | {
	kind: "mermaid";
	source: string;
}
/**
 * A field. A radio/checkbox group whose later options come after other blocks of its section
 * (text between options) has `optionsEnd`: the index just past the last of those blocks.
 */
 | {
	kind: "field";
	field: FormField;
	optionsEnd?: number;
};
interface CopyTarget {
	id: string;
	label: string;
	hint?: string;
	preview: string;
	language?: string;
	content?: string;
	copyMessage?: string;
	children?: CopyTarget[];
}
interface LoopConditionConfig {
	/** Shell command line, run through the user's configured shell. */
	command: string;
	/** `--until`: continue while the command *fails*. `--while`: while it succeeds. */
	until: boolean;
}
type LoopLimitRuntime = {
	kind: "iterations";
	initial: number;
	remaining: number;
} | {
	kind: "duration";
	durationMs: number;
	deadlineMs: number;
};
type ManagedSkillGenerator = "manage_skill" | "learn";
interface ManagedSkillProvenance {
	generator: ManagedSkillGenerator;
	/** Absent when the skill predates provenance stamping. */
	created?: string;
	updated: string;
	sessions: string[];
	projects: string[];
}
type ProviderDiscoveryStatus = "idle" | "ok" | "empty" | "cached" | "unavailable" | "unauthenticated";
interface ProviderDiscoveryState {
	provider: string;
	status: ProviderDiscoveryStatus;
	optional: boolean;
	stale: boolean;
	fetchedAt?: number;
	source?: ModelResolutionSource;
	models: string[];
	error?: string;
}
type ConfiguredThinkingLevel = ThinkingLevel | "auto";
type ModelRole = "default" | "smol" | "slow" | "vision" | "plan" | "commit" | "tiny" | "memory" | "task" | "advisor" | "widget" | "image" | "web" | "speech" | "dictation" | "judge";
interface ModelPerfSample {
	/** Output tokens the provider reported for the turn. */
	outputTokens: number;
	/** Total request duration in milliseconds. */
	durationMs: number;
	/** Time to first token in milliseconds; omit when the provider did not report one. */
	ttftMs?: number;
}
interface ModelPerfStats {
	/** Decayed sample count backing the averages. */
	samples: number;
	/** Average output tokens/sec over the total request duration. */
	tps: number;
	/** Average time-to-first-token in milliseconds; null when no sample reported one. */
	ttftMs: number | null;
}
interface AgentStorageApi {
	/** Cached value by key; null when missing or expired. */
	getCache(key: string): string | null;
	/** Set a cached value with expiry time (unix seconds). */
	setCache(key: string, value: string, expiresAtSec: number): void;
	/** Stored auth credentials, optionally filtered by provider. */
	listAuthCredentials(provider?: string, includeDisabled?: boolean): Promise<StoredAuthCredential[]>;
	/** Record a model use ("provider/modelId"), bumping it in the MRU order. */
	recordModelUsage(modelKey: string): void;
	/** Model keys, most recently used first. */
	getModelUsageOrder(): string[];
	/** Fold one completed request's timing into the model's perf aggregates. */
	recordModelPerf(modelKey: string, sample: ModelPerfSample, serviceTier?: ServiceTier | null): Promise<void>;
	/** Recency-weighted perf averages keyed by "provider/modelId". */
	getModelPerf(): Map<string, ModelPerfStats>;
	/** Claim a one-time notice across every process sharing the database. */
	claimNotice(key: string, expiresAtMs: number): boolean;
}
type SettingTab = "appearance" | "model" | "interaction" | "context" | "memory" | "files" | "shell" | "tools" | "tasks" | "providers";
type SubmenuOption<V extends string = string> = {
	value: V;
	label: string;
	description?: string;
	/**
	 * Condition function name, as {@link UiBase.condition}: a multi-select offers and shows the option only while it
	 * holds, and keeps a configured value it hides ({@link editedValues}).
	 */
	condition?: string;
};
interface UiBase {
	tab: SettingTab;
	/** Section within the tab; must be listed in TAB_GROUPS[tab]. Ungrouped settings render at the top. */
	group?: string;
	label: string;
	description: string;
	/**
	 * Risk note. Marks the settings row with a warning glyph and renders above
	 * the description in warning styling. For settings that can get the user
	 * rate-limited, flagged, or banned — not for merely advanced options.
	 */
	warning?: string;
	/** Condition function name - setting only shown when true */
	condition?: string;
}
type AnyUiMetadata = UiBase & {
	options?: ReadonlyArray<SubmenuOption> | "runtime";
	secret?: boolean;
	ordered?: boolean;
	editor?: "json";
};
interface UiBoolean extends UiBase {
}
interface UiEnum<T extends readonly string[]> extends UiBase {
	/** Submenu options. When omitted, the enum renders as an inline toggle derived from `values`. */
	options?: ReadonlyArray<SubmenuOption<T[number]>>;
}
interface UiNumber extends UiBase {
	/** Submenu options. Without options, a numeric setting has no UI representation (intentional hide). */
	options?: ReadonlyArray<SubmenuOption>;
}
interface UiString extends UiBase {
	/** Mask the value in both the settings row and text editor. */
	secret?: boolean;
	/**
	 * Submenu options.
	 *  - Array  → submenu with these choices.
	 *  - "runtime" → submenu populated by the runtime layer (theme registry, etc.).
	 *  - Omitted → renders as a free text input.
	 */
	options?: ReadonlyArray<SubmenuOption> | "runtime";
}
interface UiArray extends UiBase {
	/** Membership choices. Without options or a JSON editor, the array stays config-file only. */
	options?: ReadonlyArray<SubmenuOption>;
	/** Opt in to free-form JSON editing instead of a membership picker. */
	editor?: "json";
	/** Selection order is meaningful; the editor renders positions and supports reordering. */
	ordered?: boolean;
}
type SettingEnv<T> = string | {
	name: string;
	/** Maps the raw variable to a value; `undefined` means "not set". Defaults to the type parser. */
	parse?: (raw: string) => T | undefined;
	/**
	 * The variable only replaces the default (env vars documented as fallbacks of a config key):
	 *  - `true`: any settings layer configuring a non-null value wins over it.
	 *  - `"blank"`: likewise, but a configured empty/whitespace string also yields to the variable.
	 */
	fallback?: true | "blank";
};
type ProtocolHost = "rpc" | "acp";
interface DefinitionBase {
	/** Dotted setting path as written in config files, e.g. `"lsp.diagnosticsOnWrite"`. */
	id: string;
	/**
	 * Marks a credential: never printed or exported without an explicit request. Drives both CLI
	 * redaction and settings-panel masking (together with `ui.secret`, see {@link Setting.isCredential}).
	 */
	credential?: true;
	/**
	 * Array entries may be objects scoping values to working-directory prefixes
	 * (`{ path(s)/pathPrefix(es), values | items | <valuesKey> }`, see `config/settings.ts`);
	 * `valuesKey` names the domain-specific alias for the values list (e.g. `models`, `patterns`),
	 * and `itemType` selects whether unscoped/nested entries are strings (default) or rule objects.
	 */
	pathScoped?: {
		valuesKey: string;
		itemType?: "string" | "object";
	};
	/** Marks settings meaningful only in the terminal client (portable RPC/GUI metadata). */
	tuiOnly?: true;
	/** Marks settings cached at startup and requiring a restart to take effect. */
	restartRequired?: true;
	/**
	 * Protocol hosts that start from this setting's default rather than the user's interactive
	 * preference, unless the host configured a value itself.
	 */
	protocolDefault?: readonly ProtocolHost[];
	/**
	 * The prepaint frame (`modes/startup-composer.ts`) draws this setting from the last launch's
	 * startup cache before settings load, so a `--config` / `PI_CONFIG_FILES` overlay configuring it
	 * skips that frame (`overlaysKeepPrepaint`). Declare it only in `modes/settings.ts`: the CLI loads
	 * that module alone to find these.
	 */
	prepaint?: true;
	/**
	 * Rejects a malformed configured value with a descriptive error. Runs on every load/reload and
	 * before every write, so a typo fails loudly instead of silently reading as the default.
	 */
	validate?: (raw: unknown) => void;
	/**
	 * Rejects malformed raw layer structures (e.g. non-array scoped containers) before
	 * {@link configuredValue} flattens path-scoped entries on file load/reload.
	 */
	validateRaw?: (raw: unknown) => void;
	/**
	 * Canonicalizes a value on its way in — text parsed by {@link Setting.parse} and every
	 * `set`/`override` — e.g. flooring request limits. May throw like `validate`.
	 */
	normalize?: (value: unknown) => unknown;
}
interface BooleanDefinition extends DefinitionBase {
	type: "boolean";
	default: boolean | undefined;
	env?: SettingEnv<boolean>;
	ui?: UiBoolean;
}
interface StringDefinition extends DefinitionBase {
	type: "string";
	default: string | undefined;
	env?: SettingEnv<string>;
	ui?: UiString;
}
interface NumberDefinition extends DefinitionBase {
	type: "number";
	default: number | undefined;
	env?: SettingEnv<number>;
	ui?: UiNumber;
}
interface EnumDefinition<T extends readonly string[] = readonly string[]> extends DefinitionBase {
	type: "enum";
	values: T;
	default: T[number];
	env?: SettingEnv<T[number]>;
	ui?: UiEnum<T>;
}
type ArrayMergeStrategy = "replace" | "prepend" | "append";
interface ArrayDefinition<T = unknown> extends DefinitionBase {
	type: "array";
	default: readonly T[];
	env?: SettingEnv<readonly T[]>;
	/**
	 * How higher-precedence config layers (`project`, `--config` overlay) combine with lower
	 * layers (`global`):
	 *  - `"replace"` (default): a configured array replaces lower layers wholesale.
	 *  - `"prepend"`: higher-layer entries are placed before lower-layer entries.
	 *  - `"append"`: higher-layer entries are placed after lower-layer entries.
	 *
	 * Runtime overrides (`Setting.override`) still replace the effective list wholesale.
	 */
	merge?: ArrayMergeStrategy;
	/**
	 * Closed vocabulary for the entries (`label` names one entry in messages, e.g. "status line
	 * segment"). Writes naming an unknown entry are rejected; configured values that already contain
	 * one load unchanged with a single warning per entry, so a retired id never breaks startup.
	 */
	items?: {
		values: readonly string[];
		label: string;
	};
	ui?: UiArray;
}
interface RecordDefinition<T = unknown> extends DefinitionBase {
	type: "record";
	default: Readonly<Record<string, T>>;
	env?: SettingEnv<Readonly<Record<string, T>>>;
	ui?: UiBase;
}
type SettingDefinition = BooleanDefinition | StringDefinition | NumberDefinition | EnumDefinition | ArrayDefinition | RecordDefinition;
interface SettingsScope {
	readonly settings: Settings;
	/** Registers teardown to run when the scope ends (session dispose). */
	addDisposer?(dispose: () => void): void;
}
type ScopeLike = Settings | SettingsScope;
interface ValueCacheEntry {
	revision: number;
	inputs: readonly unknown[];
	value: unknown;
}
declare abstract class Derived<T> {
	/**
	 * Process-unique index of this handle/derivation: its entry in every `Settings.valueCache`,
	 * and for leaf settings its change-listener bucket.
	 */
	readonly slot: number;
	/** Leaf settings this value depends on (change notifications subscribe to these). */
	abstract get sources(): readonly AnySetting[];
	/**
	 * Registry plumbing: current input values for `settings`; the derivation recomputes only when
	 * one changes identity. Read values through {@link get}.
	 */
	abstract inputs(settings: Settings): readonly unknown[];
	/** Registry plumbing: computes the value from `inputs` (as returned by {@link inputs}). */
	abstract compute(inputs: readonly unknown[], settings: Settings): T;
	/** Latest value in `scope`. */
	get(scope: ScopeLike): T;
	/** Derives a memoized value from this one. */
	map<U>(fn: (value: T) => U): Derived<U>;
	/**
	 * Calls `onChange(next, previous)` whenever this value changes in `scope`, coalesced per microtask
	 * so a bulk reload touching several inputs fires once. When `scope` owns a lifetime
	 * ({@link SettingsScope.addDisposer}, e.g. an `AgentSession`), the listener is removed with it.
	 * Errors and rejections are logged, never thrown. Returns an unsubscribe function.
	 */
	listen(scope: ScopeLike, onChange: (value: T, previous: T) => void | Promise<void>): () => void;
}
declare class Setting<T, Id extends string = string> extends Derived<T> {
	#private;
	readonly id: Id;
	/** {@link id} split into its dotted path, as addressed within a settings layer. */
	readonly segments: readonly string[];
	readonly definition: SettingDefinition;
	/** Environment variable supplying this value, if declared (see {@link SettingEnv}). */
	readonly envName: string | undefined;
	/** How {@link envName} yields to configured layers: `false` = it overrides them (see {@link SettingEnv}). */
	readonly envFallback: boolean | "blank";
	constructor(definition: SettingDefinition & {
		id: Id;
	});
	get sources(): readonly AnySetting[];
	/** Fresh copy of the default value (arrays/records are cloned so callers may mutate). */
	get default(): T;
	/** Declared value kind. */
	get type(): SettingDefinition["type"];
	/** Allowed values for enum settings. */
	get enumValues(): readonly string[] | undefined;
	/** Settings-panel metadata; `undefined` for config-file-only settings. */
	get ui(): AnyUiMetadata | undefined;
	/** Whether this setting is meaningful only in the terminal client. */
	get tuiOnly(): boolean;
	/** Whether this setting is cached during startup and needs a restart to take effect. */
	get restartRequired(): boolean;
	/** Whether the value is a credential (explicit marker or legacy `ui.secret`). */
	get isCredential(): boolean;
	/** Value supplied by the environment variable, or `undefined` when unset or unparseable. */
	envValue(): T | undefined;
	get(scope: ScopeLike): T;
	/**
	 * Value from the settings layers alone (runtime, `--config` overlay, project, global, default),
	 * ignoring the environment variable — what the settings panel shows and edits.
	 */
	layered(scope: ScopeLike): T;
	/**
	 * Parses user- or agent-supplied text (`omp config set`, `write cfg://…`) into a value of this
	 * setting's type. Booleans accept true/false, yes/no, on/off, 1/0; arrays and records take JSON;
	 * strings and enums accept bare text or a JSON-quoted string.
	 *
	 * @throws Error when the text does not fit the type or enum values.
	 */
	parse(text: string): T;
	/** Whether `value` fits this setting's declared type (and enum values). */
	accepts(value: unknown): boolean;
	inputs(settings: Settings): readonly unknown[];
	compute(inputs: readonly unknown[], settings: Settings): T;
	/**
	 * Registry plumbing run by `Settings` before every write (handle writes and constructor overrides).
	 *
	 * @throws Error when `value` names an entry outside {@link ArrayDefinition.items}, fails `validate`
	 * (checked first for their specific messages), or does not fit the declared type ({@link accepts}).
	 */
	assertWritable(value: unknown): void;
	/**
	 * Registry plumbing run by `Settings` on every load/reload for the merged, not yet path-scope-resolved value.
	 *
	 * @throws Error when `raw` fails `validateRaw`.
	 */
	checkRaw(raw: unknown): void;
	/**
	 * Registry plumbing run by `Settings` on every load/reload for the value `settings` configures.
	 *
	 * @throws Error when `raw` fails `validate`. Unknown {@link ArrayDefinition.items} entries only warn,
	 * once each per instance.
	 */
	checkConfigured(settings: Settings, raw: unknown): void;
	/**
	 * Persists `value` to the global config; `undefined` removes the key ({@link unset}).
	 *
	 * @throws Error when the value does not fit the definition (see {@link assertWritable}).
	 */
	set(scope: ScopeLike, value: T): void;
	/**
	 * Runtime-only override (not persisted); `undefined` removes it ({@link clearOverride}).
	 *
	 * @throws Error when the value does not fit the definition (see {@link assertWritable}).
	 */
	override(scope: ScopeLike, value: T): void;
	/**
	 * Removes the key from the persisted global config: any other layer or environment variable that
	 * configures this setting still applies, otherwise the default.
	 */
	unset(scope: ScopeLike): void;
	/**
	 * Persists one entry of this record setting to the global config; `undefined` removes the entry.
	 * The record's other entries, persisted or supplied by another layer, stay as they are.
	 *
	 * @throws Error when this is not a record setting or the entry does not fit the definition.
	 */
	setEntry(scope: ScopeLike, key: string, value: RecordEntryOf<T> | undefined): void;
	/**
	 * Adds (`member`) or removes `item` in this list setting's persisted global value, leaving every
	 * other item as it is.
	 *
	 * @throws Error when this is not a list setting or the resulting list does not fit the definition.
	 */
	setMember(scope: ScopeLike, item: string, options: {
		member: boolean;
	}): void;
	/**
	 * Holds the default as a runtime override only while no persisted layer — global, project,
	 * `--config` overlay — configures this setting; no-op when the environment or any layer already
	 * configures it, and dropped by a global write ({@link set}, {@link setEntry}, {@link setMember}) or
	 * {@link unset} of this setting or when a reload or re-scope configures it (protocol-host defaults).
	 */
	pinDefault(scope: ScopeLike): void;
	/** Removes a runtime override, restoring the persisted/default value. */
	clearOverride(scope: ScopeLike): void;
	/** Whether the environment or any settings layer (runtime, overlay, project, global) sets this value. */
	isConfigured(scope: ScopeLike): boolean;
	/** Layer supplying the effective value. */
	provenance(scope: ScopeLike): SettingProvenance;
}
type SettingValueOf<H> = H extends Derived<infer T> ? T : never;
type RecordEntryOf<T> = T extends Readonly<Record<string, infer V>> ? V : never;
type AnySetting = Setting<unknown>;
interface WarnState {
	/** Invalid configured value each setting (by id) last warned about; re-armed once the value is fixed. */
	readonly invalid: Map<string, unknown>;
	/** Unknown `items` entries each setting (by id) warned about that are still configured. */
	readonly items: Map<string, Set<string>>;
}
declare const cfgDefaultThinkingLevel: Setting<Effort | "auto", "defaultThinkingLevel">;
interface SessionModelPreset {
	preset?: string;
	roles?: Record<string, string | null>;
	defaultThinkingLevel?: SettingValueOf<typeof cfgDefaultThinkingLevel>;
}
type SettingProvenance = "env" | "runtime" | "overlay" | "project" | "global" | "default";
interface SettingProvenanceDetails {
	layers: ("global" | "project" | "overlay" | "runtime")[];
	globalValue?: unknown;
	globalPath?: string;
}
interface RawSettings {
	[key: string]: unknown;
}
interface SettingsOptions {
	/** Current working directory for project settings discovery */
	cwd?: string;
	/** Agent directory for config.yml/config.yaml storage */
	agentDir?: string;
	/** Don't persist to disk (for tests) */
	inMemory?: boolean;
	/** Read config sources without opening storage or writing migrations */
	readOnly?: boolean;
	/** Initial runtime overrides, keyed by setting id (legacy ids migrate; values are checked like `override`). */
	overrides?: Readonly<Record<string, unknown>>;
	/** Extra config.yml-style overlays loaded after global/project settings */
	configFiles?: string[];
}
interface OwnLayers {
	global: RawSettings;
	project: RawSettings;
	configOverlay: RawSettings;
	overrides: RawSettings;
}
type OverlayLayers = Readonly<Pick<OwnLayers, "global" | "overrides"> & {
	derived: boolean;
}>;
interface SettingsMirrorState {
	/** Bumped on every own-layer change of the source; a mirror ignores states not newer than its last. */
	readonly generation: number;
	readonly cwd: string;
	readonly agentDir: string;
	readonly configFiles: readonly string[];
	readonly global: RawSettings;
	readonly project: RawSettings;
	readonly configOverlay: RawSettings;
	readonly overrides: RawSettings;
	readonly derived: boolean;
	readonly projectShellPathSource: string | undefined;
	readonly overlayShellPathSource: string | undefined;
	readonly sessionModelPreset: SessionModelPreset | undefined;
}
type SettingsMirrorWrite = {
	readonly op: "writeValue";
	readonly id: string;
	readonly value: unknown;
	readonly layer: "global" | "override";
} | {
	readonly op: "unsetGlobalValue";
	readonly id: string;
} | {
	readonly op: "writeEntry";
	readonly id: string;
	readonly key: string;
	readonly value: unknown;
} | {
	readonly op: "writeMember";
	readonly id: string;
	readonly item: string;
	readonly member: boolean;
} | {
	readonly op: "pinDefaultValue";
	readonly id: string;
} | {
	readonly op: "clearOverrideValue";
	readonly id: string;
} | {
	readonly op: "setModelRole";
	readonly role: string;
	readonly modelId: string | undefined;
} | {
	readonly op: "setProjectModelRole";
	readonly role: string;
	readonly modelId: string;
} | {
	readonly op: "clearProjectModelRole";
	readonly role: string;
} | {
	readonly op: "overrideModelRoles";
	readonly roles: ReadOnlyDict<string>;
} | {
	readonly op: "setSessionModelPreset";
	readonly preset: SessionModelPreset | undefined;
} | {
	readonly op: "clearModelRoleOverride";
	readonly role: string;
};
type SettingsMirrorRefresh = {
	readonly op: "flush";
} | {
	readonly op: "reloadFromDisk";
	readonly includeParents: boolean;
} | {
	readonly op: "reloadForCwd";
	readonly cwd: string;
};
interface SettingsMirrorSource {
	/** Applies `write` on the main instance (the worker blocks until it is done); returns its state afterwards. */
	write(write: SettingsMirrorWrite): SettingsMirrorState;
	/** Runs `refresh` on the main instance; resolves with its state afterwards. */
	refresh(refresh: SettingsMirrorRefresh): Promise<SettingsMirrorState>;
	/** The main instance's {@link Settings.cloneForCwd}, received as a mirror. */
	cloneForCwd(cwd: string): Promise<Settings>;
	/** The main instance's {@link Settings.getStorage}, as a remote handle; absent keeps the parent's (or none). */
	readonly storage?: AgentStorageApi | null;
}
type SettingChangeListener = (setting: AnySetting) => void;
declare class Settings {
	#private;
	/**
	 * Registry-owned memo of handle and derivation values for this instance, indexed by
	 * `Derived.slot` and validated against {@link revision}; see `config/registry.ts`.
	 */
	readonly valueCache: (ValueCacheEntry | undefined)[];
	/** Registry-owned warn-once diagnostics of this instance; see `config/registry.ts`. */
	readonly warnState: WarnState;
	/**
	 * `projection`: a derived read-only view of another instance ({@link grantAuthority}), not a
	 * session's settings; it stays out of the registry so legacy {@link findScopedSettings}
	 * lookups never resolve to it.
	 */
	private constructor();
	/**
	 * Initialize the global singleton.
	 * Call once at startup before accessing `settings`. Rejects (never throws) on an invalid
	 * override or configuration.
	 */
	static init(options?: SettingsOptions): Promise<Settings>;
	/**
	 * Load effective settings from config.yml and project providers without
	 * opening agent.db, migrating legacy settings, or writing marker files.
	 */
	static loadReadOnly(options?: SettingsOptions): Promise<Settings>;
	/**
	 * Load a persisted settings instance without touching the global singleton.
	 */
	static loadIsolated(options?: SettingsOptions): Promise<Settings>;
	/**
	 * Create an in-memory settings instance without affecting the global singleton.
	 * A supplied storage handle remains shared for runtime data while setting overrides stay non-persistent.
	 */
	static isolated(overrides?: Readonly<Record<string, unknown>>, options?: {
		storage?: AgentStorageApi | null;
	}): Settings;
	/**
	 * The operator or SDK host's authority for model grants: a read-only view of the global,
	 * `--config` and runtime layers (an overlay's own over its parent's) without any project layer,
	 * because repository settings files are writable by the agent. Only subagent-derived overlays
	 * delegate to their parent's authority, so a host's own overlay remains authoritative.
	 */
	grantAuthority(): Settings;
	/**
	 * Child view: reads fall through to this instance live (a later edit here reaches the
	 * child and its listeners), while overrides and later writes stay local and non-persistent.
	 * Use `derived: true` for subagent-injected settings, which must not grant models.
	 * Plain overlays are host-created authority boundaries.
	 *
	 * @throws Error when `overrides` names an unknown setting or a value its definition rejects.
	 */
	overlay(overrides?: Readonly<Record<string, unknown>>, options?: {
		derived?: boolean;
	}): Settings;
	/**
	 * Deep copy of this {@link overlay}'s own layers (its `set` and `override` writes). Passing it to
	 * {@link restoreOverlay} on the same parent rebuilds an equivalent child, so a holder can keep
	 * this plain data instead of the live child with its merged view, memoized values and listeners.
	 */
	overlayLayers(): OverlayLayers;
	/** {@link overlay} of this instance whose own layers are `layers` (from {@link overlayLayers}). */
	restoreOverlay(layers: OverlayLayers): Settings;
	/**
	 * Get the global singleton.
	 * Throws if not initialized.
	 */
	static get instance(): Settings;
	/** Return the initialized or in-flight global settings without starting a writable load. */
	static get current(): Promise<Settings> | null;
	/**
	 * Worker thread: in-memory replica of a main-thread instance, seeded from its {@link mirrorState}
	 * and kept current by {@link applyMirrorState}. It never opens agent.db, config files or locks.
	 * Reads, `onEffectiveChange` listeners, {@link revision} and child {@link overlay}s behave as on
	 * the source; every write and disk operation on the mirror itself goes to `source` (the main
	 * instance stays the single writer), while overlays created from the mirror keep their writes
	 * local like any overlay. A mirror of an overlay is an overlay of `parent`, its parent's mirror.
	 */
	static mirror(source: SettingsMirrorSource, state: SettingsMirrorState, parent?: Settings): Settings;
	/**
	 * Worker bootstrap only: makes `instance`, the {@link mirror} of the main thread's global
	 * settings, this thread's global singleton (`settings`, {@link instance}, {@link current},
	 * unscoped {@link findScopedSettings}) and the driver of process-wide effects, without
	 * {@link init} loading anything.
	 *
	 * @throws Error when `instance` is not a mirror.
	 */
	static installGlobalMirror(instance: Settings): void;
	/** Whether this instance is a worker {@link mirror} of a main-thread instance. */
	get isMirror(): boolean;
	/** Instance this {@link overlay} reads through to; `undefined` for a root instance. */
	overlayParent(): Settings | undefined;
	/** Main thread: copy of this instance's own layers and scope, for building or refreshing a worker {@link mirror}. */
	mirrorState(): SettingsMirrorState;
	/**
	 * Worker mirror: adopts a newer {@link mirrorState} of the main instance, then notifies change
	 * listeners (and overlay children) of every setting whose effective value changed, like a disk
	 * reload. A state not newer than the last adopted one is ignored.
	 *
	 * @throws Error when this instance is not a {@link mirror}.
	 */
	applyMirrorState(state: SettingsMirrorState): void;
	/**
	 * Calls `listener` synchronously after every rebuild of this instance's own layers or scope
	 * (writes, reloads, re-scopes; not a parent's changes). Returns the unsubscribe.
	 */
	onLayersChange(listener: () => void): () => void;
	/**
	 * Registry plumbing behind `Setting.get`: the configured value of `id` across all layers
	 * (path-scoped entries resolved for this cwd), or `undefined` when unset — the handle
	 * supplies the default. Read settings through their handles, not this.
	 *
	 * A configured `null` is treated as unset: YAML writes `null` for a key left
	 * without a value (`fallbackChains:`), and no schema entry has a null
	 * default, so returning it verbatim would hand callers a value the schema
	 * says is impossible (#13183).
	 */
	rawValue(setting: AnySetting): unknown;
	/**
	 * Raw value of `setting` beneath this instance's own runtime overrides: the `--config` overlay,
	 * project and global layers over an overlay parent's view. An override deep-merges over a record
	 * here, so `cfg://` session writes check it before removing record entries. `null` counts as unset.
	 */
	underlyingValue(setting: AnySetting): unknown;
	/**
	 * Whether `setting` has an explicitly configured value (global config, project
	 * config, or runtime override) rather than falling back to the schema default.
	 * A configured `null` counts as unset, like in {@link rawValue}.
	 */
	isConfigured(setting: AnySetting): boolean;
	/** What the user's global config sets `setting` to, whatever other layers say. `null` counts as unset. */
	globalValue(setting: AnySetting): unknown;
	/**
	 * Layer supplying the effective value of `setting`, in merge precedence order:
	 * runtime override → config overlay → project → global → (overlay parent) → schema default.
	 * A value that merges to `null` is unset and reports `"default"`.
	 */
	getProvenance(setting: AnySetting): SettingProvenance;
	/** Detailed configured layers for clients that need persistence/source information. */
	getProvenanceDetails(setting: AnySetting): SettingProvenanceDetails;
	/**
	 * Highest layer that replaces the global value of list `setting` instead of merging with it: a
	 * runtime override (not a soft-pinned default), or a `--config` overlay / project value that is
	 * `null` or empty. `undefined` when the global list is in effect.
	 */
	listReplacedBy(setting: AnySetting): SettingProvenance | undefined;
	/**
	 * Whether a runtime override — a CLI flag, a session-only write, an SDK override — sets `setting`
	 * here or on an overlay parent. Such an override outranks the setting's environment variable; a
	 * soft-pinned protocol default does not.
	 */
	hasRuntimeOverride(setting: AnySetting): boolean;
	/**
	 * This instance's own runtime override of `setting`, not an overlay parent's; undefined when none.
	 * A record patch applies over it, so the entries it leaves out keep the layer that supplies them.
	 */
	ownOverrideValue(setting: AnySetting): unknown;
	/**
	 * Whether the bound session preset decides `setting` (`key`: one `modelRoles` entry), so a global
	 * write of it becomes this session's preset edit rather than config (see {@link writeValue}).
	 */
	sessionPresetDecides(setting: AnySetting, key?: string): boolean;
	/**
	 * Registry plumbing behind `Setting.set` / `Setting.override`: writes `value` for `setting` to the
	 * global layer (persisted in the background; releases a soft pin, see {@link pinDefaultValue}) or
	 * the runtime-override layer, then notifies change listeners (process-wide effects apply
	 * synchronously). On an {@link overlay} both layers are local to the overlay.
	 *
	 * @throws Error when the value does not fit the definition's type or fails its `items`/`validate` check.
	 */
	writeValue(setting: AnySetting, value: unknown, layer: "global" | "override"): void;
	/**
	 * Registry plumbing behind `Setting.unset`: removes `setting` from the global layer (the removal
	 * is persisted in the background) and releases its soft pin, so the remaining layers — or else
	 * the default — supply the value.
	 */
	unsetGlobalValue(setting: AnySetting): void;
	/**
	 * Registry plumbing behind `Setting.setEntry`: writes `value` as the `key` entry of record `setting`
	 * in the global layer (`undefined` removes the entry). The record's other entries, and every entry
	 * another layer supplies, stay untouched, and only that entry is persisted; otherwise like a global
	 * {@link writeValue}.
	 *
	 * @throws Error when `setting` is not a record or the entry fails the definition's `validate` check.
	 */
	writeEntry(setting: AnySetting, key: string, value: unknown): void;
	/**
	 * Registry plumbing behind `Setting.setMember`: adds (`member`) or removes `item` in list `setting`
	 * of the global layer, seeded from the default when that layer has no list, so the persisted list
	 * changes by that item only; otherwise like a global {@link writeValue}.
	 *
	 * @throws Error when `setting` is not a list or the resulting list fails its `items`/`validate` check.
	 */
	writeMember(setting: AnySetting, item: string, { member }: {
		member: boolean;
	}): void;
	/**
	 * Registry plumbing behind `Setting.pinDefault`: overrides `setting` with its default unless a
	 * layer configures it, keeping the override soft — a global write or unset of the setting, or a
	 * disk reload or re-scope that makes a persisted layer configure it, drops it, and an explicit
	 * override/clear ends it.
	 */
	pinDefaultValue(setting: AnySetting): void;
	/** Registry plumbing behind `Setting.clearOverride`: drops the runtime override of `setting`. */
	clearOverrideValue(setting: AnySetting): void;
	/**
	 * Registry plumbing behind `Derived.listen` and `effect`: calls `listener` synchronously
	 * whenever the effective value of one of `sources` changes in this instance. Returns the
	 * unsubscribe. Consumers observe settings through handles instead.
	 */
	onEffectiveChange(sources: readonly AnySetting[], listener: SettingChangeListener): () => void;
	/**
	 * Calls `listener` synchronously whenever any setting's effective value changes in this
	 * instance, including settings registered after the call. Returns the unsubscribe.
	 */
	onAnyEffectiveChange(listener: SettingChangeListener): () => void;
	/**
	 * Drop pending debounced saves and refuse any further background writes.
	 * Used when an instance is being discarded (test teardown): an armed timer
	 * or a chained in-flight save on a dropped instance would otherwise fire
	 * later and race the successor's file locks. Also stops config-file watching.
	 */
	cancelPendingSaves(): void;
	/**
	 * Apply on-disk edits live: stat-poll config.yml, the project settings
	 * files, and `--config` overlays, and run a debounced keep-last-good reload
	 * (a file that fails to parse or validate keeps its layer's last good
	 * values; a single value this build cannot read keeps its last good value).
	 * Each poll stats its path through every symlink, so atomic saves and
	 * retargeted links surface like edits. Arming a poll also schedules one
	 * reload, so edits that landed before it went live are not lost. Only the
	 * persisting process-global instance watches; other instances ignore the
	 * call. Stopped by {@link stopWatching} / {@link cancelPendingSaves}.
	 */
	startWatching(): void;
	/** Stop config-file watching started by {@link startWatching}; idempotent. */
	stopWatching(): void;
	/** Drain debounced writes before journals and their workspace are handed to `omp mv`. */
	freezeProjectWrites(): Promise<void>;
	thawProjectWrites(): void;
	/** Flush pending writes before exit or a change of workspace. */
	flush(): Promise<void>;
	/**
	 * Independent instance scoped to `cwd`: same global, `--config` overlay, and runtime layers, the
	 * project layer re-read for `cwd` (persisted instances). An {@link overlay} clones its parent for
	 * `cwd` and re-applies its own layers on top, so inherited values carry over.
	 *
	 * @throws Error when a configured value fails its definition's `validate` check.
	 */
	cloneForCwd(cwd: string): Promise<Settings>;
	/**
	 * Re-read the current global, project, and explicit overlay layers from disk
	 * without replacing this instance or discarding runtime overrides. An in-memory
	 * overlay has no layers of its own on disk; `includeParents` reloads the persisted
	 * settings behind it, keeping the overlay's own overrides.
	 *
	 * All sources are loaded and validated before any live layer is replaced, so
	 * readers never observe a partially refreshed or invalid configuration.
	 * Concurrent callers share the same reload.
	 *
	 * @throws Error when a source fails to load or a value fails its definition's
	 * `validate` check; the previous layers stay in effect.
	 */
	reloadFromDisk(options?: {
		includeParents?: boolean;
	}): Promise<void>;
	/**
	 * Re-scope this instance to a new working directory *in place*: reload the
	 * project layer (`.omp/config.yml` etc.) from `cwd`, re-resolve
	 * path-scoped settings against it, and notify listeners (and process-wide
	 * effects: theme, symbols, …) of every value the new scope changes. Global
	 * settings and runtime overrides are preserved.
	 *
	 * Unlike {@link cloneForCwd}, this mutates the live instance, so every holder
	 * (the `settings` proxy, the active session, controllers) observes the new
	 * project scope without swapping references — used when the process changes
	 * directory mid-run (`/move`, cross-project resume). No-op when `cwd` is
	 * already the current scope. Serialized with disk reloads.
	 *
	 * @throws Error when a value configured for the new scope fails its definition's
	 * `validate` check; the instance then stays on its previous scope.
	 */
	reloadForCwd(cwd: string): Promise<void>;
	getStorage(): AgentStorageApi | null;
	getCwd(): string;
	getAgentDir(): string;
	/** Whether this instance exists only in memory (`Settings.isolated`, overlays, projections). */
	get isInMemory(): boolean;
	/** Whether this instance persists global state to disk (`false` for in-memory and read-only loads). */
	get isPersisted(): boolean;
	/** Resolved absolute paths of the config overlays supplied to this instance. */
	getConfigFiles(): readonly string[];
	/**
	 * Monotonic revision for consumers caching derived effective settings.
	 * Changes after every merged-layer or cwd-scope rebuild, including overlays
	 * and path-scoped array re-resolution.
	 */
	get revision(): number;
	/**
	 * Raw global settings layer (`config.yml`/`config.yaml`), deep-cloned.
	 *
	 * Exposes arbitrary namespaced keys (e.g. an extension's own `piVim` block)
	 * that the typed, schema-bound {@link get} cannot reach. Used by the legacy
	 * pi `SettingsManager` shim to match upstream Pi's `getGlobalSettings()`.
	 * The clone means callers cannot mutate internal state. An {@link overlay}
	 * reports its parent's layer with the overlay's own writes merged on top.
	 */
	getGlobalSettings(): RawSettings;
	/**
	 * This root's already-loaded main config, excluding project, overlay and runtime values.
	 * `undefined` means it never loaded global settings; `{}` is a loaded but empty layer.
	 * A read-only root can have local writes; those are not part of its disk snapshot.
	 */
	getPersistedGlobalSettings(): RawSettings | undefined;
	/**
	 * Raw project settings layer (`.omp/config.yml`, `.omp/settings.json`),
	 * deep-cloned. Companion to {@link getGlobalSettings} for the legacy
	 * pi `SettingsManager` shim's `getProjectSettings()`; an {@link overlay}
	 * likewise reports its parent's layer under its own.
	 */
	getProjectSettings(): RawSettings;
	getPlansDirectory(): string;
	/**
	 * Get shell configuration based on settings.
	 */
	getShellConfig(): procmgr.ShellConfig;
	/**
	 * Provenance of the effective `extensions` array for extension-root
	 * sub-discovery. `"project"` only when a project settings provider owns it
	 * (`.omp/config.yml` or `.omp/settings.json`, both merged into the project
	 * layer) and no higher user-level layer (a `--config` overlay or a runtime
	 * override) replaces it; otherwise `"user"`.
	 * Callers pass this into {@link EffectiveExtensionRoots.configuredLevel} so
	 * discovery labels roots by the authority that produced them rather than
	 * re-deriving provenance from a partial disk scan. An {@link overlay} whose
	 * own layers leave `extensions` alone reports its parent's level.
	 */
	extensionsSourceLevel(): "user" | "project";
	/**
	 * Set a model role (helper for modelRoles record). Passing `undefined`
	 * clears the role from the persisted record and any runtime override.
	 *
	 * In project storage mode, when a project edit has temporarily replaced
	 * the process-wide runtime override for `role` and that override is still
	 * active (the runtime slot currently matches the project value), the
	 * global-layer write must not rewrite that runtime slot — otherwise the
	 * global fallback would immediately shadow the still-configured project
	 * role. The global layer is still persisted; only the runtime override is
	 * left untouched. The guard is precise so that a later clear, a late
	 * `overrideModelRoles`, or a storage-mode transition does not leave a
	 * stale skip in place.
	 */
	setModelRole(role: ModelRole | string, modelId: string | undefined): void;
	/**
	 * Whether `role`'s runtime override slot currently holds the temporary
	 * project-scoped value installed by a prior `setProjectModelRole`. Returns
	 * `false` when storage is not project-mode, no capture exists, or the
	 * project role was cleared. With explicit provenance invalidation, a
	 * surviving capture implies no external supersession occurred.
	 */
	isProjectModelRoleRuntimeOverrideActive(role: ModelRole | string): boolean;
	/**
	 * Set a model role in the current project's settings layer.
	 */
	setProjectModelRole(role: ModelRole | string, modelId: string): void;
	/**
	 * Clear a model role from the current project's settings layer.
	 */
	clearProjectModelRole(role: ModelRole | string): void;
	/**
	 * Get a model role (helper for modelRoles record).
	 */
	getModelRole(role: ModelRole | string): string | undefined;
	/**
	 * Get a model role from only the global settings layer (an {@link overlay}'s own, else its parent's).
	 */
	getGlobalModelRole(role: ModelRole | string): string | undefined;
	/**
	 * Get a model role from only the current project settings layer (an {@link overlay}'s own, else its parent's).
	 */
	getProjectModelRole(role: ModelRole | string): string | undefined;
	/**
	 * Report which layer actually supplies the effective model role across
	 * full merge precedence (runtime override → config overlay → session
	 * model preset → project → global → default). Unlike
	 * {@link getModelRoleSource}, this accounts for runtime, config-overlay
	 * and session-preset layers and detects ownership by key presence rather
	 * than normalized value, so a `null` tombstone in the overlay, runtime
	 * or preset layer correctly blocks lower layers. A role the session
	 * preset sets reports as `runtime`: it lasts as long as the session.
	 * The project layer is checked through {@link projectLayerForMerge}
	 * because a project null is a cleared value (falls back to global), not
	 * a tombstone.
	 */
	getModelRoleProvenance(role: ModelRole | string): SettingProvenance;
	/**
	 * Get the persisted layer supplying a model role (project/global/default only).
	 */
	getModelRoleSource(role: ModelRole | string): "project" | "global" | "default";
	/**
	 * Raw `modelPresets` entry for `name` from the highest-precedence layer that
	 * defines it (runtime override → config overlay → project → global), whole —
	 * same-name entries are NOT deep-merged across layers. A `null` entry on a
	 * tombstoning layer (runtime, overlay) hides the preset; a `null` anywhere
	 * else counts as unset. Falls back to the parent chain like the model-role
	 * layer helpers.
	 */
	getOwnedModelPreset(name: string): {
		entry: unknown;
		source: "runtime" | "overlay" | "project" | "global";
	} | undefined;
	/**
	 * Get all model roles (helper for modelRoles record).
	 */
	getModelRoles(): ReadOnlyDict<string>;
	overrideModelRoles(roles: ReadOnlyDict<string>): void;
	/** The model preset of the session these settings serve, if any. */
	get sessionModelPreset(): SessionModelPreset | undefined;
	/**
	 * Bind these settings to the model preset of the session they serve. Over the project and
	 * global config, below the `--config` overlay and runtime overrides (`--smol`): the preset's
	 * roles, as `modelPresets.<name>` defines them now (a later edit reaches the session), then the
	 * session's own role edits; a `null` role is unset. Roles neither sets come from `modelRoles`.
	 * The preset's `defaultThinkingLevel`, when it has one, replaces the configured one. Bind the
	 * root instance: on an overlay the preset sits over the parent's merged view, runtime overrides
	 * included.
	 */
	setSessionModelPreset(preset: SessionModelPreset | undefined): void;
	/**
	 * Observe edits a config write made to the bound session preset instead of the config it masks
	 * (see {@link #editSessionModelPreset}), so the session can record them. Returns the unsubscribe.
	 */
	onSessionModelPresetEdit(listener: () => void): () => void;
	/**
	 * Read-only view of these settings with the session put on `preset` (none when undefined) and its
	 * runtime role overrides dropped, as `/modelpreset switch` and `clear` do; these settings stay as
	 * they are.
	 */
	previewSessionModelPreset(preset: SessionModelPreset | undefined): Settings;
	/** Drop the runtime override (a launch flag such as `--smol`) of `role`, so the layers below decide it. */
	clearModelRoleOverride(role: string): void;
}
type AgentSource = "bundled" | "user" | "project";
type StructuredSubagentSchemaMode = "permissive" | "strict";
type StructuredSubagentSchemaSource = "caller" | "agent" | "session" | "none";
type StructuredSubagentValidationStatus = "valid" | "invalid" | "unavailable";
interface StructuredSubagentOutput {
	source: StructuredSubagentSchemaSource;
	mode: StructuredSubagentSchemaMode;
	status: StructuredSubagentValidationStatus;
	data?: unknown;
	error?: string;
}
type AgentStreaming = {
	kind: "thinking";
} | {
	kind: "text";
} | {
	kind: "call";
	tool: string;
	args?: string;
	argsKey?: string;
	intent?: string;
};
interface AgentProgress$1 extends AgentProgress {
	agentSource: AgentSource;
	assignment?: string;
	/**
	 * What the model is producing now, while a response streams. A call it finished writing stays
	 * until it starts running ({@link currentTool}); reasoning and prose clear when the response ends.
	 */
	streaming?: AgentStreaming;
	modelOverride?: string | string[];
	/** Explicit pre-expansion model role alias selected for this run. */
	modelRole?: string;
	/** Provider/id including routing, with no added thinking suffix. */
	resolvedModelIdentity?: string;
	/** Explicit thinking metadata; never inferred from the model identity. */
	resolvedThinkingLevel?: ConfiguredThinkingLevel;
	/** True when {@link resolvedModel} is the target of an active retry fallback (not the originally configured model). Lets observer-only UIs (collab guests, Agent Hub rows with no live session) flag the fallback and keep the provider. */
	resolvedModelIsFallback?: boolean;
	/** Extension routing note (e.g. model-pools) explaining why {@link resolvedModel} was chosen. */
	resolvedModelRoute?: string;
	/** True when a live advisor was attached to this run's session, not merely enabled in settings. */
	advisor?: boolean;
	/** The agent's latest self-estimate of task completion (0–100), from the periodic `task.completionProbe` side request. */
	completionPercent?: number;
	/**
	 * The agent's current step in its own words (one line, ≤ 80 chars), from the
	 * same probe reply as {@link completionPercent}. Running rows prefer it over
	 * `lastIntent`; the job widget uses it as its stage line.
	 */
	stage?: string;
	/**
	 * What the agent says shows its progress live (one line, ≤ 200 chars), e.g.
	 * "BENCH lines in cargo-bench pipe:1, tok_s higher is better, target 70% of roofline";
	 * from the probe reply. Feeds the job widget author's brief; never rendered.
	 */
	watch?: string;
	/** Data extracted by registered subprocess tool handlers (keyed by tool name) */
	extractedToolData?: Record<string, unknown[]>;
	/**
	 * Auto-retry state when the subagent is sleeping between provider retries
	 * (e.g. 429 rate-limit with retry-after). Cleared when the retry resolves
	 * or fails. Surfacing this to the parent prevents the task tool from
	 * looking indefinitely "in progress" when a child is actually blocked on
	 * provider quota.
	 */
	retryState?: {
		attempt: number;
		maxAttempts: number;
		delayMs: number;
		errorMessage: string;
		startedAtMs: number;
	};
	/**
	 * Terminal retry failure surfaced once the subagent gave up retrying
	 * (e.g. retry-after exceeded the cap, or all attempts exhausted). Carries
	 * the final error so the parent UI can render "blocked: rate-limited"
	 * instead of waiting for a status that never arrives.
	 */
	retryFailure?: {
		attempt: number;
		errorMessage: string;
	};
	/**
	 * Snapshot of the most recent `task` tool call's in-flight `TaskToolDetails`,
	 * captured from `tool_execution_update`. Lets the parent UI surface live
	 * nested-subagent progress while this agent is still inside its own `task`
	 * call. Cleared when the call ends — finalized data lives in
	 * `extractedToolData.task` after that.
	 */
	inflightTaskDetails?: TaskToolDetails;
}
interface SingleResult {
	index: number;
	id: string;
	agent: string;
	agentSource: AgentSource;
	task: string;
	assignment?: string;
	description?: string;
	lastIntent?: string;
	exitCode: number;
	output: string;
	stderr: string;
	truncated: boolean;
	/**
	 * Parsed structured completion and validation metadata, when this invocation
	 * selected an output schema or strict schema mode.
	 */
	structuredOutput?: StructuredSubagentOutput;
	durationMs: number;
	/** Cumulative input + output + cacheWrite tokens across all turns. Excludes cacheRead (re-reads cached context every turn, making cumulative sum misleading). */
	tokens: number;
	/** Count of assistant requests (assistant message_end events) across the run. */
	requests: number;
	/** Latest per-turn context size at task completion. See `AgentProgress.contextTokens`. */
	contextTokens?: number;
	/** Model's context window in tokens, when known. */
	contextWindow?: number;
	modelOverride?: string | string[];
	/** Explicit pre-expansion model role alias selected for this run. */
	modelRole?: string;
	/** Resolved model display string in the form `<provider>/<id>`, optionally suffixed with `:<thinkingLevel>` when the level was set explicitly. Omitted from tool-result JSON when undefined to keep wire payloads small. */
	resolvedModel?: string;
	/** Retains the unambiguous identity from {@link AgentProgress.resolvedModelIdentity}. */
	resolvedModelIdentity?: string;
	/** Retains {@link AgentProgress.resolvedThinkingLevel} after settlement. */
	resolvedThinkingLevel?: ConfiguredThinkingLevel;
	/** True when {@link resolvedModel} is the target of an active retry fallback. Mirrors {@link AgentProgress.resolvedModelIsFallback} onto the settled result. */
	resolvedModelIsFallback?: boolean;
	/** Mirrors {@link AgentProgress.resolvedModelRoute} onto the settled result. */
	resolvedModelRoute?: string;
	/** Retains {@link AgentProgress.advisor} after the advised session is disposed. */
	advisor?: boolean;
	error?: string;
	aborted?: boolean;
	abortReason?: string;
	/** Aggregated usage from the subprocess, accumulated incrementally from message_end events. */
	usage?: Usage;
	/** Output path for the task result */
	outputPath?: string;
	/**
	 * Ran inside an isolation worktree. Such agents are parked without a
	 * reviver once the worktree is torn down, so they are never resumable or
	 * messageable after the run — summaries must not suggest otherwise.
	 */
	isolated?: boolean;
	/** Patch path for isolated worktree output */
	patchPath?: string;
	/**
	 * Whether `patchPath` holds a non-empty root-repo diff. `false` when the
	 * agent's changes all live in nested repos (see `nestedPatchPaths`), so
	 * summaries do not claim the root patch captured anything.
	 */
	hasRootChanges?: boolean;
	/** Branch name for isolated branch-mode output */
	branchName?: string;
	/**
	 * Baseline commit SHA the task branch was created from. Passed to
	 * `mergeTaskBranches` so cherry-pick uses the inclusive range
	 * `branchBaseSha..branchName` and preserves every agent commit's message.
	 */
	branchBaseSha?: string;
	/** Nested repo patches to apply after parent merge */
	nestedPatches?: NestedRepoPatch[];
	/**
	 * On-disk copies of `nestedPatches`, one file per nested repo, written
	 * before the isolation workspace is torn down. The workspace is the only
	 * other copy of that work, so these paths are the durable record.
	 */
	nestedPatchPaths?: string[];
	/** Data extracted by registered subprocess tool handlers (keyed by tool name) */
	extractedToolData?: Record<string, unknown[]>;
	/**
	 * Terminal retry failure, when the subagent exited because the auto-retry
	 * loop gave up (retry-after exceeded the cap, or all attempts exhausted).
	 * Lets the parent task tool surface a "blocked: rate-limited" outcome
	 * instead of a generic failure.
	 */
	retryFailure?: {
		attempt: number;
		errorMessage: string;
	};
	/** Output metadata for agent:// URL integration */
	outputMeta?: {
		lineCount: number;
		charCount: number;
	};
	/** Bash jobs still running when the agent finished, now the parent's (`task.pendingJobs: handoff`). */
	handedOffJobs?: HandedOffJob[];
}
interface TaskToolDetails {
	projectAgentsDir: string | null;
	results: SingleResult[];
	totalDurationMs: number;
	/** Aggregated usage across all subagents. */
	usage?: Usage;
	outputPaths?: string[];
	progress?: AgentProgress$1[];
	async?: {
		state: "running" | "completed" | "failed";
		jobId: string;
		jobIds?: readonly string[];
		type: "task";
	};
}
interface NestedRepoPatch {
	relativePath: string;
	patch: string;
}
declare const CACHE_RETENTION_SETTING_VALUES: readonly [
	"auto",
	"short",
	"long",
	"none"
];
type CacheRetentionSettingValue = (typeof CACHE_RETENTION_SETTING_VALUES)[number];
interface AiuTotals {
	reportedZero?: true;
	/** Reported charge in nano-AIU (1e9 = 1 credit). */
	nano: number;
	/** Calls whose model declares a billing frame (`reports-aiu`) that never arrived; positive makes `nano` a lower bound. */
	unknownCalls: number;
}
type JobWidgetState = 
/** The cheap model is writing the spec; the view holds the model-free fallback meanwhile. */
"authoring"
/** The spec's rules drive the view. */
 | "live"
/** No spec (no model, authoring failed, nothing to read yet): last line and rates only. */
 | "fallback";
interface JobWidgetTrend {
	/** `▲ 15%`, `▼ 3.2 ms`. */
	text: string;
	/** `success` when the move is toward `better`, `error` away from it, `muted` without a direction. */
	tone: "success" | "error" | "muted";
}
interface JobWidgetHeadline {
	/** Formatted value with its unit. */
	text: string;
	/** What the value is, when the title does not already say it (`decode`, `p50`). */
	label?: string;
	trend?: JobWidgetTrend;
}
interface JobWidgetSparkBlock {
	kind: "spark";
	/** What the series measures (`tok/s · nvfp4 b1`). */
	label: string;
	/** At most 48 values, oldest first, already downsampled. */
	values: number[];
	/** Domain of the chart; covers the values and every mark. */
	min: number;
	max: number;
	/** Horizontal reference lines in value units (a target, a baseline). */
	marks?: {
		value: number;
		label: string;
		tone?: TspTone;
	}[];
	/** Latest value, formatted (`186 tok/s`). */
	last: string;
	/** Per-point tooltip text, same length as `values` (`12:04:31 · 186 tok/s`). */
	tips?: string[];
	tone?: TspTone;
}
interface JobWidgetBarsBlock {
	kind: "bars";
	label: string;
	items: {
		label: string;
		value: number;
		text: string;
		tone?: TspTone;
	}[];
	/** The value a full bar stands for. */
	max: number;
}
interface JobWidgetMeterBlock {
	kind: "meter";
	label: string;
	/** 0–1. */
	value: number;
	/** `7/9 trials`. */
	text: string;
	tone?: TspTone;
}
interface JobWidgetStatBlock {
	kind: "stat";
	items: {
		label: string;
		text: string;
		tone?: TspTone;
		trend?: JobWidgetTrend;
	}[];
}
interface JobWidgetGridBlock {
	kind: "grid";
	label: string;
	items: {
		label: string;
		text: string;
		tone: TspTone;
	}[];
}
interface JobWidgetTextBlock {
	kind: "text";
	text: string;
}
type JobWidgetBlock = JobWidgetSparkBlock | JobWidgetBarsBlock | JobWidgetMeterBlock | JobWidgetStatBlock | JobWidgetGridBlock | JobWidgetTextBlock;
interface JobWidgetView {
	/** Short name of what is being watched (`loadtest · 3 models`). */
	title: string;
	headline?: JobWidgetHeadline;
	/** What the job is doing now: a subagent's stage, or the last line of output. */
	stage?: string;
	/** Top to bottom; the first block is the primary one, and compact views show only it. */
	blocks: JobWidgetBlock[];
	state: JobWidgetState;
	/** Epoch ms of the newest data the view reflects. */
	updatedAt: number;
}
interface ContextUsage {
	/** Estimated context tokens. */
	tokens: number;
	contextWindow: number;
	/** Context usage as percentage of context window. */
	percent: number;
}
interface CustomAgentMessages {
	bashExecution: BashExecutionMessage;
	pythonExecution: PythonExecutionMessage;
	custom: CustomMessage$1;
	hookMessage: HookMessage$1;
	branchSummary: BranchSummaryMessage;
	compactionSummary: CompactionSummaryMessage;
	fileMention: FileMentionMessage;
}
type CustomMessageContent = string | (TextContent | ImageContent)[];
interface BashExecutionMessage {
	role: "bashExecution";
	command: string;
	output: string;
	exitCode: number | undefined;
	cancelled: boolean;
	truncated: boolean;
	/** Images extracted from terminal graphics in the command's stdout. */
	images?: ImageContent[];
	meta?: OutputMeta;
	timestamp: number;
	/** If true, this message is excluded from LLM context (!! prefix) */
	excludeFromContext?: boolean;
	/** Command ended in a different working directory than it started in; next command resets cwd. */
	movedCwd?: boolean;
	/** Command ended with `set -e` enabled; next command starts with it off. */
	errexit?: boolean;
}
interface PythonExecutionMessage {
	role: "pythonExecution";
	code: string;
	output: string;
	exitCode: number | undefined;
	cancelled: boolean;
	truncated: boolean;
	meta?: OutputMeta;
	timestamp: number;
	/** If true, this message is excluded from LLM context ($ prefix) */
	excludeFromContext?: boolean;
}
interface CustomMessage$1<T = unknown> {
	role: "custom";
	customType: string;
	content: CustomMessageContent;
	display: boolean;
	details?: T;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** Rendered and saved, never sent to the model (like `!!` bash rows). */
	excludeFromContext?: boolean;
	timestamp: number;
}
interface HookMessage$1<T = unknown> {
	role: "hookMessage";
	customType: string;
	content: CustomMessageContent;
	display: boolean;
	details?: T;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	timestamp: number;
}
interface FileMentionMessage {
	role: "fileMention";
	files: Array<{
		path: string;
		content: string;
		lineCount?: number;
		/** File size in bytes, if known. */
		byteSize?: number;
		/** Why the file contents were omitted from auto-read. */
		skippedReason?: "tooLarge" | "binary";
		image?: ImageContent;
		audio?: AudioContent;
		video?: VideoReferenceContent;
	}>;
	timestamp: number;
}
type CompactionMethod = "remote" | "snapcompact" | "handoff" | "soft" | "spotlight" | "shake" | "smolscan";
type PendingIdleCompactionReason = "expired" | "refresh-missed" | "idle-timeout" | "model-switch";
interface PendingColdCompaction {
	/** First eligible method that will run (e.g. `"spotlight"` or `"shake"`). */
	readonly method: CompactionMethod;
	/** Ordered fallback methods evaluated by the idle gate. */
	readonly methods: readonly CompactionMethod[];
	/** Why the gate will run on the next user turn. */
	readonly reason: PendingIdleCompactionReason;
	/** Target token budget when the method trims to a target (`spotlight`, `shake`, `smolscan`). */
	readonly targetTokens?: number;
	/** Current context tokens, at or over `thresholdTokens`. */
	readonly contextTokens: number;
	/** Token count this pass runs from: the idle threshold, or after a switch the model's lower compaction trigger. */
	readonly thresholdTokens: number;
}
interface SessionLeaseReport {
	held: string[];
	unknown: string[];
}
type PromptCacheRefresh = "prewarm" | "replay";
interface SourceMeta {
	/** Provider ID that loaded this item */
	provider: string;
	/** Provider display name (for UI) */
	providerName: string;
	/** Absolute path to the source file */
	path: string;
	/** Whether this came from user-level, project-level, or native config */
	level: "user" | "project" | "native";
	/**
	 * Registry or CLI source that supplied a plugin root, when the provider
	 * tracks it (currently `claude-plugins`: `"omp"` for omp's own registry,
	 * `"plugin-dir"` for `--plugin-dir`).
	 */
	origin?: string;
	/**
	 * Plugin or package name supplying this item, for registry-backed providers
	 * (`claude-plugins` and `agent-plugins` use the plugin name, `omp-plugins`
	 * the extension package directory name, `skillshare` the package name).
	 * Preferred by `skillNamespace` in `extensibility/skills.ts` over parsing
	 * the item's path, since installed plugin caches
	 * (`~/.omp/plugins/cache/plugins/<marketplace>/<plugin>/<version>/skills/...`)
	 * put the version, not the plugin name, in the path segment owning `skills/`.
	 */
	pluginName?: string;
	/**
	 * Filesystem-resolved plugin root supplying this item. Body read paths
	 * substitute `${CLAUDE_PLUGIN_ROOT}` / `${OMP_PLUGIN_ROOT}` in Markdown
	 * bodies with it, matching Claude Code's in-body resolution (#20165).
	 */
	pluginRoot?: string;
}
interface Rule {
	/** Rule name (derived from filename) */
	name: string;
	/** Absolute path to rule file */
	path: string;
	/** Rule content (after frontmatter stripped) */
	content: string;
	/** Globs this rule applies to (if any) */
	globs?: string[];
	/** Whether to always include this rule */
	alwaysApply?: boolean;
	/** Description (for agent-requested rules) */
	description?: string;
	/** Regex condition(s) that can trigger TTSR interruption. */
	condition?: string[];
	/** ast-grep pattern condition(s) that can trigger TTSR interruption (edit/write streams only). */
	astCondition?: string[];
	/**
	 * Judged-rule question: asked of the `judge` model role once an in-scope output completes,
	 * never mid-stream. A yes delivers the rule as a non-interrupting warning; `condition` /
	 * `astCondition`, when also set, only gate whether the question is asked.
	 */
	question?: string;
	/** Optional stream scope tokens (for example: text, thinking, tool:edit(*.ts)). */
	scope?: string[];
	/** Lowercased agent-name globs this rule applies to (absent = every agent). */
	agents?: string[];
	/** Per-rule TTSR interrupt mode override (falls back to global ttsr.interruptMode). */
	interruptMode?: "never" | "prose-only" | "tool-only" | "always";
	/** Per-rule TTSR repeat override (falls back to global ttsr.repeatMode); `always` is a one-turn gap, so the retry or continuation its own reminder spawns cannot re-fire it. */
	repeatMode?: "once" | "after-gap" | "always";
	/** Source metadata */
	_source: SourceMeta;
}
type TodoStatus = "pending" | "in_progress" | "completed" | "abandoned";
interface TodoItem {
	content: string;
	status: TodoStatus;
	details?: string;
	notes?: string[];
}
interface TodoPhase {
	name: string;
	tasks: TodoItem[];
}
interface JobTextChunk {
	/** Offset of `text`'s first unit; past the requested `from` when older text was dropped. */
	start: number;
	/** Offset just past `text`: the next read's `from`. */
	end: number;
	text: string;
	/** Whether more text may arrive. */
	open: boolean;
}
interface JobTextSource {
	/** Stable id a widget rule names in `from`: `out`, `pipe:1`, `file:2`, `tools`, `cargo-bench:pipe:1`. */
	readonly id: string;
	/** What the text is, for the widget author (`cargo nextest run … → tail -n 5`). */
	readonly label: string;
	read(from: number): JobTextChunk;
}
interface JobWidgetBrief {
	kind: "bash" | "task";
	/** bash: the full command line. */
	command?: string;
	/** bash: seconds until the command is killed; absent when it has no timeout. */
	timeoutSec?: number;
	/** task: the assignment the subagent was given. */
	task?: string;
	/** The model's intent line on the call that started the job. */
	intent?: string;
	/** task: what the subagent says is worth watching, from its completion probe. */
	watch?: string;
	/** task: the subagent's current stage, from its completion probe. */
	stage?: string;
}
interface JobWidgetInputs {
	/** The job's text sources now; a task's list grows as its subagent starts jobs. */
	sources(): readonly JobTextSource[];
	brief(): JobWidgetBrief;
}
interface PublishedShellJob {
	readonly id: string;
	readonly token: number;
	readonly label: string;
	readonly pid?: number;
	readonly deadlineAt?: number;
	readonly observeOnly: boolean;
	readonly streams: boolean;
}
interface RetryErrorUpdate {
	entryId: string;
	persistenceKey?: string;
	note: string;
	retryRecovery: AssistantRetryRecovery;
}
type CacheWarmingMode = "off" | "streaming" | "idle";
type CacheWarmingRentMethod = PromptCacheRefresh;
interface CacheWarmingRefreshStart {
	phase: "streaming" | "idle";
	method: CacheWarmingRentMethod;
	provider: string;
	model: string;
}
interface CacheWarmingRefreshEnd extends CacheWarmingRefreshStart {
	outcome: "hit" | "miss" | "error" | "aborted";
	/** Present only when onWarmed recorded this refresh, including an aborted one the provider had already accepted. */
	usage?: Usage;
	/** Why warming stopped; absent when warming continues (the refresh rescheduled, or a new request replaced the run). */
	warmingStopReason?: string;
}
interface WorkPoolYieldItem {
	id: string;
	index: number;
}
interface RuntimeIdentity {
	/** omp package version. */
	version: string;
	/** Source checkout commit; absent for installed builds. */
	commit?: string;
	/** Source checkout branch; absent on a detached HEAD. */
	branch?: string;
	/** Historical uncommitted-diff hash from older session entries; new entries omit it. */
	diff?: string;
	/** Free-form name from `OMP_BUILD_LABEL`. */
	label?: string;
}
declare const TITLE_CHANGE_ENTRY_TYPE = "title_change";
type SessionTitleSource = "auto" | "user";
type SessionOrigin = "chrome";
interface SessionHeader {
	type: "session";
	version?: number;
	id: string;
	title?: string;
	titleSource?: SessionTitleSource;
	timestamp: string;
	cwd: string;
	/**
	 * Set when another client started the session ({@link SessionOrigin}); only that client lists it, so the
	 * terminal's resume picker, `--continue`, recent sessions and ACP listings skip it. An explicit
	 * `--resume <id|path>` still opens it.
	 */
	origin?: SessionOrigin;
	/**
	 * Additional workspace directories beyond `cwd` (multi-root workspace).
	 * Absolute, normalized, deduplicated. Absent on legacy single-cwd sessions.
	 * See {@link SessionWorkspace} in `./session-workspace`.
	 */
	additionalDirectories?: string[];
	parentSession?: string;
	/** What created this session from `parentSession`. Absent on sessions written before it was recorded. */
	forkTrigger?: SessionForkTrigger;
	/** A rewind, edit or retry: the last entry it kept from `parentSession` (null: none, it went back to the start). */
	forkedAt?: string | null;
	/**
	 * A rewind, edit or retry: the session whose own turns it went back into, the one it branches off in the
	 * conversation. `parentSession` is the session it was made from, which itself may have gone back past there.
	 */
	branchOf?: string;
	/**
	 * Set, to the `parentSession` id, when this session is that same conversation
	 * continued in a new file because it could not keep writing its own (another
	 * live process held it, or the file changed under it). Resuming the parent
	 * resumes the most recently active continuation instead. Forks never set it.
	 */
	continuationOf?: string;
	/** Prior absolute JSONL locations recorded by successful session moves. */
	previousSessionFiles?: string[];
	/** Local-only provider prompt-cache identity inherited by exact-route full forks; omitted from shares and HTML. */
	providerPromptCacheKey?: string;
	/**
	 * Session kind. Absent = "agent" (tools enabled). "chat" = tool-free
	 * conversation; stamped at creation, never mutated.
	 */
	kind?: "chat";
	/** Local-only Task candidate, gated by the actual request model's cache policy; omitted from shares and HTML. */
	taskPromptCacheKey?: string;
	/**
	 * Last entry a fork copied from its parent with the inherited spend reset (`forkFrom` with
	 * `resetInheritedCost`). Model calls at or before it, in file order, are the parent's: billing
	 * readers that see both transcripts leave them to the parent. Kept by sessions derived from the fork.
	 */
	inheritedThroughEntryId?: string;
	/** Spend this session already held when it was forked: its counters start from zero above it. */
	forkBaseline?: SessionSpend;
}
interface SessionSpend {
	own: number;
	subagents: number;
	aiu?: AiuTotals;
}
type SessionForkTrigger = (typeof SESSION_FORK_TRIGGERS)[number];
declare const SESSION_FORK_TRIGGERS: readonly [
	"rewind",
	"edit",
	"retry",
	"fork",
	"btw",
	"tan",
	"transfer",
	"collab",
	"task",
	"linked"
];
interface SessionEntryBase$1 {
	type: string;
	id: string;
	parentId: string | null;
	timestamp: string;
	/**
	 * omp build that wrote this entry, set on every entry this session's process authors. Copies
	 * (forks, branches, collab replicas) keep the original writer. Absent on older entries.
	 */
	runtime?: RuntimeIdentity;
	/**
	 * Active leaf at append time, for an entry written off the active branch (late usage,
	 * a background bash result routed back to the branch it started on). The loader replays
	 * it instead of treating this entry as the leaf, so resume keeps the branch the live
	 * session was on. Absence keeps the ordinary last-entry semantics; null records a
	 * cleared leaf.
	 */
	activeLeafId?: string | null;
}
interface SessionMessageEntry extends SessionEntryBase$1 {
	type: "message";
	message: AgentMessage;
}
type JudgmentRecordAnswer = number | [
	choice: string,
	confidence: number
] | [
	score: number,
	confidence: number
] | [
	top: number,
	bottom: number,
	left: number,
	right: number,
	confidence: number
];
interface JudgmentRecord {
	/** Hex `sha256` of the canonical state (and image digests): the cache's `judgment_state.hash`. */
	state: string;
	/** Answers the request produced, by question id; empty when it failed. */
	answers: Record<string, JudgmentRecordAnswer>;
	/** Questions of the same judgment the cache answered: not billed and not in `answers`. */
	cached?: number;
}
interface CompletionRecord {
	/** User-turn text the model was sent; absent when the request read the conversation at the entry's `parentId`. */
	prompt?: string;
	/** Reply text as the model produced it, before parsing. */
	reply?: string;
	/**
	 * Composer predictions: whether the reply was offered as the composer's suggestion. Absent on other side
	 * channels and on records written before it existed.
	 */
	offered?: boolean;
}
interface ModelUsageEntry extends SessionEntryBase$1 {
	type: "model_usage";
	purpose: string;
	/** Resolved model role used for the call, such as `tiny` or `smol`. */
	role?: string;
	api: string;
	provider: string;
	model: string;
	usage: Usage;
	stopReason: StopReason;
	errorMessage?: string;
	/**
	 * A cache-warm refresh that answered for the conversation as it stood: when it was sent (a hit restarts
	 * the cache lifetime then) and whether it read the cache. Absent on a failed, replaced or outdated refresh.
	 */
	cacheRefresh?: {
		sentAt: number;
		hit: boolean;
	};
	/** Wall time of the request in milliseconds. */
	duration?: number;
	/** Milliseconds until the first streamed token. */
	ttft?: number;
	/** What a native judge was asked and answered. */
	judgment?: JudgmentRecord;
	/** What a text side channel (title generation) was sent and replied. */
	completion?: CompletionRecord;
}
interface ThinkingLevelChangeEntry extends SessionEntryBase$1 {
	type: "thinking_level_change";
	thinkingLevel?: string | null;
	/**
	 * The user-configured selector at the time of this change: `"auto"` when auto
	 * mode was active, otherwise the concrete level. Absent on entries written
	 * before auto-mode persistence existed; readers fall back to `thinkingLevel`.
	 */
	configured?: string | null;
}
interface ModelFallbackCause {
	/** The model the session left, named as in `retry_fallback_applied.from` (`provider/modelId`, plus any `:thinking` level). */
	from: string;
	/**
	 * - `request-error`: a request to `from` failed.
	 * - `agent-loop`: the agent loop stopped the turn itself (e.g. an unmet soft tool requirement); no request failed.
	 * - `usage-preflight`: usage health moved the request before it was sent.
	 * - `missing-credential`: `from`'s provider had no usable credential.
	 */
	trigger: "request-error" | "agent-loop" | "usage-preflight" | "missing-credential";
	/** The failed turn's error, or the usage or credential condition. */
	reason?: string;
}
interface ModelChangeEntry extends SessionEntryBase$1 {
	type: "model_change";
	/** Model in "provider/modelId" format */
	model: string;
	/** Role: "default", "smol", "slow", etc. Undefined treated as "default" */
	role?: string;
	/** True when this transition selected a retry-fallback model rather than the configured model. */
	resolvedModelIsFallback?: boolean;
	/** Why the retry fallback that wrote this entry switched models. */
	fallback?: ModelFallbackCause;
}
type SamplingParameter = "temperature" | "topP" | "topK";
type SamplingOverrides = Readonly<Partial<Record<SamplingParameter, number>> & {
	doses?: ModelDoses;
}>;
interface SamplingChangeEntry extends SessionEntryBase$1 {
	type: "sampling_change";
	sampling: SamplingOverrides;
}
interface ServiceTierChangeEntry extends SessionEntryBase$1 {
	type: "service_tier_change";
	serviceTier: ServiceTierByFamily | null;
}
interface ModelPresetEntry extends SessionEntryBase$1, Partial<Omit<SessionModelPreset, "preset">> {
	type: "model_preset";
	preset: string | null;
}
interface CompactionEntry$1<T = unknown> extends CompactionEntry<T>, SessionEntryBase$1 {
	type: "compaction";
	/** Estimated context tokens after the rewrite (display metadata). */
	tokensAfter?: number;
	/** Method that produced this entry; absent on legacy sessions and extension-provided compactions. */
	method?: CompactionMethod;
	/** Idle cause belongs to the summary, not a second display message. */
	idle?: IdleCompactionInfo;
}
interface BranchSummaryEntry$1<T = unknown> extends BranchSummaryEntry<T>, SessionEntryBase$1 {
	type: "branch_summary";
}
interface ResetBoundaryEntry extends SessionEntryBase$1 {
	type: "reset_boundary";
}
interface CustomEntry<T = unknown> extends SessionEntryBase$1 {
	type: "custom";
	customType: string;
	data?: T;
}
interface LabelEntry extends SessionEntryBase$1 {
	type: "label";
	targetId: string;
	label: string | undefined;
}
interface TitleChangeEntry extends SessionEntryBase$1 {
	type: typeof TITLE_CHANGE_ENTRY_TYPE;
	title: string;
	previousTitle?: string;
	source: SessionTitleSource;
	trigger?: string;
}
interface TtsrInjectionEntry extends SessionEntryBase$1 {
	type: "ttsr_injection";
	/** Names of rules that were injected */
	injectedRules: string[];
}
interface CredentialPinEntry extends SessionEntryBase$1 {
	type: "credential_pin";
	/** Provider id the pin applies to (e.g. "anthropic"). */
	provider: string;
	/** `credentialPinHash()` of the serving account's identity + scope tuple. */
	hash: string;
}
interface PersistedSessionInit {
	/** System prompt blocks exactly as sent to the model. */
	systemPrompt: string[];
	/** Initial task/user message */
	task: string;
	/**
	 * Shared `context` of the `task` call that spawned it. Only the system prompt carries it, so the
	 * agent's view shows it above the transcript. Absent when the spawn had none, or on older files.
	 */
	context?: string;
	/** Tools available to the agent */
	tools: string[];
	/** Names in `tools` presented as tool commands instead of top-level tools (absent from older files). */
	mountedTools?: string[];
	/** Agent definition name (for example `scout` or `reviewer`). */
	agent?: string;
	/** Semantic model role declared by the agent, retained even after concrete model resolution. */
	modelRole?: string;
	/** Initially resolved provider/model selector for historical display. */
	resolvedModel?: string;
	/** The model came from a per-call `model`; cold revival re-checks it against the current operator grants. */
	perCallModel?: boolean;
	/** Exact canonical provider/id[@upstream] identity, without a thinking suffix; required for per-call revival. */
	perCallModelIdentity?: string;
	/** Configured thinking selector, or null when unset; required for per-call revival. */
	perCallThinkingLevel?: ConfiguredThinkingLevel | null;
	/**
	 * True when an `effort` hint held the spawn to `task.maxEffort` / `task.maxEffortByModel`; cold revival holds
	 * the session to the live ceiling again. Absent on per-call workers (their revival applies it) and on older files.
	 */
	taskEffortCeiling?: boolean;
	/**
	 * The spawning session's effective effort, which capped this subagent's thinking; cold revival caps it there
	 * again. Absent when the parent thought `off` or had no effort surface, and on older files.
	 */
	parentEffortCeiling?: Effort;
	/** Subagent's `subagent:<id>` retry fallback role as installed at spawn; cold revival reinstalls it. Absent when none was installed or on older files. */
	retryFallback?: RetryFallbackRole;
	/** Whether the agent definition is read-only, allowing an exact zero-LoC attribution. */
	readOnly?: boolean;
	/** Output schema if structured output was requested. */
	outputSchema?: unknown;
	/** Enforcement policy recorded with the output schema for faithful revival. */
	outputSchemaMode?: StructuredSubagentSchemaMode;
	/** Whether revival must retain only the explicitly persisted tool names. */
	restrictToolNames?: boolean;
	/** MCP servers the subagent was limited to (`[]` = none); absent = every server, or an older file. */
	mcpServers?: string[];
	/** Spawn allowlist the subagent ran with ("" = none, "*" = any, else CSV); absent on pre-spawns files. */
	spawns?: string;
	/** The agent's `readSummarize` setting (`false` = read summarization disabled); absent uses the session default. */
	readSummarize?: boolean;
	/** The agent's `memory` setting (`false` = memory backend and autolearn off); absent uses the session default. */
	memory?: boolean;
	/**
	 * Names of the skills the subagent was given, recorded when its agent declares a `skills` allowlist; cold revival
	 * restores exactly these instead of rediscovering every skill. Absent when the agent declares none.
	 */
	skills?: string[];
	/** Names in {@link skills} the subagent kept out of its `<skills>` listing; revival keeps them unlisted. */
	hiddenSkills?: string[];
	/** Effective advisor for this subagent: `"on"` = advisor-role model, else an explicit model pattern; absent = unadvised. */
	advisor?: string;
	/** Effective thresholds for a child with an explicit compaction override. */
	compactionThreshold?: {
		thresholdPercent: number;
		thresholdTokens: number;
	};
	/** Effective `providers.cacheRetention` for a child with an explicit `task.agentCacheRetentionOverrides` entry. */
	cacheRetention?: CacheRetentionSettingValue;
	/** True when the subagent ran inside an isolation worktree: never revivable, transcript-only after park. Absent on older files. */
	isolated?: boolean;
	/** Work-pool yield items of the last model call; revival restores them so the yield tool matches. Absent when none. */
	workPoolYieldItems?: WorkPoolYieldItem[];
	/**
	 * Id of the parent's `task` call that spawned this subagent. `omp --restore` reads it to tell
	 * which of the parent's cut-off calls continue as restored background jobs. Absent on older files.
	 */
	parentToolCallId?: string;
}
interface SessionInitEntry extends SessionEntryBase$1, Omit<PersistedSessionInit, "systemPrompt"> {
	type: "session_init";
	/** System prompt blocks exactly as sent to the model; files written before blocks were kept store one joined string. */
	systemPrompt: string[] | string;
}
interface ModeChangeEntry extends SessionEntryBase$1 {
	type: "mode_change";
	/** Current mode name, or "none" when exiting a mode */
	mode: string;
	/** Optional mode-specific data (e.g. plan file path) */
	data?: Record<string, unknown>;
}
interface CustomMessageEntry<T = unknown> extends SessionEntryBase$1, Pick<Message, "shakeRewriteAt"> {
	type: "custom_message";
	customType: string;
	content: string | (TextContent | ImageContent)[];
	details?: T;
	display: boolean;
	/** Who initiated this message for billing/attribution semantics. */
	attribution?: MessageAttribution;
	/** Rendered and saved, never sent to the model (like `!!` bash rows). */
	excludeFromContext?: boolean;
	/** True for prompt preludes; false for a companion type delivered AFTER its owner. */
	promptPrelude?: boolean;
}
type SessionEntry = SessionMessageEntry | ModelUsageEntry | ThinkingLevelChangeEntry | ModelChangeEntry | ServiceTierChangeEntry | ModelPresetEntry | SamplingChangeEntry | CompactionEntry$1 | BranchSummaryEntry$1 | CustomEntry | CustomMessageEntry | LabelEntry | TitleChangeEntry | TtsrInjectionEntry | SessionInitEntry | ModeChangeEntry | CredentialPinEntry | ResetBoundaryEntry;
type FileEntry = SessionHeader | SessionEntry;
interface SessionTreeNode {
	entry: SessionEntry;
	children: SessionTreeNode[];
	/** Resolved label for this entry, if any */
	label?: string;
}
interface UsageStatistics {
	input: number;
	output: number;
	cacheRead: number;
	cacheWrite: number;
	totalTokens: number;
	orchestrationInput: number;
	orchestrationOutput: number;
	orchestrationCacheRead: number;
	premiumRequests: number;
	cost: number;
	/** Portion of {@link cost} carried by completed `task` results (direct children's spend). */
	subagentCost: number;
	/** Server-reported AI credits (nano-AIU) of this session's own calls: assistant messages and `model_usage`. */
	aiuNano: number;
	aiuReportedZero?: true;
	/** Own calls whose model declares a billing frame that never arrived; positive makes `aiuNano` a lower bound. */
	aiuUnknownCalls: number;
}
interface GoalModeState {
	enabled: boolean;
	mode: "active" | "exiting";
	reason?: "completed";
	goal: Goal;
}
type LivePhase = "connecting" | "listening" | "working" | "speaking" | "muted" | "error";
type MentionCategoryId = "files" | "models" | "chat" | "vcs" | "integrations" | "ssh" | "secrets";
interface BashResult extends OutputSummary {
	backgroundJobs?: readonly PublishedShellJob[];
	exitCode: number | undefined;
	cancelled: boolean;
	/** True when the command was killed by its timeout deadline (not a user abort). */
	timedOut?: boolean;
	/** The command ended through `exit` or `set -e`: the termination path, not a claim about what was left; a trailing `exit` sets it too. */
	exited?: boolean;
	/** The final trace snapshot of an embedded-shell run started with `onTrace`. */
	trace?: ShellTrace;
	/** The native minimizer's rewrite, set when its output replaced the raw stream. */
	minimized?: MinimizedMeta;
	workingDir?: string;
	/** The command ended in another directory than it started in (a `cd` in it); the next command starts in its own `cwd`. */
	movedCwd?: boolean;
	/** The command ended with `set -e` on; the next command starts with it off. */
	errexit?: boolean;
	/**
	 * The shell stopped delivering output before the command's output ended (the output
	 * consumer stalled or failed), so `output` lacks its tail; `exitCode` is still the command's own.
	 */
	outputIncomplete?: boolean;
	/** Terminal graphics extracted from raw stdout before sanitization or truncation. */
	images?: ImageContent[];
	/**
	 * Set when the command overlapped another one on the session's persistent
	 * shell and so ran in a fork of it, which saw the shell's state as of before
	 * that command.
	 */
	fork?: ShellForkOutcome;
}
interface ShellForkOutcome {
	/**
	 * What it set (variables, functions, aliases, options, traps) carried back into
	 * the session's shell, a name both set keeping the value of the command that
	 * ended last; `false`: it stayed in the fork.
	 */
	carried: boolean;
	/** It left background jobs running in the fork, where later commands' `jobs`, `wait` and `%N` miss them. */
	jobs: boolean;
}
interface SubagentProgressPayload {
	index: number;
	agent: string;
	agentSource: AgentSource;
	task: string;
	parentToolCallId?: string;
	/** Registry id of the spawning subagent for nested spawns; absent at the root. */
	parentSubagentId?: string;
	assignment?: string;
	progress: AgentProgress$1;
	sessionFile?: string;
	/** See {@link SubagentLifecyclePayload.detached}. */
	detached?: boolean;
}
type SubagentRunEnd = "completed" | "failed" | "aborted";
interface SubagentLifecyclePayload {
	id: string;
	agent: string;
	agentSource: AgentSource;
	description?: string;
	status: "started" | SubagentRunEnd;
	sessionFile?: string;
	parentToolCallId?: string;
	/** Registry id of the spawning subagent for nested spawns; absent at the root. */
	parentSubagentId?: string;
	index: number;
	/**
	 * Spawn runs as a detached background job: the parent turn keeps working
	 * while this agent runs. Sync task spawns (parent blocked on the call) and
	 * eval `agent()` bridge spawns (rendered inside their eval cell) leave this
	 * unset — surfaces like the subagent HUD only list detached spawns.
	 */
	detached?: boolean;
}
interface SubagentEventPayload {
	id: string;
	event: AgentSessionEvent;
}
type AgentSessionEvent = AgentEvent | {
	type: "agent_pause";
	/** Messages of the model loop that stopped, as its `agent_end` would carry them. */
	messages: AgentMessage[];
	/**
	 * True when the model finished its turn and something outside it resumes the run:
	 * queued input, a peer message, a background-job result or a child agent. False
	 * while the session continues the model's own work (retry, compaction continuation,
	 * stop-time reminders, hook continuations).
	 */
	yielded: boolean;
	/**
	 * True when nothing the session scheduled resumes the run: it waits only on outside
	 * work (a background job, child agent or peer message; see {@link WakeSources}).
	 */
	awaiting: boolean;
} | {
	type: "auto_compaction_start";
	reason: "threshold" | "overflow" | "idle" | "incomplete";
	action: "context-full" | "remote" | "handoff" | "shake" | "spotlight" | "smolscan" | "snapcompact";
} | {
	type: "auto_compaction_end";
	action: "context-full" | "remote" | "handoff" | "shake" | "spotlight" | "smolscan" | "snapcompact";
	result: CompactionResult | undefined;
	aborted: boolean;
	willRetry: boolean;
	errorMessage?: string;
	/** True when compaction was skipped for a benign reason. */
	skipped?: boolean;
} | {
	type: "manual_compaction_start";
	/** The `/compact <mode>` subcommand, when one was given. */
	mode?: string;
} | {
	type: "manual_compaction_end";
	/** Present when the compaction committed. */
	result?: CompactionResult;
	/** True when the compaction was cancelled (abort, or a `session_before_compact` hook). */
	aborted: boolean;
	/** True when there was nothing to compact; `errorMessage` says why. */
	skipped?: boolean;
	errorMessage?: string;
} | {
	type: "auto_retry_start";
	attempt: number;
	maxAttempts: number;
	delayMs: number;
	errorMessage: string;
	errorId?: number;
} | {
	type: "auto_retry_end";
	success: boolean;
	attempt: number;
	finalError?: string;
	retryErrors?: RetryErrorUpdate[];
} | ({
	type: "cache_warming_start";
} & CacheWarmingRefreshStart) | ({
	type: "cache_warming_end";
} & CacheWarmingRefreshEnd) | {
	type: "retry_fallback_applied";
	from: string;
	to: string;
	role: string;
	reason?: string;
} | {
	type: "retry_fallback_succeeded";
	model: string;
	role: string;
} | {
	type: "model_changed";
} | {
	type: "config_warnings_changed";
} | {
	type: "advisor_cost_changed";
} | {
	type: "advisor_yielded";
} | {
	type: "advisor_catchup_start";
	advisors: string[];
} | {
	type: "advisor_catchup_end";
} | {
	type: "ttsr_triggered";
	rules: Rule[];
} | {
	type: "todo_reminder";
	todos: TodoItem[];
	attempt: number;
	maxAttempts: number;
} | {
	type: "todo_auto_clear";
} | {
	type: "todo_updated";
	phases: TodoPhase[];
} | {
	type: "irc_message";
	message: CustomMessage$1;
} | {
	type: "notice";
	level: "info" | "warning" | "error";
	message: string;
	source?: string;
} | {
	type: "thinking_level_changed";
	thinkingLevel: ThinkingLevel | undefined;
	/** The user-configured selector when it differs from the effective level. */
	configured?: ConfiguredThinkingLevel;
	/** The level `auto` resolved to this turn, once classified. */
	resolved?: Effort;
} | {
	type: "goal_updated";
	goal: Goal | null;
	state?: GoalModeState;
}
/**
 * Coalesced authoritative snapshot of the user-restorable queue whenever its
 * displayable contents change. Remote UIs subscribe instead of polling
 * get_queue; advisor cards and internal steers are deliberately absent (same
 * filter as get_queue).
 */
 | {
	type: "queue_update";
	steering: SessionQueuedMessage[];
	followUp: SessionQueuedMessage[];
	display: QueueDisplaySnapshot;
};
interface QueueDisplaySnapshot {
	steering: readonly string[];
	followUp: readonly string[];
	liveSteered: number;
	richText?: {
		steering: readonly (RichText | undefined)[];
		followUp: readonly (RichText | undefined)[];
	};
}
interface IdleMaintenancePlan {
	/** Epoch ms the armed idle compaction fires; absent when none is armed. */
	compactionAt?: number;
	/** An idle compaction started by this scheduler is running. */
	compacting: boolean;
}
type AdvisorRuntimeStatus = "running" | "paused" | "quota_exhausted" | "error" | "no_model";
interface AdvisorStatusOverviewEntry {
	name: string;
	status: AdvisorRuntimeStatus;
	model?: Pick<Model, "provider" | "id">;
	yielded: boolean;
	backlog: number;
	isPaused: boolean;
}
type JobOutputKind = "output" | "pipe" | "file";
interface JobOutputStreamInfo {
	readonly id: number;
	readonly kind: JobOutputKind;
	readonly label: string;
	readonly lines: number;
	readonly partial: boolean;
	readonly firstKeptLine: number;
	readonly bytes: number;
	readonly open: boolean;
	readonly binary: boolean;
	readonly modified?: number;
	readonly replacedBy?: number;
}
interface JobOutputReadRequest {
	readonly from: number;
	readonly max: number;
	readonly newest?: boolean;
}
interface JobOutputLines {
	readonly from: number;
	readonly lines: readonly string[];
	readonly clipped: readonly number[];
	readonly firstKeptLine: number;
	readonly total: number;
	readonly partial: boolean;
	readonly open: boolean;
	readonly binary: boolean;
}
interface JobOutputSet {
	list(): Promise<readonly JobOutputStreamInfo[]>;
	readLines(streamId: number, request: JobOutputReadRequest): Promise<JobOutputLines | undefined>;
}
interface JobResultTail {
	readonly streamId: number;
	readonly uri: string;
	readonly from: number;
	readonly lines: readonly string[];
	readonly fragment?: string;
	/** True when `uri` points at a saved artifact that outlives the job row. */
	readonly spilled?: boolean;
}
type UsageLimitState = {
	/** Requests are served on the provider's low-priority (slow) lane. */
	stage: "low_priority";
	/** Epoch seconds when the limit that was hit resets. */
	resetsAtSec: number;
	/** Percent of the low-priority allowance still available, when reported. */
	allowanceLeftPercent?: number;
} | {
	/** Requests run on a short wrap-up allowance past the limit. */
	stage: "wrap_up";
	/** Epoch seconds when the limit that was hit resets, if reported. */
	resetsAtSec?: number;
	/** Whether paid extra usage serves requests once the allowance is spent. */
	extraUsage: boolean;
};
interface ScheduledPrompt {
	/** Session-unique number `/schedule cancel` takes. */
	readonly id: number;
	readonly text: string;
	/** Epoch ms the prompt is sent at. */
	readonly dueAt: number;
	readonly createdAt: number;
}
type MemoryBackendId = "off" | "local" | "hindsight" | "mnemopi" | "sharpshooter";
interface BtwHistoryTurn {
	question: string;
	/** Images attached to the question, sent again with it on later follow-ups. */
	images?: readonly ImageContent[];
	answer: string;
	status: "running" | "complete" | "cancelled" | "error" | "interrupted";
	createdAt: number;
	updatedAt: number;
	error?: string;
}
interface BtwHistoryRecord extends BtwHistoryTurn {
	id: string;
	leafId: string | null;
	/** Display heading for the topic, e.g. `/sitrep`; `question` keeps the full text sent to the model. */
	title?: string;
	followUps?: readonly BtwHistoryTurn[];
}
interface ExtensionAskDialogOption {
	label: string;
	description?: string;
	preview?: string;
}
interface ExtensionAskDialogQuestion {
	id: string;
	question: string;
	header?: string;
	options: ExtensionAskDialogOption[];
	multi?: boolean;
	recommended?: number;
}
interface ExtensionAskDialogResultItem {
	id: string;
	question: string;
	options: string[];
	multi: boolean;
	selectedOptions: string[];
	customInput?: string;
	customInputImages?: ImageContent[];
	note?: string;
	noteImages?: ImageContent[];
	/** Label of the option the note is on; unset when it is on the custom answer. */
	noteOption?: string;
	timedOut?: boolean;
}
interface ExtensionAskDialogSubmitResult {
	kind: "submit";
	results: ExtensionAskDialogResultItem[];
}
interface ExtensionAskDialogChatResult {
	kind: "chat";
}
type ExtensionAskDialogResult = ExtensionAskDialogSubmitResult | ExtensionAskDialogChatResult;
interface LogoutAccount {
	credentialId: number;
	provider: string;
	label: string;
	detail: string;
	type: "api_key" | "oauth";
	active: boolean;
	connection?: {
		disconnectLabel: string;
		manage?: {
			label: string;
			url: string;
		};
	};
}
type RpcGoalOp = "get" | "create" | "resume" | "pause" | "drop";
interface RpcGoalResult {
	goal: Goal | null;
	state: GoalModeState | null;
}
interface RpcModelPickerRole {
	role: string;
	/** The role's display tag. */
	label: string;
	/** Auto-selected: the role has no configured model. */
	auto?: boolean;
}
interface RpcModelPickerRow {
	provider: string;
	id: string;
	name: string;
	/** The quick role this row applies (`@` search); the client passes it to `set_model`. */
	role?: string;
	/** Visible roles the model holds, built-in order first. */
	roles?: RpcModelPickerRole[];
	/** Steps of the model's thinking slider, low to high; absent when it has no effort to pick. */
	thinking?: ConfiguredThinkingLevel[];
	/** Model rows: the session's level as this model would run it. Quick-role rows: the role's explicit level. */
	thinkingLevel?: ConfiguredThinkingLevel;
	/** The session's context exceeds the model's window. */
	overContext?: boolean;
	/** The session runs this row: its model, or under `@` its active quick role. */
	current?: boolean;
}
interface RpcModelPickerResult {
	rows: RpcModelPickerRow[];
	/** Leading rows in the Recent block; 0 when there is no such split. */
	recent: number;
	/** Matching rows before the limit. */
	total: number;
	/** Preferred model the session left during a usage/rate-limit fallback, when standing in. */
	preferredModel?: PreferredModel | null;
}
interface RpcMessagesPage {
	messages: AgentMessage[];
	nextCursor?: string;
	/** Opaque cursor for the preceding page when paging backwards (`tail: true`). */
	prevCursor?: string;
	/** Zero-based index of `messages[0]` (or `totalMessages` when empty) within the snapshot when tail-paging. */
	startOffset?: number;
	totalMessages: number;
	/** Authoritative session identity of this page snapshot. */
	sessionId?: string;
	/** Authoritative SessionManager.bodyRevision of this page snapshot. */
	bodyRevision?: number;
	/** True when this page begins strictly after a requested `afterEntryId` anchor. */
	incremental?: boolean;
	/** Present on the first page when `afterEntryId` was supplied: whether the anchor exists on the active branch. */
	anchorFound?: boolean;
}
declare const debugSchema: FluentType<{
	action: "output" | "sessions" | "modules" | "pause" | "continue" | "scopes" | "threads" | "attach" | "launch" | "evaluate" | "terminate" | "variables" | "disassemble" | "stack_trace" | "read_memory" | "loaded_sources" | "set_breakpoint" | "remove_breakpoint" | "set_instruction_breakpoint" | "remove_instruction_breakpoint" | "data_breakpoint_info" | "set_data_breakpoint" | "remove_data_breakpoint" | "step_over" | "step_in" | "step_out" | "write_memory" | "custom_request";
	offset?: number | undefined;
	cwd?: string | undefined;
	program?: string | undefined;
	name?: string | undefined;
	data?: string | undefined;
	access_type?: "write" | "read" | "readWrite" | undefined;
	pid?: number | undefined;
	timeout?: number | undefined;
	line?: number | undefined;
	args?: string[] | undefined;
	condition?: string | undefined;
	levels?: number | undefined;
	port?: number | undefined;
	host?: string | undefined;
	command?: string | undefined;
	adapter?: string | undefined;
	file?: string | undefined;
	function?: string | undefined;
	hit_condition?: string | undefined;
	expression?: string | undefined;
	context?: string | undefined;
	frame_id?: number | undefined;
	scope_id?: number | undefined;
	variable_ref?: number | undefined;
	memory_reference?: string | undefined;
	instruction_reference?: string | undefined;
	instruction_count?: number | undefined;
	instruction_offset?: number | undefined;
	count?: number | undefined;
	data_id?: string | undefined;
	arguments?: Record<string, unknown> | undefined;
	resolve_symbols?: boolean | undefined;
	allow_partial?: boolean | undefined;
	start_module?: number | undefined;
	module_count?: number | undefined;
}, {
	action: "output" | "sessions" | "modules" | "pause" | "continue" | "scopes" | "threads" | "attach" | "launch" | "evaluate" | "terminate" | "variables" | "disassemble" | "stack_trace" | "read_memory" | "loaded_sources" | "set_breakpoint" | "remove_breakpoint" | "set_instruction_breakpoint" | "remove_instruction_breakpoint" | "data_breakpoint_info" | "set_data_breakpoint" | "remove_data_breakpoint" | "step_over" | "step_in" | "step_out" | "write_memory" | "custom_request";
	offset?: number | undefined;
	cwd?: string | undefined;
	program?: string | undefined;
	name?: string | undefined;
	data?: string | undefined;
	access_type?: "write" | "read" | "readWrite" | undefined;
	pid?: number | undefined;
	timeout?: number | undefined;
	line?: number | undefined;
	args?: string[] | undefined;
	condition?: string | undefined;
	levels?: number | undefined;
	port?: number | undefined;
	host?: string | undefined;
	command?: string | undefined;
	adapter?: string | undefined;
	file?: string | undefined;
	function?: string | undefined;
	hit_condition?: string | undefined;
	expression?: string | undefined;
	context?: string | undefined;
	frame_id?: number | undefined;
	scope_id?: number | undefined;
	variable_ref?: number | undefined;
	memory_reference?: string | undefined;
	instruction_reference?: string | undefined;
	instruction_count?: number | undefined;
	instruction_offset?: number | undefined;
	count?: number | undefined;
	data_id?: string | undefined;
	arguments?: Record<string, unknown> | undefined;
	resolve_symbols?: boolean | undefined;
	allow_partial?: boolean | undefined;
	start_module?: number | undefined;
	module_count?: number | undefined;
}>;
type DebugParams = typeof debugSchema.infer;
type OutputArtifactError = "open" | "write" | "flush" | "end";
interface OutputSummary {
	output: string;
	truncated: boolean;
	totalLines: number;
	totalBytes: number;
	outputLines: number;
	outputBytes: number;
	/** Bytes elided from the middle when head-retain mode is active. */
	elidedBytes?: number;
	/** Lines elided from the middle when head-retain mode is active. */
	elidedLines?: number;
	/** Bytes dropped by the per-line column cap (sum across all lines). */
	columnDroppedBytes?: number;
	/** Number of distinct lines that hit the per-line column cap. */
	columnTruncatedLines?: number;
	/**
	 * 1-indexed first and last lines the column cap cut, numbered as in the
	 * artifact. Absent when the numbering cannot match the artifact (an inline
	 * substitute was capped, or `replace()` rewrote the buffer).
	 */
	columnTruncatedRange?: {
		first: number;
		last: number;
	};
	/** Configured per-line column cap in effect (UTF-8 bytes), when > 0. */
	columnMax?: number;
	/** Spill id of the full output (`local://<id>.log`) when truncated */
	artifactId?: string;
	/**
	 * Bytes the artifact cap dropped from the middle of the saved file. When
	 * set, `local://<id>.log` holds a head/tail sample, not the full output.
	 */
	artifactElidedBytes?: number;
	/** Full raw output was not completely saved; artifactId is unavailable. */
	artifactError?: OutputArtifactError;
}
type LineRange = {
	start: number;
	end: number;
};
interface TruncationMeta {
	direction: "head" | "tail" | "middle";
	truncatedBy: "lines" | "bytes" | "middle";
	totalLines: number;
	totalBytes: number;
	outputLines: number;
	outputBytes: number;
	maxBytes?: number;
	/** Line range shown (1-indexed, inclusive). Omitted for middle elision. */
	shownRange?: LineRange;
	/** Head/tail line ranges shown when direction === "middle". */
	headRange?: LineRange;
	tailRange?: LineRange;
	elidedBytes?: number;
	elidedLines?: number;
	/** Artifact ID if full output was saved */
	artifactId?: string;
	/** Bytes the artifact cap dropped from the saved file's middle; the artifact is then a head/tail sample. */
	artifactElidedBytes?: number;
	/** Next offset for pagination (head truncation only) */
	nextOffset?: number;
	/** The single shown line is a byte-capped preview of one oversized line; renders a "partial" notice. */
	partialLine?: boolean;
}
type SourceMeta$1 = {
	type: "path" | "url" | "internal" | "report";
	value: string;
};
interface LimitsMeta {
	matchLimit?: {
		reached: number;
		suggestion: number;
	};
	/** `suggestion` is omitted at the tool's hard cap; `requested` is a caller limit clamped down to `reached`. */
	resultLimit?: {
		reached: number;
		suggestion?: number;
		requested?: number;
	};
	headLimit?: {
		reached: number;
		suggestion: number;
	};
	/**
	 * `unit` is absent in sessions persisted before it was recorded. `lines` spans the cut lines;
	 * `selectorBase` is what a `:raw:<line>-<line>` selector reads one whole from (else the spill).
	 */
	columnTruncated?: {
		maxColumn: number;
		unit?: "bytes" | "chars";
		artifactId?: string;
		artifactElidedBytes?: number;
		lines?: {
			first: number;
			last: number;
		};
		selectorBase?: string;
		/** The first cut line exceeds what one `:raw` read returns; that read stops at this many bytes. */
		rawByteCap?: number;
	};
}
interface MinimizedMeta {
	filter: string;
	inputBytes: number;
	outputBytes: number;
	artifactId: string;
}
interface OutputMeta {
	truncation?: TruncationMeta;
	/** Capture failure of this output itself; aggregate reports keep source failures on their entries. */
	artifactError?: OutputArtifactError;
	source?: SourceMeta$1;
	/** The output is a bounded page its `source` re-reads with line selectors; spill-to-artifact skips it. */
	pagedSource?: true;
	/** LSP diagnostic info (for edit/write tools). */
	diagnostics?: {
		summary: string;
		messages: string[];
	};
	limits?: LimitsMeta;
	minimized?: MinimizedMeta;
}
type AsyncJobType = "bash" | "task" | "eval" | "extension";
type AsyncJobOrigin = "command" | "shellChild" | "eval";
interface AsyncJobDetails extends Record<string, unknown> {
	/** Images recovered from command output, independent of text truncation. */
	images?: ImageContent[];
	/** Tool output metadata needed when a completion is delivered or recovered later. */
	meta?: OutputMeta;
}
interface AsyncJob {
	readonly generation: number;
	origin?: AsyncJobOrigin;
	holdsRun?: boolean;
	deadlineAt?: number;
	quietEligible?: boolean;
	quiet?: boolean;
	outputs?: JobOutputSet;
	resultTail?: JobResultTail;
	/** Unused long-first-wait credit: this job spent its nonzero foreground window before promotion. */
	foregroundWindowSpent?: boolean;
	id: string;
	type: AsyncJobType;
	status: "running" | "completed" | "failed" | "cancelled";
	startTime: number;
	/** When the job's run settled; `endTime - startTime` is its frozen run duration. */
	endTime?: number;
	/** Compatibility timestamp set after the job body has fully settled, including cancellation. */
	endedAt?: number;
	label: string;
	/**
	 * What the job is for, in the model's words: the `i` intent on the call
	 * that started it, as one line of plain text. Job views lead with it over
	 * the `label`. Only tools whose call starts a single job set it.
	 */
	intent?: string;
	/**
	 * The tool call whose run this job is (an `eval` cell, a `bash` command). A session tool
	 * called from inside that run (eval's tool bridge, a shell tool command) carries it as
	 * `parentToolCallId`, so it can tell the job it runs in from the jobs it may wait on.
	 */
	toolCallId?: string;
	/**
	 * The user's request a `/tan` job carries out, verbatim. The owner never ran
	 * that work, so its completion reaches the owner as a breadcrumb and a hidden
	 * record linking the output, never as an `async-result` turn, and the job
	 * never holds the owner's run open ({@link holdsOwnerRun}).
	 */
	request?: string;
	abortController: AbortController;
	promise: Promise<void>;
	resultText?: string;
	errorText?: string;
	/**
	 * Parsed structured completion for a job whose work selected an output
	 * schema. Set from the body's {@link AsyncJobRunResult} or from an
	 * {@link AsyncJobError}. The job row is the carrier — every delivery
	 * attempt, redelivery, and `proc://` snapshot reads it from here.
	 */
	structured?: StructuredSubagentOutput;
	/** Latest progress text the running job reported (a bash job's output tail). */
	progressText?: string;
	/** Latest tool-render details reported by the running job. */
	latestDetails?: AsyncJobDetails;
	/**
	 * Registry id of the agent that owns the job (e.g. "Main", "AuthLoader"):
	 * the one that registered it, or the parent a finishing subagent handed it
	 * to ({@link AsyncJobManagerApi.transferJobs}). Used by scoped cancel/list
	 * APIs so a subagent's teardown does not cancel its parent's jobs, and to
	 * route the result. Undefined for callers that don't supply an id (e.g.
	 * legacy tests, SDK consumers without an agent context).
	 */
	ownerId?: string;
	/**
	 * Registry id of the subagent this job runs (task/tan/vibe jobs). Lets
	 * job-view code link a job row to its AgentRegistry ref even when the job
	 * id differs from the agent id (vibe turn jobs, tan clones).
	 */
	agentId?: string;
	/**
	 * Whether this job's turn published the agent's `<agentId>.md` output. A
	 * follow-up turn that neither yielded nor produced a message result writes
	 * none, so `agent://<agentId>` still holds an earlier turn's output; job
	 * bodies that know this report it so deliveries advertise only the handles
	 * that answer for this turn. Undefined where the body does not report it.
	 */
	agentOutputPublished?: boolean;
	/** The process the job runs, when it spawns one. */
	process?: AsyncJobProcess;
	/** What the job's live widget reads; set by bash and task jobs. */
	widgetInputs?: JobWidgetInputs;
	/**
	 * Job is registered but parked behind a caller-managed gate (e.g. a task
	 * batch semaphore). Queued jobs do not count toward the running-job limit
	 * until the caller invokes `markRunning()` from the run context.
	 */
	queued?: boolean;
	/**
	 * Job backs a foreground tool call that may still auto-background. It is
	 * hidden from job listings and its delivery is suppressed until
	 * {@link AsyncJobManager.backgroundJob} promotes it; a call that finishes in
	 * the foreground hands it to {@link AsyncJobManager.releaseForegroundJob}.
	 */
	foreground?: boolean;
	/**
	 * Wave key shared by the jobs one `task` call started with `wake: "all"`.
	 * A member that settles while another of the same owner and key still runs
	 * holds its push for a window ({@link AsyncJobManagerOptions.waveHoldMs});
	 * each later settle restarts the window for every member it holds. The
	 * window's end, or the last member settling or being cancelled (a cancelled
	 * job delivers nothing, so its run need not finish unwinding), releases the
	 * held pushes back to back in registration order, so the owner wakes once
	 * per batch, never blocked for long on one slow member.
	 */
	deliveryGroup?: string;
	/** Epoch ms when this settled wave member's held push is released, while held (see {@link deliveryGroup}). */
	waveHeldUntil?: number;
	/**
	 * Disposal closure for a detached spawn's temporary artifacts directory
	 * that `runStructuredSubagent()` retained past completion (so a
	 * delayed `agent://<id>` handle in an `async-result` delivery still
	 * resolves). The manager invokes and clears this exactly once — on
	 * eviction or manager disposal — so the retained directory does not
	 * outlive the job row it was kept alive for.
	 */
	retainedArtifactsCleanup?: () => Promise<void>;
}
interface AsyncJobProcess {
	/** Stable PID of a lone external eligible for service adoption, never a pipeline stage. */
	readonly adoptablePid?: number;
	/** Full command line; the job label is cut to 120 characters. */
	readonly command: string;
	/** Directory the command started in. */
	readonly cwd: string;
	/** Live pids the command spawned, in spawn order; empty before it starts and after it ends. */
	pids(): readonly number[];
	/** Whether the shell child's whole process tree has ended, even while its output is still being saved. */
	exited?(): boolean;
	/**
	 * The command's output that never reaches its own: copies of the bytes crossing its pipes and the files it
	 * redirects into, kept with the job row (`proc://<id>/streams`).
	 */
	readonly streams?: PipeStreams;
	/** Milliseconds since the UNIX epoch the command last wrote its own output; undefined before it wrote. */
	outputModified?(): number | undefined;
	/**
	 * The run's shell trace: the live one while it runs, the final one once it ended. Undefined before the first
	 * poll, and always with the shell visualization off.
	 */
	trace?(): ShellTrace | undefined;
}
type AsyncJobSnapshotItem = Pick<AsyncJob, "id" | "type" | "status" | "label" | "intent" | "startTime" | "endTime" | "endedAt" | "agentId" | "ownerId"> & {
	cancellationPending?: boolean;
	resultPreview?: string;
	errorPreview?: string;
	previewTruncated?: boolean;
	/** Full command line of a job that runs a process; `label` is cut to 120 characters. */
	command?: string;
	/** The job's live widget (frozen once it settles), when a spec or fallback exists. */
	widget?: JobWidgetView;
	/** One line on what the command does and when it ends, while widgets are on (`JobWidgetRegistry.caption`). */
	caption?: string;
	/**
	 * A running task job's latest completion self-estimate (0–100) from the subagent
	 * completion probe (`task.completionProbe`); absent until the first estimate and once settled.
	 */
	completionPercent?: number;
};
interface HandedOffJob {
	deadlineAt?: number;
	observeOnly?: boolean;
	id: string;
	/** The job's command, cut like {@link AsyncJobSnapshotItem.label}. */
	label: string;
}
interface ContextUsageBreakdown {
	contextWindow: number;
	anchored: boolean;
	usedTokens: number;
	systemPromptTokens: number;
	systemToolsTokens: number;
	systemContextTokens: number;
	instructionFilesTokens: number;
	skillsTokens: number;
	messagesTokens: number;
}
interface SessionStats {
	/** Entire session journal, including pre-compaction entries and sibling branches. */
	history?: UsageStatistics & {
		sampledAt: number;
	};
	sessionFile: string | undefined;
	sessionId: string;
	userMessages: number;
	assistantMessages: number;
	toolCalls: number;
	toolResults: number;
	totalMessages: number;
	tokens: {
		input: number;
		output: number;
		reasoning: number;
		cacheRead: number;
		cacheWrite: number;
		total: number;
	};
	premiumRequests: number;
	cost: number;
	credits?: {
		cost: number;
		committedCost: number;
		acuCost: number;
	};
	/** Calls whose provider reported no token counts (`Usage.tokensMissing`): `tokens` and `cost` undercount them. */
	tokensMissingCalls?: number;
	/** Server-reported AI credits of the session and its subagent tree; absent until a call reported or missed one. */
	aiu?: AiuTotals;
	/** Concrete provider-routed model ids with finalized turn counts. */
	routedModels?: Record<string, number>;
	/** Failed edits by the engine's `errorKind`. */
	editRejections?: Record<string, number>;
	contextUsage?: ContextUsage;
}
type RestoredQueuedMessage = {
	text: string;
	richText?: RichText;
	images?: ImageContent[];
	audios?: AudioContent[];
};
interface RestoredQueuedMessageWithDelivery extends RestoredQueuedMessage {
	mode: "steer" | "followUp";
	timestamp: number;
}
interface SessionQueuedMessage extends RestoredQueuedMessage {
	id: string;
	editable: boolean;
	timestamp: number;
}
interface PreferredModel {
	/** `provider/id` of the model the session left, with routing and no thinking suffix. */
	selector: string;
	/** Whether the session returns to it by itself (the revert policy allows it). */
	returns: boolean;
	/** Earliest reported reset of its usage (epoch ms), when one was reported. */
	resetsAt: number | undefined;
}
interface RetryFallbackRole {
	/** Selector the role is assigned (the chain's primary). */
	primary: string;
	/** Fallback selectors walked after the primary; empty explicitly disables fallbacks. */
	chain: string[];
}
interface MemoryInjectionPlan {
	notes: string;
	summary: string;
	learned: string;
	/** Approximate tokens each part uses (~4 chars/token, as the budget is counted). */
	tokens: {
		notes: number;
		summary: number;
		learned: number;
		budget: number;
	};
	/** Notes and lessons are injected whole, newest lesson first; these count how many fit. */
	notesIncluded: number;
	lessonsIncluded: number;
	summaryTruncated: boolean;
}
interface MemoryActivity {
	phase: "reading" | "consolidating";
	/** Sessions read so far and expected in this run (reading phase). */
	done: number;
	total: number;
}
interface MemoryListEntry {
	/** The bullet line as stored; edits name the entry by it. */
	line: string;
	text: string;
	/** Lessons only: where the lesson came from. */
	context?: string;
}
type MemoryListEditFailure = "empty" | "not_found" | "full";
type MemoryListEditResult = {
	ok: true;
	line?: string;
} | {
	ok: false;
	reason: MemoryListEditFailure;
};
type MemorySourceState = 
/** Read, and something was worth keeping. */
"remembered"
/** Read; nothing in it was worth keeping. */
 | "nothing"
/** Kept out of memory by the user. */
 | "forgotten"
/** Being read right now. */
 | "reading"
/** Reading failed; it is retried later. */
 | "failed"
/** Changed too recently; read once it has been idle long enough. */
 | "waiting"
/** Eligible and not read yet. */
 | "queued"
/** Older than the pipeline looks back. */
 | "old";
interface MemorySource {
	threadId: string;
	/** The session file; absent when the session was deleted after being read. */
	sessionPath?: string;
	title?: string;
	/** Last change to the session, ms since epoch (0 when unknown). */
	updatedAt: number;
	state: MemorySourceState;
	/** What was taken from it (`remembered` only). */
	summary?: string;
	/** When it was read, ms since epoch. */
	readAt?: number;
	/** It changed after being read; the new part is read on a later update. */
	changedSinceRead?: boolean;
	forgottenAt?: number;
	error?: string;
}
interface MemoryPlaybook {
	name: string;
	description: string;
	content: string;
}
interface MemoryOverview {
	cwd: string;
	/** The project's memory folder (may not exist yet). */
	root: string;
	/** The selected `memory.backend`; the workbench edits only the local one. */
	backend: string;
	enabled: boolean;
	notes: MemoryListEntry[];
	lessons: MemoryListEntry[];
	/** `memory_summary.md`: the consolidated digest every new session starts with. */
	summary: string;
	/** `MEMORY.md`: the full consolidated notes the agent can open on demand. */
	full: string;
	playbooks: MemoryPlaybook[];
	injection: Omit<MemoryInjectionPlan, "notes" | "summary" | "learned">;
	sources: MemorySource[];
	/** Memory work under way for this project, here or in another omp process. */
	activity?: MemoryActivity & {
		elsewhere: boolean;
	};
	consolidation: {
		/** When the summary was last rebuilt, ms since epoch. */
		updatedAt?: number;
		/** The last rebuild failed with this error and will be retried. */
		error?: string;
		/** Sources changed since the last rebuild. */
		pending: boolean;
	};
	limits: {
		idleHours: number;
		maxAgeDays: number;
		perUpdate: number;
	};
	/** Models the next update would use, as `provider/id`. */
	models: {
		read?: string;
		consolidate?: string;
	};
}
type AgentEndEvent = Extract<AgentEvent, {
	type: "agent_end";
}>;
type WireAgentEnd = AgentEndEvent & {
	/** False while the run goes on: a continuation, queued input or outside work resumes it. */
	isTerminal: boolean;
	/** The model finished its turn; false while the session continues its own work (retry, reminders). */
	yielded: boolean;
	/** Only outside work (a background job, child agent or peer message) can resume the run. */
	awaitingAsyncWork?: true;
};
type WireSessionEvent = Exclude<AgentSessionEvent, {
	type: "agent_pause" | "agent_end";
}> | WireAgentEnd;
type AvailableSlashCommandSource = "builtin" | "skill" | "extension" | "custom" | "mcp_prompt" | "file";
interface RpcBrowserHostInfo {
	/** Websocket URL the host dials as the relay extension (carries its token). */
	extensionUrl: string;
}
type OrynRpcCommand = {
	id?: string;
	type: "oryn_select_model";
	role?: string;
	provider?: string;
	modelId?: string;
	/** 新线程按创建时选的 role 开场（控制面首批命令）；手动选 role 不带。 */
	startup?: boolean;
	/** 选完后再设的思考级别（压过 role 自带的）。 */
	thinkingLevel?: ThinkingLevel | "auto";
} | {
	id?: string;
	type: "oryn_mark_session_start";
	explicitModel?: boolean;
};
interface OrynSelectModelResult {
	model: Model;
	thinkingLevel?: ThinkingLevel;
	source: "role" | "manual";
	role?: string;
	alias?: string;
	/** 会话已在计划模式：启动 role 只记作进入前基线，活动模型保持计划模型，退出计划模式时切到它。 */
	baseline?: boolean;
}
interface OrynMarkSessionStartResult {
	recorded: boolean;
	source?: "startup" | "manual";
	role?: string;
	alias?: string;
	model?: string;
}
type OrynRpcResponse = {
	id?: string;
	type: "response";
	command: "oryn_select_model";
	success: true;
	data: OrynSelectModelResult;
} | {
	id?: string;
	type: "response";
	command: "oryn_mark_session_start";
	success: true;
	data: OrynMarkSessionStartResult;
};
type OrynMentionLock = MentionCategoryId;
interface RpcPlanExecutionTier {
	role: string;
	provider: string;
	/** 模型 id。 */
	model: string;
	/** 模型显示名（没有时同 id）。 */
	name: string;
	/** role 显式配置的思考级别。 */
	thinkingLevel?: ConfiguredThinkingLevel;
}
type OrynPreciseRpcCommand = {
	id?: string;
	type: "get_precise_mode";
} | {
	id?: string;
	type: "set_precise_mode";
	enabled: boolean;
};
type OrynPreciseRpcResponse = {
	id?: string;
	type: "response";
	command: "get_precise_mode";
	success: true;
	data: {
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_precise_mode";
	success: true;
	data: {
		enabled: boolean;
	};
};
type OrynSecretsRpcCommand = {
	id?: string;
	type: "oryn_register_secret";
	secretId: string;
	value: string;
	ephemeral?: boolean;
} | {
	id?: string;
	type: "oryn_unregister_secret";
	secretId: string;
};
interface OrynRegisterSecretResult {
	/** 即请求里的 secretId。 */
	id: string;
	/** ephemeral 密钥在本会话里的编号（界面显示为 `#n`）；命名密钥省略。 */
	n?: number;
}
type OrynSecretsRpcResponse = {
	id?: string;
	type: "response";
	command: "oryn_register_secret";
	success: true;
	data: OrynRegisterSecretResult;
} | {
	id?: string;
	type: "response";
	command: "oryn_unregister_secret";
	success: true;
	data: {
		removed: boolean;
	};
};
type OrynUiParityRpcCommand = {
	id?: string;
	type: "oryn_cancel_job";
	jobId: string;
};
interface OrynCancelJobResult {
	/** 只有本会话拥有、仍在运行的任务才会被取消；其它情况（不存在、已结束、属于子 agent）为 false。 */
	cancelled: boolean;
}
type OrynUiParityRpcResponse = {
	id?: string;
	type: "response";
	command: "oryn_cancel_job";
	success: true;
	data: OrynCancelJobResult;
};
interface OrynNextTurn {
	id: string;
	kind: "goal" | "loop";
	/** 紧接着哪个回合自动排上的；用户重新排上的没有。 */
	after?: string;
}
interface OrynStopNotice {
	customType: string;
	content: string;
	details?: Record<string, unknown>;
}
interface OrynToolDef {
	name: string;
	description: string;
	parameters: unknown;
}
interface OrynToolCallResult {
	content: AgentToolResult["content"];
	details?: unknown;
	isError?: boolean;
}
/** 工具运行中推送的部分结果。 */
export interface OrynToolUpdateFrame {
	type: "oryn_tool_update";
	callId: string;
	partialResult: OrynToolCallResult;
}
type OrynToolExecRpcCommand = {
	id?: string;
	type: "oryn_tool_defs";
	names?: string[];
} | {
	id?: string;
	type: "oryn_tool_call";
	callId: string;
	toolName: string;
	arguments?: Record<string, unknown>;
} | {
	id?: string;
	type: "oryn_tool_cancel";
	callId: string;
};
type OrynToolExecRpcResponse = {
	id?: string;
	type: "response";
	command: "oryn_tool_defs";
	success: true;
	data: {
		tools: OrynToolDef[];
	};
} | {
	id?: string;
	type: "response";
	command: "oryn_tool_call";
	success: true;
	data: {
		result: OrynToolCallResult;
	};
} | {
	id?: string;
	type: "response";
	command: "oryn_tool_cancel";
	success: true;
	data: {
		cancelled: boolean;
	};
};
/** 预测变化时推送的帧；`choices` 按可能性从高到低，空数组表示当前没有预测。 */
export interface OrynComposerPredictionFrame {
	type: "oryn_composer_prediction";
	choices: string[];
}
/** 空闲压缩计划变化时推送的帧（不进生成的 wire schema，与其它 Oryn 专有帧一致）。 */
export interface OrynIdleMaintenanceFrame extends IdleMaintenancePlan {
	type: "oryn_idle_maintenance";
}
export interface OrynEntryCommittedFrame {
	type: "oryn_entry_committed";
	messageId: string;
	entryId: string;
}
interface RpcLoopState {
	state: "waiting" | "running" | "paused";
	limit?: LoopLimitRuntime;
	condition?: LoopConditionConfig;
}
/** Structured provenance preserved for GUI settings persistence/source displays. */
export interface RpcSettingProvenance {
	layers: ("global" | "project" | "overlay" | "runtime")[];
	globalValue?: unknown;
	globalPath?: string;
}
/** One chat's own settings (`get_chat_config`, `set_chat_config`); a chat that saved none follows `chat.*`. */
export interface RpcChatConfig {
	/** Sent as the whole system prompt; blank sends the built-in chat prompt. */
	systemPrompt: string;
	/** `single` sends every message on its own. */
	history: "continuous" | "single";
	/** Earlier turns a continuous chat sends with each message; 0 sends all of them. */
	historyTurns: number;
}
/**
 * `set_event_filter` projection: `"full"` keeps both accumulated snapshots in `message_update`, `"delta"` replaces them
 * with the block a start event opens or an end event closes (see {@link RpcDeltaAssistantMessageEvent}).
 */
export type RpcMessageUpdates = "full" | "delta";
export type RpcCommand = {
	id?: string;
	type: "negotiate_protocol";
	protocolVersion: number;
} | {
	id?: string;
	type: "prompt";
	message: string;
	images?: ImageContent[];
	audios?: AudioContent[];
	streamingBehavior?: "steer" | "followUp";
} | {
	id?: string;
	type: "steer";
	message: string;
	images?: ImageContent[];
	audios?: AudioContent[];
} | {
	id?: string;
	type: "follow_up";
	message: string;
	images?: ImageContent[];
	audios?: AudioContent[];
} | {
	id?: string;
	type: "remove_queued_message";
	message: string;
	queue: "steering" | "followUp";
} | {
	id?: string;
	type: "promote_queued_message";
	message: string;
} | {
	id?: string;
	type: "abort";
	orynTurn?: string;
	orynNotice?: OrynStopNotice;
} | {
	id?: string;
	type: "abort_and_prompt";
	message: string;
	orynTurn?: string;
	images?: ImageContent[];
	audios?: AudioContent[];
} | {
	id?: string;
	type: "abort_and_restore_queue";
	orynTurn?: string;
} | {
	id?: string;
	type: "abort_and_deliver_queue";
	orynTurn?: string;
} | {
	id?: string;
	type: "resume";
} | {
	id?: string;
	type: "new_session";
	parentSession?: string;
	sessionId?: string;
} | {
	id?: string;
	type: "drop_session";
} | {
	id?: string;
	type: "clear_context";
} | {
	id?: string;
	type: "open_session";
	sessionDir?: string;
	sessionId?: string;
	provider?: string;
	modelId?: string;
	/** Oryn：会话的思考级别；处于计划模式时改作进入前基线，退出时恢复。 */
	thinkingLevel?: ThinkingLevel | "auto";
} | {
	id?: string;
	type: "get_state";
	includeDump?: boolean;
} | {
	id?: string;
	type: "sync_editor_draft";
	sessionId: string;
	text: string;
} | {
	id?: string;
	type: "ensure_local_directory";
} | {
	id?: string;
	type: "set_fast_mode";
	enabled: boolean;
	ultrafast?: boolean;
} | {
	id?: string;
	type: "set_ultrafast_mode";
	enabled: boolean;
} | {
	id?: string;
	type: "set_slow_mode";
	enabled: boolean;
} | {
	id?: string;
	type: "set_sampling_override";
	parameter: "temperature" | "topP" | "topK";
	value: number | null;
} | {
	id?: string;
	type: "get_session_oauth_accounts";
} | {
	id?: string;
	type: "set_session_oauth_account";
	credentialId: number | null;
} | {
	id?: string;
	type: "goal";
	op: RpcGoalOp;
	objective?: string;
	token_budget?: number;
} | {
	id?: string;
	type: "set_ask_dialog";
	enabled: boolean;
	form?: boolean;
	searchSelect?: boolean;
} | {
	id?: string;
	type: "search_select_query";
	requestId: string;
	query: string;
	cursor?: string;
} | {
	id?: string;
	type: "get_available_commands";
} | {
	id?: string;
	type: "get_entries";
	since?: string;
} | {
	id?: string;
	type: "get_tree";
} | {
	id?: string;
	type: "set_todos";
	phases: TodoPhase[];
} | {
	id?: string;
	type: "set_host_tools";
	tools: RpcHostToolDefinition[];
} | {
	id?: string;
	type: "set_host_uri_schemes";
	schemes: RpcHostUriSchemeDefinition[];
} | {
	id?: string;
	type: "set_subagent_subscription";
	level: RpcSubagentSubscriptionLevel;
} | {
	id?: string;
	type: "set_event_filter";
	events: string[] | null;
	messageUpdates?: RpcMessageUpdates;
} | {
	id?: string;
	type: "get_subagents";
} | {
	id?: string;
	type: "get_subagent_messages";
	subagentId?: string;
	sessionFile?: string;
	fromByte?: number;
	includeEntries?: boolean;
	maxBytes?: number;
} | {
	id?: string;
	type: "cancel_subagent";
	subagentId: string;
} | {
	id?: string;
	type: "steer_subagent";
	subagentId: string;
	message: string;
	images?: ImageContent[];
	orynMessageId?: string;
	orynInstance?: string;
} | {
	id?: string;
	type: "set_subagent_selection";
	subagentId: string;
	field: "model" | "effort";
	value: string;
} | {
	id?: string;
	type: "live_start";
	voice?: string;
	instructions?: string;
} | {
	id?: string;
	type: "live_connect";
	sdpOffer: string;
	voice?: string;
	instructions?: string;
} | {
	id?: string;
	type: "live_stop";
} | {
	id?: string;
	type: "live_mute";
	muted?: boolean;
} | {
	id?: string;
	type: "host_dictation_start";
} | {
	id?: string;
	type: "host_dictation_audio";
	pcm16Base64: string;
} | {
	id?: string;
	type: "host_dictation_stop";
} | {
	id?: string;
	type: "host_dictation_cancel";
} | {
	id?: string;
	type: "terminal_open";
	cols?: number;
	rows?: number;
	cwd?: string;
}
/** Run an omp subcommand that brings its own terminal UI in a revealed terminal. */
 | {
	id?: string;
	type: "terminal_run_cli";
	subcommand: RpcTerminalCliSubcommand;
	args?: string[];
}
/** Open a TUI-only screen in a revealed terminal; resolves once it is showing. */
 | {
	id?: string;
	type: "tui_open";
	surface: RpcTuiSurface;
} | {
	id?: string;
	type: "terminal_input";
	terminalId: string;
	data: string;
} | {
	id?: string;
	type: "terminal_resize";
	terminalId: string;
	cols: number;
	rows: number;
} | {
	id?: string;
	type: "terminal_close";
	terminalId: string;
} | {
	id?: string;
	type: "terminal_list";
} | {
	id?: string;
	type: "terminal_snapshot";
	terminalId: string;
}
/**
 * Opt in to running `pty: true` bash calls in a host terminal (`terminal_opened`
 * with `reveal`) and, with `agentTools`, to the agent's `terminal` tool, which
 * reads the host's terminals and runs long-lived commands in new ones.
 */
 | {
	id?: string;
	type: "terminal_configure";
	interactiveCommands: boolean;
	agentTools?: boolean;
	nativeCustom?: boolean;
}
/** Serve a private browser relay the host dials as its extension; browser opens go to the host's panel. */
 | {
	id?: string;
	type: "browser_host_start";
} | {
	id?: string;
	type: "browser_host_stop";
} | {
	id?: string;
	type: "dictation_start";
	captureId: string;
} | {
	id?: string;
	type: "dictation_stop";
} | {
	id?: string;
	type: "set_model";
	provider: string;
	modelId: string;
	thinkingLevel?: ConfiguredThinkingLevel;
	role?: string;
} | {
	id?: string;
	type: "cycle_model";
	direction?: "forward" | "backward";
} | {
	id?: string;
	type: "get_available_models";
	forceRefresh?: boolean;
} | {
	id?: string;
	type: "get_model_picker";
	query?: string;
	limit?: number;
} | {
	id?: string;
	type: "discover_provider_models";
	/** A saved provider whose credential authenticates the request when `apiKey` is absent. */
	provider?: string;
	api: string;
	baseUrl: string;
	apiKey?: string;
	authHeader?: boolean;
	headers?: Record<string, string>;
	/** The server's model-list protocol; `openai-models-list` by default. */
	discoveryType?: "ollama" | "llama.cpp" | "lm-studio" | "openai-models-list" | "proxy" | "litellm" | "openrouter";
	timeoutMs?: number;
} | {
	id?: string;
	type: "set_thinking_level";
	level: ConfiguredThinkingLevel;
} | {
	id?: string;
	type: "cycle_thinking_level";
} | {
	id?: string;
	type: "get_available_thinking_levels";
} | {
	id?: string;
	type: "set_steering_mode";
	mode: "all" | "one-at-a-time";
} | {
	id?: string;
	type: "set_follow_up_mode";
	mode: "all" | "one-at-a-time";
} | {
	id?: string;
	type: "set_interrupt_mode";
	mode: "immediate" | "wait";
} | {
	id?: string;
	type: "dequeue";
} | {
	id?: string;
	type: "get_queue";
} | {
	id?: string;
	type: "queue_edit";
	queueId: string;
	text: string;
} | {
	id?: string;
	type: "queue_remove";
	queueId: string;
} | {
	id?: string;
	type: "queue_move";
	queueId: string;
	toIndex: number;
	toLane?: "steering" | "followUp";
} | {
	id?: string;
	type: "queue_clear";
	lane?: "steering" | "followUp";
} | {
	id?: string;
	type: "get_subagent_queue";
	subagentId: string;
} | {
	id?: string;
	type: "subagent_queue_remove";
	subagentId: string;
	messageId: string;
} | {
	id?: string;
	type: "compact";
	customInstructions?: string;
} | {
	id?: string;
	type: "set_auto_compaction";
	enabled: boolean;
} | {
	id?: string;
	type: "set_cache_warming";
	mode: CacheWarmingMode;
} | {
	id?: string;
	type: "set_auto_retry";
	enabled: boolean;
} | {
	id?: string;
	type: "abort_retry";
} | {
	id?: string;
	type: "bash";
	command: string;
	excludeFromContext?: boolean;
} | {
	id?: string;
	type: "abort_bash";
} | {
	id?: string;
	type: "eval";
	language?: RpcEvalLanguage;
	code: string;
	excluded?: boolean;
} | {
	id?: string;
	type: "abort_eval";
} | {
	id?: string;
	type: "get_session_stats";
} | {
	id?: string;
	type: "get_chat_config";
} | {
	id?: string;
	type: "set_chat_config";
	config: Partial<RpcChatConfig>;
} | {
	id?: string;
	type: "set_session_pinned";
	sessionId: string;
	pinned: boolean;
} | {
	id?: string;
	type: "get_session_lease";
	sessionIds: string[];
} | {
	id?: string;
	type: "export_html";
	outputPath?: string;
} | {
	id?: string;
	type: "switch_session";
	sessionPath?: string;
	sessionId?: string;
	provider?: string;
	modelId?: string;
} | {
	id?: string;
	type: "branch";
	entryId: string;
	interrupt?: boolean;
} | {
	id?: string;
	type: "fork";
	entryId?: string;
} | {
	id?: string;
	type: "navigate_tree";
	entryId: string;
	summarize?: boolean;
	customInstructions?: string;
} | {
	id?: string;
	type: "abort_branch_summary";
} | {
	id?: string;
	type: "set_label";
	entryId: string;
	label?: string;
} | {
	id?: string;
	type: "get_branch_messages";
} | {
	id?: string;
	type: "get_config_warnings";
} | {
	id?: string;
	type: "get_advisor_status";
} | {
	id?: string;
	type: "list_reset_credits";
} | {
	id?: string;
	type: "redeem_reset_credit";
	target: RpcResetCreditTarget;
	label: string;
} | {
	id?: string;
	type: "get_last_assistant_text";
} | {
	id?: string;
	type: "get_copy_targets";
} | {
	id?: string;
	type: "set_session_name";
	name: string;
	sessionPath?: string;
} | {
	id?: string;
	type: "set_entry_label";
	entryId: string;
	label?: string;
} | {
	id?: string;
	type: "handoff";
	customInstructions?: string;
	local?: boolean;
} | {
	id?: string;
	type: "get_messages";
} | {
	id?: string;
	type: "get_messages_page";
	cursor?: string;
	limit?: number;
	tail?: boolean;
} | {
	id?: string;
	type: "get_transcript_page";
	cursor?: string;
	limit?: number;
	tail?: boolean;
	afterEntryId?: string;
	expectedSessionId?: string;
	expectedBodyRevision?: number;
} | {
	id?: string;
	type: "get_login_providers";
} | {
	id?: string;
	type: "login";
	providerId: string;
} | {
	id?: string;
	type: "set_api_key";
	providerId: string;
	apiKey: string;
} | {
	id?: string;
	type: "get_logout_accounts";
	providerId: string;
} | {
	id?: string;
	type: "logout";
	providerId: string;
	credentialId: number;
	action?: "sign-out-local" | "disconnect";
} | {
	id?: string;
	type: "get_usage";
	force?: boolean;
} | {
	id?: string;
	type: "get_settings_schema";
} | {
	id?: string;
	type: "review_foreign_config";
	choices?: Record<string, "copy" | "symlink" | "skip">;
} | {
	id?: string;
	type: "get_mention_candidates";
	token: string;
	lock?: OrynMentionLock;
} | {
	id?: string;
	type: "get_internal_url_candidates";
	token: string;
} | {
	id?: string;
	type: "get_atom_refs";
} | {
	id?: string;
	type: "get_secrets";
} | {
	id?: string;
	type: "save_secret";
	name?: string;
	value: string;
	ephemeral?: boolean;
	overwrite?: boolean;
} | {
	id?: string;
	type: "delete_secret";
	name: string;
} | {
	id?: string;
	type: "get_workspace_presets";
	cwd: string;
} | {
	id?: string;
	type: "get_gitlab_diff_slice";
	url: string;
} | {
	id?: string;
	type: "get_settings";
	paths?: string[];
} | {
	id?: string;
	type: "set_setting";
	path: string;
	value: unknown;
	scope?: "global" | "runtime";
} | {
	id?: string;
	type: "get_providers";
	forceRefresh?: boolean;
} | {
	id?: string;
	type: "set_plan_mode";
	enabled: boolean;
} | {
	id?: string;
	type: "get_plan_mode";
} | {
	id?: string;
	type: "set_precise_mode";
	enabled: boolean;
} | {
	id?: string;
	type: "get_precise_mode";
} | {
	id?: string;
	type: "cancel_pending_cold_compaction";
} | {
	id?: string;
	type: "plan_approval";
	approved: boolean;
	option?: RpcPlanApprovalOption;
	feedback?: string;
	/** Oryn: relative paths resolve against the session cwd (as in the TUI). */
	savePath?: string;
	/** Oryn: execution tier (`plan_proposal.tiers[].role`); ignored by `save`. */
	role?: string;
} | {
	id?: string;
	type: "get_vibe_mode";
} | {
	id?: string;
	type: "set_vibe_mode";
	enabled: boolean;
} | {
	id?: string;
	type: "get_goal";
} | {
	id?: string;
	type: "guided_goal";
	initial?: string;
} | {
	id?: string;
	type: "set_agents_paused";
	enabled: boolean;
} | {
	id?: string;
	type: "btw_branch";
} | {
	id?: string;
	type: "tan";
	work: string;
} | {
	id?: string;
	type: "omfg";
	complaint: string;
} | {
	id?: string;
	type: "set_goal";
	objective?: string;
	/** Token budget for the goal; `null` clears it (the TUI's `off`). */
	tokenBudget?: number | null;
	/** Lifecycle action on an existing goal; omit to set/replace by objective. */
	action?: "pause" | "resume" | "drop";
} | {
	id?: string;
	type: "get_loop_mode";
} | {
	id?: string;
	type: "set_loop_mode";
	enabled: boolean;
	/** Raw `/loop` argument string (`"10"`, `"5m keep going"`, …) parsed by the TUI's own parser. */
	args?: string;
} | {
	id?: string;
	type: "get_model_roles";
	deduplicatePools?: boolean;
} | {
	id?: string;
	type: "set_model_role";
	role: string;
	modelId: string | null;
	/** Stored as `modelId`'s `:level` suffix; must be one of the candidate's `thinkingLevels`. */
	thinkingLevel?: ConfiguredThinkingLevel;
} | {
	id?: string;
	type: "get_model_presets";
} | {
	id?: string;
	type: "apply_model_preset";
	name: string;
} | {
	id?: string;
	type: "save_model_preset";
	name: string;
} | {
	id?: string;
	type: "clear_model_preset";
} | {
	id?: string;
	type: "delete_model_preset";
	name: string;
} | {
	id?: string;
	type: "get_model_role_metadata";
} | {
	id?: string;
	type: "get_skills";
} | {
	id?: string;
	type: "get_skill_detail";
	name: string;
} | {
	id?: string;
	type: "get_hooks";
} | {
	id?: string;
	type: "get_mcp_servers";
} | {
	id?: string;
	type: "get_gui_themes";
} | {
	id?: string;
	type: "get_plugins";
} | {
	id?: string;
	type: "get_marketplaces";
} | {
	id?: string;
	type: "get_prompt_templates";
} | {
	id?: string;
	type: "get_memory_report";
} | {
	id?: string;
	type: "get_memory_overview";
	cwd?: string;
} | {
	id?: string;
	type: "get_memory_activity";
	cwd?: string;
} | {
	id?: string;
	type: "edit_memory";
	cwd?: string;
	edit: RpcMemoryEdit;
} | {
	id?: string;
	type: "update_memory";
	cwd?: string;
	minIdleMinutes?: number;
} | {
	id?: string;
	type: "get_security_dashboard";
} | {
	id?: string;
	type: "get_security_scan";
	scanId: string;
} | {
	id?: string;
	type: "get_ssh_hosts";
} | {
	id?: string;
	type: "get_omp_update";
} | {
	id?: string;
	type: "get_context_report";
} | {
	id?: string;
	type: "get_active_tools";
} | {
	id?: string;
	type: "preview_share_session";
} | {
	id?: string;
	type: "share_session";
	snapshotId?: string;
} | {
	id?: string;
	type: "get_jobs";
} | {
	id?: string;
	type: "inspect_job_output";
	jobId: string;
	streamId?: string;
} | {
	id?: string;
	type: "cancel_job";
	jobId: string;
} | {
	id?: string;
	type: "set_prewalk";
	enabled: boolean;
} | {
	id?: string;
	type: "fresh";
} | {
	id?: string;
	type: "shake_context";
	mode: "elide" | "images" | "thinking";
} | {
	id?: string;
	type: "reload_plugins";
} | {
	id?: string;
	type: "reload";
	keep?: boolean;
	tree?: boolean;
} | {
	id?: string;
	type: "set_force_tool";
	tool?: string;
	clear?: boolean;
} | {
	id?: string;
	type: "get_force_tool";
} | {
	id?: string;
	type: "set_skill_enabled";
	name: string;
	enabled: boolean;
} | {
	id?: string;
	type: "manage_skill";
	action: "create" | "update" | "delete";
	name: string;
	description?: string;
	body?: string;
} | {
	id?: string;
	type: "set_hook_enabled";
	hookId: string;
	enabled: boolean;
} | {
	id?: string;
	type: "set_plugin_enabled";
	pluginId: string;
	enabled: boolean;
	scope?: "user" | "project";
} | {
	id?: string;
	type: "mcp_action";
	name: string;
	action: "enable" | "disable" | "reconnect" | "remove";
	/** Config file for `remove` (defaults to project, mirroring `/mcp remove`). */
	scope?: "user" | "project";
} | {
	id?: string;
	type: "security_start";
	target: RpcSecurityTargetInput;
} | {
	id?: string;
	type: "security_cancel";
	operationId: string;
} | {
	id?: string;
	type: "security_validate";
	scanId: string;
	findingId: string;
} | {
	id?: string;
	type: "security_set_disposition";
	scanId: string;
	findingId: string;
	status: RpcSecurityDispositionStatus;
	rationale?: string;
} | {
	id?: string;
	type: "ssh_manage";
	action: "create" | "update" | "delete";
	scope: "user" | "project";
	name: string;
	previousName?: string;
	previousScope?: "user" | "project";
	host?: RpcSshHostInput;
} | {
	id?: string;
	type: "ssh_test";
	host: RpcSshHostInput & {
		name: string;
	};
} | {
	id?: string;
	type: "get_session_tree";
} | {
	id?: string;
	type: "get_themes";
} | {
	id?: string;
	type: "get_theme_colors";
	name: string;
} | {
	id?: string;
	type: "get_transcript";
} | {
	id?: string;
	type: "transcribe_audio";
	audioBase64: string;
	mimeType: string;
} | {
	id?: string;
	type: "synthesize_speech";
	text: string;
} | {
	id?: string;
	type: "retry";
} | {
	id?: string;
	type: "clear_context";
} | {
	id?: string;
	type: "abort_subagent";
	agentId: string;
} | {
	id?: string;
	type: "revive_subagent";
	agentId: string;
} | {
	id?: string;
	type: "get_agent_definitions";
} | {
	id?: string;
	type: "write_local_paste";
	content: string;
} | {
	id?: string;
	type: "list_foreign_sessions";
	source: "claude" | "codex";
} | {
	id?: string;
	type: "import_foreign_session";
	source: "claude" | "codex";
	foreignId: string;
} | {
	id?: string;
	type: "fork_from";
	entryId: string;
} | {
	id?: string;
	type: "switch_leaf";
	entryId: string;
	summarize?: boolean;
	customInstructions?: string;
} | {
	id?: string;
	type: "resume_after_ask_reanswer";
} | {
	id?: string;
	type: "get_command_arg_completions";
	command: string;
	prefix: string;
} | {
	id?: string;
	type: "mcp_add";
	name: string;
	config: RpcMcpServerInput;
	scope?: "user" | "project";
} | {
	id?: string;
	type: "mcp_update";
	name: string;
	config: RpcMcpServerInput;
	scope?: "user" | "project";
	/** Optional new server name for atomic add-first rename. */
	targetName?: string;
} | {
	id?: string;
	type: "mcp_test";
	name?: string;
	config?: RpcMcpServerInput;
} | {
	id?: string;
	type: "mcp_reauth";
	name: string;
} | {
	id?: string;
	type: "mcp_reauth_cancel";
	name: string;
} | {
	id?: string;
	type: "marketplace_action";
	action: "add" | "remove" | "update" | "install" | "uninstall" | "upgrade" | "list_available";
	marketplace?: string;
	plugin?: string;
	source?: string;
	/** Install/uninstall/upgrade scope (defaults to "user"). */
	scope?: "user" | "project";
} | {
	id?: string;
	type: "debug";
	params: DebugParams;
} | {
	id?: string;
	type: "collab_start";
	relayUrl?: string;
	view?: boolean;
} | {
	id?: string;
	type: "collab_join";
	link: string;
} | {
	id?: string;
	type: "collab_leave";
} | {
	id?: string;
	type: "get_collab_state";
} | {
	id?: string;
	type: "get_plugin_detail";
	pluginId: string;
	scope?: "user" | "project";
} | {
	id?: string;
	type: "set_plugin_features";
	pluginId: string;
	features: string[];
	scope?: "user" | "project";
} | {
	id?: string;
	type: "set_plugin_setting";
	pluginId: string;
	key: string;
	value: unknown;
	scope?: "user" | "project";
} | {
	id?: string;
	type: "delete_plugin_setting";
	pluginId: string;
	key: string;
	scope?: "user" | "project";
} | {
	id?: string;
	type: "get_directories";
} | {
	id?: string;
	type: "add_directory";
	path: string;
} | {
	id?: string;
	type: "remove_directory";
	path: string;
} | {
	id?: string;
	type: "move_session";
	path: string;
} | {
	id?: string;
	type: "get_git_status";
} | {
	id?: string;
	type: "get_git_changes";
} | {
	id?: string;
	type: "get_git_diff";
	path: string;
} | {
	id?: string;
	type: "worktree_create";
	name: string;
	baseCwd?: string;
	baseRef?: "HEAD" | "default";
} | {
	id?: string;
	type: "worktree_remove";
	path: string;
	force?: boolean;
} | {
	id?: string;
	type: "pr_repo";
} | {
	id?: string;
	type: "pr_list";
	state?: "open" | "closed" | "merged" | "all";
	limit?: number;
} | {
	id?: string;
	type: "pr_get";
	number: number;
} | {
	id?: string;
	type: "pr_diff";
	number: number;
	path: string;
} | {
	id?: string;
	type: "pr_draft";
	base?: string;
	head?: string;
} | {
	id?: string;
	type: "pr_create";
	title: string;
	body: string;
	base?: string;
	head?: string;
	draft?: boolean;
} | {
	id?: string;
	type: "pr_checkout";
	number: number;
} | {
	id?: string;
	type: "predict_word";
	text: string;
	cursor: number;
} | {
	id?: string;
	type: "predict_word_feedback";
	text: string;
	cursor: number;
	suggestion: string;
	accepted: boolean;
} | {
	id?: string;
	type: "btw";
	question: string;
	recordId?: string;
	inject?: boolean;
	images?: ImageContent[];
} | {
	id?: string;
	type: "btw_aside";
	question: string;
	images?: ImageContent[];
} | {
	id?: string;
	type: "btw_cancel";
	recordId?: string;
} | {
	id?: string;
	type: "btw_inject";
	recordId: string;
} | {
	id?: string;
	type: "btw_steer";
	recordId: string;
} | {
	id?: string;
	type: "get_btw_history";
} | {
	id?: string;
	type: "composer_prediction_request";
} | {
	id?: string;
	type: "composer_prediction_feedback";
	action: RpcComposerPredictionFeedback;
	rank?: number;
} | {
	id?: string;
	type: "abort_compaction";
} | {
	id?: string;
	type: "get_scheduled_prompts";
} | {
	id?: string;
	type: "schedule_prompt";
	text: string;
	when?: string;
	dueAt?: number;
} | {
	id?: string;
	type: "cancel_scheduled_prompt";
	promptId?: number;
	all?: boolean;
} | OrynRpcCommand | OrynPreciseRpcCommand | OrynUiParityRpcCommand | OrynToolExecRpcCommand | OrynSecretsRpcCommand;
export interface RpcSessionState {
	collab?: RpcCollabState;
	model?: Model;
	thinkingLevel: ThinkingLevel | undefined;
	/** Configured selector: `auto` while auto mode is active, else the effective level. Drives pickers (Codex-style) rather than cyclers. */
	thinkingConfigured?: ConfiguredThinkingLevel;
	/** Levels the active model actually supports (empty = model does not reason); pickers must not offer unsupported values. */
	availableThinkingLevels?: ThinkingLevel[];
	/** The user's thinking selector: `auto` while auto mode picks the effort. */
	configuredThinkingLevel?: ConfiguredThinkingLevel;
	/** Selectors the active model accepts: `off`, `auto`, then its efforts. */
	thinkingLevels?: ConfiguredThinkingLevel[];
	isStreaming: boolean;
	isCompacting: boolean;
	/** Manual compaction that prepares without blocking the current turn. */
	isBackgroundCompacting?: boolean;
	steeringMode: "all" | "one-at-a-time";
	followUpMode: "all" | "one-at-a-time";
	interruptMode: "immediate" | "wait";
	/** Where messages sent while the agent works go: `steer` interrupts main; `aside` answers in a run-scoped side conversation. */
	steeringTarget?: "steer" | "aside";
	/** Texts that, submitted alone, are the continue shortcut (`resume`) rather than a prompt. */
	continueShortcuts: string[];
	sessionFile?: string;
	cwd: string;
	sessionId: string;
	sessionName?: string;
	autoCompactionEnabled: boolean;
	autoRetryEnabled: boolean;
	fastModeEnabled: boolean;
	fastModeActive: boolean;
	/** 当前模型能开启 `/fast ultra`（OpenAI `ultrafast` 档位）。 */
	ultrafastSupported: boolean;
	/** `/fast ultra` 对当前模型已开启。 */
	ultrafastEnabled: boolean;
	/** Fast mode runs at the model's Ultrafast tier; absent from hosts that predate it. */
	fastModeUltrafast?: boolean;
	/** Plan mode is on; `/plan on` and `/plan off` switch it. */
	planModeEnabled: boolean;
	/** Turning Fast on for the active model changes its requests, otherwise `set_fast_mode` refuses to enable it. An Anthropic-compatible host supports it when its resolved compat marks it first-party (`firstPartyProvider`); a model whose compat forces Fast (`fastMode`) reports no support. Turning Fast off does not depend on it: `fastModeEnabled` can stay true on a model without support. */
	fastModeSupported?: boolean;
	/** Larger context windows are on (`/extended-context`). */
	extendedContextEnabled: boolean;
	/** Computer use is loaded in this session (`/computer`). */
	computerActive: boolean;
	/** `dictation_start` can start: speech-to-text is on (`stt.enabled`) and, in offline mode, a `modelRoles.dictation` model matches the session provider. */
	dictationAvailable: boolean;
	/** `/slow` applies to the active model (flex tier on OpenAI/Google, low priority on Claude subscriptions). */
	slowModeSupported: boolean;
	/** `/slow` is on for the active model; always `false` when `slowModeSupported` is `false`. */
	slowModeEnabled: boolean;
	/**
	 * Where the active model's `/slow` lives: `global` (persisted config shared by every
	 * session, e.g. Claude low priority) or `session` (this session's flex tier). Absent when unsupported.
	 */
	slowModeScope?: "session" | "global";
	/** Usage-limit stage of the active model's account; absent outside wrap-up and low priority. */
	usageLimit?: UsageLimitState;
	/** Model this session left during a usage/rate-limit fallback and intends to return to when quota recovers. */
	preferredModel?: PreferredModel | null;
	/** Effective sampling values and session-scoped overrides (`/sampling`). */
	sampling?: RpcSamplingState;
	/** The advisor setting is on for this session, even when no advisor model resolved. */
	advisorEnabled: boolean;
	/** Every configured advisor, including ones without a live runtime; empty while `advisorEnabled` is false. An entry with `model` has a live runtime attached (it can still report `error` or `quota_exhausted`); without `model` it cannot review. */
	advisors: Array<Pick<AdvisorStatusOverviewEntry, "name" | "status" | "model">>;
	tokensPerSecond: number | null;
	messageCount: number;
	queuedMessageCount: number;
	/** Background jobs, their deliveries, child agents or queued peer messages can still wake the session. */
	hasPendingAsyncWork: boolean;
	/** Same predicate as `session_settled`: idle with nothing queued or pending. */
	isSettled: boolean;
	/** Oryn (rpc-ui): when idle compaction is due and whether it is running; absent when idle maintenance is not enabled. */
	idleMaintenance?: IdleMaintenancePlan;
	/** Displayable queue-chip text for pending user-authored messages, mirroring
	 *  `AgentSession.getQueuedMessages()`. Render the queue from this snapshot
	 *  (and the `queue_update` event) instead of tracking chips independently.
	 *  Input the agent already took leads its list until the transcript records
	 *  it; `liveSteered` counts the leading `steering` entries among it (live
	 *  steering inside the streaming response, or steering on its way into the
	 *  next request), which `remove_queued_message` cannot reach. */
	queuedMessages: {
		steering: string[];
		followUp: string[];
		liveSteered: number;
	};
	todoPhases: TodoPhase[];
	/** For session dump / export (plain-text parity with /dump). */
	systemPrompt?: string[];
	dumpTools?: Array<{
		name: string;
		description: string;
		parameters: unknown;
		examples?: readonly ToolExample[];
	}>;
	/** Current context window usage. */
	contextUsage?: ContextUsage;
	/** Number of compactions performed along the active branch. */
	compactionCount?: number;
	/** Pending session-scoped scheduled prompts (`/schedule`), soonest first. */
	scheduledPrompts?: readonly ScheduledPrompt[];
	/** Oryn：支持精准模式的内核即使关闭也返回 false，旧版没有该字段。 */
	preciseModeEnabled?: boolean;
	/** Oryn：当前回合的标识，没有回合为 null；旧版没有该字段，也不核对中止命令的 `orynTurn`（见 oryn-turn.ts）。 */
	orynTurn?: string | null;
	/** Oryn：没有回合在跑、但已经排好的自动续跑（目标或循环的下一轮）；中止命令带它的 `id` 会取消它。 */
	orynNext?: OrynNextTurn;
	/** Deferred cold-resume or model-switch compaction queued for the next user turn, if any. */
	pendingColdCompaction?: PendingColdCompaction | null;
	/** Active session model preset status, if this session is bound to a preset. */
	activeModelPreset?: RpcActiveModelPreset | null;
	/** Configured default preset name for new sessions (`modelPreset`), if set. */
	defaultModelPreset?: string | null;
	/** Whether a prewalk model switch is armed and waiting for the first edit/write. */
	prewalkArmed?: boolean;
	/** Process-global agent pause state. */
	agentsPaused: boolean;
	agentsPausedAt?: number;
	/** Session kind. Absent = "agent" (tools enabled); "chat" = tool-free conversation. Immutable per session. */
	kind?: "chat";
	/** Current goal-mode state; `null` when the session has no goal. */
	goal: GoalModeState | null;
	/** Current loop-mode state; `null` when loop mode is off. */
	loop: RpcLoopState | null;
}
/** Authoritative selector/effective pair returned after set_thinking_level. */
export interface RpcThinkingLevelState {
	thinkingLevel: ThinkingLevel | undefined;
	thinkingConfigured: ConfiguredThinkingLevel | undefined;
}
export interface RpcAvailableSlashCommand {
	name: string;
	aliases?: string[];
	description?: string;
	input?: {
		hint?: string;
	};
	subcommands?: Array<{
		name: string;
		description?: string;
		usage?: string;
	}>;
	source: AvailableSlashCommandSource;
	/** Whether the command consumes text after its name (drives post-space completion). */
	allowArgs?: boolean;
	/** Whether dynamic candidates exist (get_command_arg_completions); static-only commands never need the round trip. */
	hasDynamicArgCompletion?: boolean;
	/** False for builtins that only the TUI can run; sent as text over RPC they reach the model as a plain prompt. */
	textModeExecutable?: boolean;
}
/** Result of switch_leaf (session.navigateTree passthrough + the leaf after the move). */
export interface RpcSwitchLeafResult {
	cancelled: boolean;
	aborted?: boolean;
	/** Set when the target is an `ask` toolResult and the caller must re-open the ask picker first (issue #5642). */
	reopenAsk?: {
		toolCallId: string;
		html: string;
	};
	/** Draft text/images of the target user message — restore into the composer. */
	editorText?: string;
	editorImages?: ImageContent[];
	/** The active leaf after navigation (undefined when cancelled/aborted). */
	activeLeafId?: string;
	/** The caller must rebuild its transcript, then send resume_after_ask_reanswer. */
	askReanswerCommitted?: boolean;
}
export interface RpcCollabParticipant {
	name: string;
	role: "host" | "guest";
	readOnly?: boolean;
}
/** Current live-collaboration attachment. Secret write links never enter logs. */
export interface RpcCollabState {
	role: "host" | "guest" | null;
	readOnly: boolean;
	link?: string;
	viewLink?: string;
	webLink?: string;
	webViewLink?: string;
	participants: RpcCollabParticipant[];
}
/** Lightweight metadata of one Claude/Codex session offered for import. */
export interface RpcForeignSessionInfo {
	id: string;
	path: string;
	cwd: string;
	title?: string;
	created: string;
	modified: string;
	messageCount?: number;
	firstMessage?: string;
}
export interface RpcAvailableCommandsUpdateFrame {
	type: "available_commands_update";
	commands: RpcAvailableSlashCommand[];
}
/** How a prompt's work ended, as reported by its {@link RpcPromptResultFrame}. */
export type RpcPromptStatus = "completed" | "aborted" | "error";
/**
 * Failure detail for a `prompt_result` with `status: "error"`. `message` is the
 * provider's error text without OMP-local diagnostics (e.g. request dump paths).
 */
export interface RpcPromptError {
	message: string;
	provider?: string;
	model?: string;
	/** HTTP status reported by the provider, when the failure came from a request. */
	httpStatus?: number;
	/** The failure is classified transient: resubmitting later may succeed. OMP's own retries are already exhausted. */
	retryable: boolean;
	/** `cost_cap`: the session reached `session.maxCost` (`--max-cost`) and omp did not send the next request. */
	code?: "cost_cap";
}
/**
 * Terminal frame emitted exactly once per accepted `prompt`/`abort_and_prompt`,
 * after all work the prompt caused has settled. Correlate on `id`.
 */
export interface RpcPromptResultFrame {
	type: "prompt_result";
	id?: string;
	/** False when the prompt completed locally (slash command) or failed before reaching the agent. */
	agentInvoked: boolean;
	status: RpcPromptStatus;
	error?: RpcPromptError;
	/**
	 * The agent yielded and nothing will wake the session again: no run is live and no
	 * queued message or background job (async bash/task/eval) will inject a follow-up.
	 * When false, a {@link RpcSessionSettledFrame} follows once that work is done.
	 */
	sessionSettled: boolean;
}
/**
 * Emitted when the session goes quiet after agent activity: the last run yielded
 * and no background work remains that could inject messages and wake it again.
 * Distinct from a terminal `agent_end`, which only means one run yielded.
 */
export interface RpcSessionSettledFrame {
	type: "session_settled";
	/** Oryn (rpc-ui): the idle-compaction plan as of this settle report; absent when idle maintenance is not enabled. */
	idleMaintenance?: IdleMaintenancePlan;
}
/** Live session phase change. */
export interface RpcLivePhaseFrame {
	type: "live_phase";
	phase: LivePhase;
}
/** Microphone/speaker RMS in [0, 1], at most one frame per 100 ms carrying the latest values. */
export interface RpcLiveLevelsFrame {
	type: "live_levels";
	input: number;
	output: number;
}
/** Incremental (`final: false`) or final transcript of one realtime turn; coalesce on `role` + `turn`. */
export interface RpcLiveTranscriptFrame {
	type: "live_transcript";
	role: "user" | "assistant";
	turn: number;
	text: string;
	final: boolean;
}
/** Emitted exactly once per live session when it has ended; `error` carries the failure cause. */
export interface RpcLiveEndFrame {
	type: "live_end";
	error?: string;
}
export type RpcLiveFrame = RpcLivePhaseFrame | RpcLiveLevelsFrame | RpcLiveTranscriptFrame | RpcLiveEndFrame;
/**
 * `preparing`: loading (or downloading) the model, microphone audio is not yet consumed;
 * `recording`: `host_dictation_audio` is transcribed live; `transcribing`: finishing after stop.
 */
export type RpcHostDictationState = "preparing" | "recording" | "transcribing" | "idle";
export interface RpcHostDictationStateFrame {
	type: "host_dictation_state";
	state: RpcHostDictationState;
}
/**
 * Edits to the host's text box. `volatile` replaces the in-progress words (not yet final);
 * `commit` inserts final text at the dictation point and clears the volatile words; `clear` drops
 * them; `trim` deletes `count` characters before the dictation point (a spoken submit command);
 * `submit` sends the message, per the `stt.submitTrigger` setting.
 */
export type RpcHostDictationTextFrame = {
	type: "host_dictation_text";
	op: "volatile";
	text: string;
} | {
	type: "host_dictation_text";
	op: "commit";
	text: string;
} | {
	type: "host_dictation_text";
	op: "clear";
} | {
	type: "host_dictation_text";
	op: "trim";
	count: number;
} | {
	type: "host_dictation_text";
	op: "submit";
};
/** A warning (the capture failed or cannot start) or a status line (e.g. "No speech detected."). */
export interface RpcHostDictationNoticeFrame {
	type: "host_dictation_notice";
	level: "warning" | "status";
	message: string;
}
/** Download progress of the dictation model while preparing, as an integer percent. */
export interface RpcHostDictationDownloadFrame {
	type: "host_dictation_download";
	label: string;
	percent: number;
}
export type RpcHostDictationFrame = RpcHostDictationStateFrame | RpcHostDictationTextFrame | RpcHostDictationNoticeFrame | RpcHostDictationDownloadFrame;
/** One host-rendered terminal. */
/** `get_advisor_status`: the roster behind the TUI's advisor eye badge, plus advisor spend. */
export interface RpcAdvisorStatus {
	/** `advisor.enabled` is on; `advisors` lists the configured roster either way. */
	configured: boolean;
	advisors: Array<{
		name: string;
		status: "running" | "paused" | "quota_exhausted" | "error" | "no_model";
		/** Every comment on the yielded primary turn is in; none arrive until the next turn. */
		yielded: boolean;
	}>;
	/** Cumulative advisor cost recorded for this session, in USD. */
	cost: number;
	usingSubscription: boolean;
}
/** A saved-reset option bound to one stored credential; pass back unchanged to `redeem_reset_credit`. */
export interface RpcResetCreditTarget {
	provider: string;
	credentialId: number;
	creditId?: string;
	accountId?: string;
	email?: string;
	orgId?: string;
}
/** One provider account row of `list_reset_credits`, active account first. */
export interface RpcResetCreditAccount {
	label: string;
	provider: string;
	providerLabel: string;
	/** Banked resets, including grants that cannot be spent right now. */
	availableCount: number;
	/** Resets the provider currently permits this account to spend. */
	redeemableCount: number;
	target: RpcResetCreditTarget;
	active: boolean;
	error?: string;
	unavailableReason?: string;
	expiresAt?: string;
	/** Human-readable detail line for a single-credit selector row (multi-grant accounts). */
	creditLine?: string;
	/** Per-credit detail lines for a single-row account. */
	creditLines?: string[];
}
/** `redeem_reset_credit`: whether a reset was applied, plus the TUI's human-facing summary. */
export interface RpcResetCreditRedeemResult {
	ok: boolean;
	code: string;
	message: string;
}
/** omp subcommands `terminal_run_cli` may launch: each renders its own full-screen terminal UI. */
export type RpcTerminalCliSubcommand = "git" | "cleanse";
/** TUI-only screens `tui_open` hosts in a terminal view. */
export type RpcTuiSurface = "advisor_config";
export interface RpcTerminalInfo {
	terminalId: string;
	/**
	 * `shell`: a login shell the host opened; `command`: a `pty: true` bash tool
	 * call the agent waits on; `background`: a long-lived command the agent
	 * started with the `terminal` tool (a dev server, a watcher); `session`: a
	 * shell the agent drives command by command with the `terminal` tool, on
	 * this machine or over SSH.
	 */
	kind: "shell" | "command" | "background" | "session";
	/** Shell name, the command's first line, or a session's label. */
	title: string;
	cwd: string;
	running: boolean;
	/** Exit code once the process ended (absent when it was killed by a signal). */
	exitCode?: number;
	pid?: number;
	cols: number;
	rows: number;
	/** SSH destination of a remote session. */
	host?: string;
	/**
	 * A session's state: `starting` until its shell is ready, `idle` at the
	 * prompt, `busy` running the agent's command, `input` waiting for the user
	 * to answer a password, passphrase, or host-key question.
	 */
	state?: "starting" | "idle" | "busy" | "input";
	/** The session's shell runs as root. */
	root?: boolean;
}
/** A terminal exists; `reveal` asks the host to show it (an agent command waits for the user). */
export interface RpcTerminalOpenedFrame {
	type: "terminal_opened";
	terminal: RpcTerminalInfo;
	reveal?: boolean;
}
/** Raw PTY output; `seq` counts characters sent for this terminal through the end of `data`. */
export interface RpcTerminalOutputFrame {
	type: "terminal_output";
	terminalId: string;
	data: string;
	seq: number;
}
/** The terminal's process ended; the terminal stays until closed. */
export interface RpcTerminalExitFrame {
	type: "terminal_exit";
	terminalId: string;
	exitCode?: number;
	cancelled: boolean;
	timedOut: boolean;
}
/** The terminal is gone. */
export interface RpcTerminalClosedFrame {
	type: "terminal_closed";
	terminalId: string;
}
export type RpcTerminalFrame = RpcTerminalOpenedFrame | RpcTerminalOutputFrame | RpcTerminalExitFrame | RpcTerminalClosedFrame;
/** `terminal_snapshot` result: recent output through `seq`; later frames have a larger `seq`. */
export interface RpcTerminalSnapshot {
	terminal: RpcTerminalInfo;
	data: string;
	seq: number;
}
/** Draft-only dictation frames bypass the session event filter. */
export interface RpcDictationStateFrame {
	type: "dictation_state";
	captureId: string;
	state: "starting" | "recording" | "transcribing";
}
/** Full accumulated preview, replacing the previous preview for this capture. */
export interface RpcDictationTranscriptFrame {
	type: "dictation_transcript";
	captureId: string;
	text: string;
}
/** Exactly one terminal frame per capture, including any failure. */
export interface RpcDictationEndFrame {
	type: "dictation_end";
	captureId: string;
	text: string;
	error?: string;
}
/** Microphone loudness (RMS, 0–1) while recording, at most every 100 ms; never sent after recording ends. */
export interface RpcDictationLevelsFrame {
	type: "dictation_levels";
	captureId: string;
	level: number;
}
export type RpcDictationFrame = RpcDictationStateFrame | RpcDictationTranscriptFrame | RpcDictationLevelsFrame | RpcDictationEndFrame;
/** `open_session` result: `resumed` is false when a fresh session was started in the directory. */
export interface RpcOpenSessionResult {
	cancelled: boolean;
	resumed: boolean;
	sessionId: string;
	sessionFile?: string;
}
/** `navigate_tree` result. */
export interface RpcNavigateTreeResult {
	cancelled: boolean;
	/** Only ever `true`: `abort_branch_summary` stopped the summary; nothing moved. */
	aborted?: boolean;
	/** The target was a user message: its text, for the editor (the leaf moved to its parent). */
	editorText?: string;
}
/** `remove_queued_message` result. */
export interface RpcRemoveQueuedMessageResult {
	removed: boolean;
	/** The removed message's images, so the client can restore them with its text. */
	images?: ImageContent[];
	/** The removed message's audio attachments, so the client can restore them with its text. */
	audios?: AudioContent[];
	/** Set when the images exceeded the transport limit and were omitted; the removal still happened. */
	imagesDropped?: true;
	/** Set when the audio attachments exceeded the transport limit and were omitted; the removal still happened. */
	audiosDropped?: true;
}
/** `abort_and_restore_queue` result: the user-authored queued input withdrawn before the abort, oldest first. */
export interface RpcAbortAndRestoreQueueResult {
	steering: RestoredQueuedMessage[];
	followUp: RestoredQueuedMessage[];
	/** Set when the full result exceeded the transport limit and every entry's `images` was omitted. */
	imagesDropped?: true;
	/** Set when the full result exceeded the transport limit and every entry's `audios` was omitted. */
	audiosDropped?: true;
	/** Set when even the text-only result exceeded the limit: only an oldest-first prefix is listed. */
	truncated?: true;
}
export interface RpcReadyFrame {
	type: "ready";
	protocolVersion: 1;
	supportedProtocolVersions: [
		1,
		2
	];
	maxFrameBytes: number;
	maxReassembledFrameBytes: number;
	/** `bash` accepts `excludeFromContext`; older runtimes omit this capability. Require exactly `true`. */
	supportsBashExcludeFromContext?: boolean;
}
export interface RpcChunkFrame {
	type: "rpc_chunk";
	chunkId: string;
	index: number;
	count: number;
	byteLength: number;
	data: string;
}
export interface RpcHandoffResult {
	savedPath?: string;
}
/**
 * Languages accepted by the `eval` command. Only `"python"` is wired to the
 * interactive user-eval path today (`AgentSession.executePython`, the same
 * machinery the TUI `$`/`$$` composer modes use); the other eval backends
 * remain agent-tool-only and the command rejects them with an error response.
 */
export type RpcEvalLanguage = "python" | "js" | "ruby" | "julia";
/**
 * Result of an `eval` command: the execution outcome plus a request echo so
 * the host can render an execution bubble without retaining the request.
 * Operational failures (kernel unavailable, disposal in progress) arrive as
 * `success: false` error responses instead — a non-zero `exitCode` here is a
 * user-code failure, not a transport/handler failure.
 */
export interface RpcEvalResult {
	language: RpcEvalLanguage;
	code: string;
	/** Combined stdout + stderr (sanitized, possibly truncated). */
	output: string;
	/** Kernel exit code (0 ok, 1 error); omitted when the run was cancelled. */
	exitCode?: number;
	/** Whether the execution was cancelled (abort_eval / session dispose). */
	cancelled: boolean;
	/** Whether the output was truncated. */
	truncated: boolean;
	/** Echo of the request's `excluded` flag (the `$$` exclude-from-context form). */
	excluded: boolean;
}
/**
 * Result of a `dequeue` command. Messages retain their original delivery lane
 * and are ordered by enqueue time across both queues (oldest first).
 */
export interface RpcDequeueResult {
	messages: RestoredQueuedMessageWithDelivery[];
}
/**
 * One user-restorable queued message surfaced by `get_queue`. `id` is the
 * stable per-entry queue id assigned at enqueue time (lane-prefixed counter
 * like `s1`/`f1`), valid for queue operations until the entry is consumed or
 * removed. Only user-authored, displayable entries appear here; `editable`
 * distinguishes plain user prompts from structured command payloads.
 */
export interface RpcQueuedMessage {
	id: string;
	text: string;
	richText?: RichText;
	images?: ImageContent[];
	editable: boolean;
	timestamp: number;
}
/** Result of a `get_queue` command: both lanes in visible execution order. */
export interface RpcGetQueueResult {
	steering: RpcQueuedMessage[];
	followUp: RpcQueuedMessage[];
}
/** Result of a `queue_edit` command. Unknown/read-only ids produce an error response. */
export interface RpcQueueEditResult {
	updated: true;
}
/** Oryn: result of `get_subagent_queue`. `orynMessageId` is the one its `steer_subagent` carried. */
export interface RpcSubagentQueueResult {
	steering: (RpcQueuedMessage & {
		orynMessageId?: string;
	})[];
	followUp: (RpcQueuedMessage & {
		orynMessageId?: string;
	})[];
}
/**
 * Oryn: result of `subagent_queue_remove`. `removed`: the model will not read it, and repeating the call says so again.
 * `instance` is the session it was queued in, `currentInstance` the one running under that id now (null: none). `text` and
 * `images` come only while the two are the same, and are dropped 10 minutes after the withdrawal. `taken`: it already went, or is going, to the model; nothing changed.
 * `unknown`: no message by that id, or the session that accepted it has ended.
 */
export type RpcSubagentQueueRemoveResult = {
	status: "removed";
	instance: string;
	currentInstance: string | null;
	text?: string;
	images?: ImageContent[];
} | {
	status: "taken" | "unknown";
};
/** Result of a `queue_remove` command. Unknown ids produce an error response instead. */
export interface RpcQueueRemoveResult {
	removed: true;
}
/** Result of a `queue_move` command: the entry's lane and final visible index. */
export interface RpcQueueMoveResult {
	lane: "steering" | "followUp";
	index: number;
}
/** Result of a `queue_clear` command: count of user-restorable messages removed. */
export interface RpcQueueClearResult {
	removed: number;
}
/** A single normalized usage limit bucket for one provider window/quota. */
export interface RpcUsageLimit {
	id: string;
	label: string;
	/** Used fraction 0..1 (>1 = overage); undefined when the provider omits it. */
	usedFraction?: number;
	used?: number;
	limit?: number;
	/** Remaining balance in `unit`; negative values represent overdrawn debt (e.g. USD debt). */
	remaining?: number;
	unit?: string;
	remainingFraction?: number;
	windowLabel?: string;
	resetsAt?: number;
	status?: string;
	/** Informational per-model share breakdown of a pooled quota (e.g. Google AI Ultra). */
	modelUsages?: UsageModelShare[];
	notes?: string[];
}
/** Aggregated usage report for one provider/account. */
export interface RpcUsageReport {
	provider: string;
	fetchedAt: number;
	limits: RpcUsageLimit[];
	notes?: string[];
	/** Account identity (email/org) when the provider reports it. */
	account?: string;
	/** Saved rate-limit resets available to redeem, when reported. */
	resetCreditsAvailable?: number;
	/** Provider-reported plan metadata (e.g. Stencil `omp pass` / `Max` subscription tier). */
	metadata?: {
		subscriptionPlan?: string;
	};
}
/** Local session token/cost tallies (fallback when no provider usage API). */
export interface RpcUsageSessionStats {
	input: number;
	output: number;
	cacheRead: number;
	cacheWrite: number;
	totalTokens: number;
	orchestrationTokens: number;
	premiumRequests: number;
	cost: number;
}
export interface RpcUsageResult {
	/** Provider-reported quota reports; empty when the provider has no usage API. */
	reports: RpcUsageReport[];
	session: RpcUsageSessionStats;
}
/** One setting entry from the unified schema, projected for the GUI. */
export interface RpcSettingEntry {
	provenance?: RpcSettingProvenance;
	path: string;
	type: "boolean" | "string" | "number" | "enum" | "array" | "record";
	value: unknown;
	default: unknown;
	label?: string;
	description?: string;
	tab?: string;
	group?: string;
	/** Enum choices (for `enum` type) or submenu options. */
	options?: Array<{
		value: string;
		label: string;
		description?: string;
	}>;
	/** True when the value is a credential and must be masked in the UI. */
	secret?: boolean;
	/** True when the setting has no UI metadata (config-file only). */
	advanced?: boolean;
	/**
	 * Visibility gate name from the schema ui metadata (e.g. "advisorEnabled").
	 * Clients that can resolve the gate hide the entry while it evaluates false;
	 * unknown gates stay visible.
	 */
	condition?: string;
	/** True when array order is meaningful and editors should support reordering. */
	ordered?: boolean;
	/**
	 * True when the setting only affects TUI chrome. Non-TUI clients should
	 * hide it or clearly identify that it has no effect there.
	 */
	tuiOnly?: boolean;
	/**
	 * True when the value is cached at session/agent construction: edits take
	 * effect only after a sidecar/session restart, in every client.
	 */
	restartRequired?: boolean;
}
export interface RpcSettingsSchemaResult {
	entries: RpcSettingEntry[];
	tabs: Array<{
		id: string;
		label: string;
		groups: string[];
	}>;
}
/** A configured model provider and its auth/config state. */
export interface RpcProviderInfo {
	id: string;
	name: string;
	/** True when a credential (OAuth or API key) is present. */
	authenticated: boolean;
	/** Auth kind when authenticated. */
	authKind?: "oauth" | "apikey" | "env";
	/** Account identity (email/org) for OAuth providers. */
	account?: string;
	/** True when the provider has a registered interactive credential flow. */
	loginAvailable: boolean;
	/** True when `set_api_key` can sign the provider in: it also reads an API key from the environment. */
	apiKeyLogin?: boolean;
	/** True when the provider is disabled in settings. */
	disabled: boolean;
	/** Base URL override, when configured. */
	baseUrl?: string;
	/** Provider-declared concurrent request ceiling (auth policy `max-in-flight`), if bounded. */
	planMaxInFlight?: number;
	/** Brand logo id from catalog auth policy, when distinct from or matching provider id. */
	logo?: string;
	/** Optional vendor login grouping metadata for login pickers. */
	loginGroup?: {
		title: string;
		label: string;
		order: number;
	};
	/** Credential storage key when shared across login variants. */
	storeCredentialsAs?: string;
	/** Number of models currently available from this provider. */
	modelCount: number;
}
/** A model an endpoint offers, as `discover_provider_models` reports it. */
export interface RpcDiscoveredModel {
	id: string;
	name: string;
	reasoning: boolean;
	/** Accepted input modalities, e.g. `text`, `image`. */
	input: string[];
	/** Null when the server does not report a limit. */
	contextWindow: number | null;
	/** Null when the server does not report a limit. */
	maxTokens: number | null;
}
export interface RpcProvidersResult {
	providers: RpcProviderInfo[];
	models: Model[];
	discoveryStates: ProviderDiscoveryState[];
	refreshPending: boolean;
	generation: number;
}
export interface RpcAvailableModelsResult {
	models: Model[];
	discoveryStates: ProviderDiscoveryState[];
	refreshPending: boolean;
	generation: number;
}
/** Emitted after a bounded model-listing response when discovery finishes later. */
export interface RpcModelCatalogUpdateFrame extends RpcAvailableModelsResult {
	type: "model_catalog_update";
	providers: RpcProviderInfo[];
}
export interface RpcPlanModeState {
	enabled: boolean;
	planFilePath?: string;
}
/**
 * Execution option for an approved plan. Mirrors the TUI plan-review choices:
 * `"execute"` starts a fresh session (context cleared), `"compact"` distills
 * the planning transcript first, `"keep_context"` executes on the intact
 * transcript, and `"save"` writes the plan to a host-selected path without
 * starting execution. The TUI's refine choice maps to
 * `plan_approval { approved: false, feedback }` instead of an option here.
 */
export type RpcPlanApprovalOption = "execute" | "compact" | "keep_context" | "save";
export interface RpcPlanApprovalResult {
	approved: boolean;
	/** True when the execution/refinement turn was dispatched to the agent. */
	dispatched: boolean;
	/** Present when nothing was dispatched (plain reject, compaction failure). */
	reason?: string;
	/** Host-selected destination after a successful save-only approval. */
	savedPath?: string;
	/** Whether save-only approval also completed the requested fresh-session transition. */
	freshSessionStarted?: boolean;
}
/**
 * Emitted when the agent submits a plan for approval (a `propose` call while
 * plan mode is active, direct or dispatched through `bash`). The host answers
 * with a `plan_approval` command. `options` lists the approval choices;
 * `"refine"` is answered with `approved: false` plus `feedback`, not `option`.
 */
export interface RpcPlanProposalFrame {
	type: "plan_proposal";
	planFilePath: string;
	title: string;
	suggestedFileName: string;
	planContent: string;
	options: string[];
	/** Oryn: execution tiers (the TUI's "continue with" slider); omitted when fewer than two. */
	tiers?: RpcPlanExecutionTier[];
	/** Oryn: the tier a host should preselect (`default` when present). */
	defaultTier?: string;
}
export interface RpcVibeModeState {
	enabled: boolean;
	/** Worker sessions killed by a disable transition (omit semantics: only set on set_vibe_mode). */
	killedWorkers?: number;
}
/** Current goal-mode state projected for the wire; absent fields mean "no goal". */
export interface RpcGoalState {
	enabled: boolean;
	status?: GoalStatus;
	objective?: string;
	tokenBudget?: number;
	tokensUsed?: number;
	timeUsedSeconds?: number;
	/** GoalModeState.mode: "active" while running, "exiting" on the completion transition. */
	mode?: "active" | "exiting";
}
export type RpcLoopModeRunState = "off" | "waiting" | "running" | "paused";
export interface RpcLoopModeState {
	enabled: boolean;
	/**
	 * "waiting": enabled, next host prompt becomes the loop prompt. "running": a
	 * loop prompt is captured and re-submits after each yield. "paused": an abort
	 * dropped the current prompt (TUI pauseLoop); the next host prompt re-arms.
	 */
	state: RpcLoopModeRunState;
	prompt?: string;
	limit?: LoopLimitRuntime;
	condition?: LoopConditionConfig;
}
/** Emitted on every loop-mode transition, including auto-disable on limit exhaustion. */
export interface RpcLoopModeUpdateFrame {
	type: "loop_mode_update";
	state: RpcLoopModeState;
}
export interface RpcModelRoleCandidate {
	provider: string;
	id: string;
	name: string;
	kind: ModelKind;
	/** Thinking selectors a role assignment can apply to this model, in menu order; empty when it does not reason. */
	thinkingLevels: ConfiguredThinkingLevel[];
}
/** The candidate a role's configured selector names directly, with its `:level` suffix split off. */
export interface RpcModelRoleSelection {
	provider: string;
	id: string;
	/** Explicit `:level` suffix; absent when the selector carries none. */
	thinkingLevel?: ConfiguredThinkingLevel;
}
export interface RpcModelRoleEntry extends RpcModelRoleMetadata {
	/** Configured selector, preserved verbatim even when absent from candidates. */
	model?: string;
	/** Set when `model` names one of `candidates`; absent for aliases, fallback chains and other models. */
	selected?: RpcModelRoleSelection;
	source: string;
	/** Shared key into `RpcModelRolesResult.candidatePools` when `deduplicatePools` was requested. */
	candidatePool?: string;
	/** Available models accepted by this role, including keyless/local runners. */
	candidates: RpcModelRoleCandidate[];
}
export interface RpcActiveModelPreset {
	name: string;
	hasUnsavedEdits: boolean;
	exists: boolean;
	warning?: string;
}
export interface RpcModelPresetEntry {
	name: string;
	modelRoles: Record<string, string | null>;
	defaultThinkingLevel?: ConfiguredThinkingLevel;
	source: "global" | "project" | "overlay" | "runtime";
	invalid?: string;
}
export interface RpcModelPresetsResult {
	presets: RpcModelPresetEntry[];
	active: RpcActiveModelPreset | null;
	defaultPreset: string | null;
}
export interface RpcModelRolesResult {
	roles: RpcModelRoleEntry[];
	/** Shared candidate arrays keyed by `RpcModelRoleEntry.candidatePool` when `deduplicatePools` is enabled. */
	candidatePools?: Record<string, RpcModelRoleCandidate[]>;
	activeModelPreset?: RpcActiveModelPreset | null;
	defaultModelPreset?: string | null;
	modelRoleStorage?: "global" | "project" | "session";
	hasSessionRoleEdits?: boolean;
}
export interface RpcSearchSelectItem {
	id: string;
	label: string;
	description?: string;
	hint?: string;
}
export interface RpcSearchSelectQueryResult {
	direct: RpcSearchSelectItem[];
	items: RpcSearchSelectItem[];
	next?: string;
}
export interface RpcModelRoleMetadata {
	id: string;
	name: string;
	tag?: string;
	color?: string;
	hidden?: boolean;
	section: "chat" | "kind";
}
export interface RpcModelRoleMetadataResult {
	roles: RpcModelRoleMetadata[];
}
/** A discoverable skill with its session enable state. */
export interface RpcSkillInfo {
	name: string;
	description: string;
	/** "<provider>:<level>", e.g. "native:project", "claude:user", "custom:user". */
	source: string;
	/** True when the live session actually loaded this skill. */
	enabled: boolean;
	/** Absolute path to the SKILL.md file. */
	location: string;
	/** Discovery provider id, e.g. "native", "codex", or "omp-managed". */
	provider: string;
	/** Human-readable discovery provider name. */
	providerName: string;
	/** Filesystem/config scope reported by capability discovery. */
	level: "user" | "project" | "native";
	/** Only managed skills can be changed or deleted through RPC. */
	managed: boolean;
	/** Managed skills only: last write to SKILL.md, ms since epoch. */
	modifiedAt?: number;
	/** Managed skills only: provenance recorded by autolearn or manage_skill. */
	provenance?: ManagedSkillProvenance;
	/** Hidden skills remain manually invocable but are omitted from model discovery. */
	hidden: boolean;
}
export interface RpcSkillsResult {
	skills: RpcSkillInfo[];
}
export interface RpcSkillDetail extends RpcSkillInfo {
	body: string;
}
export interface RpcManageSkillResult {
	action: "create" | "update" | "delete";
	name: string;
}
/** A discovered pre/post tool hook. */
export interface RpcHookInfo {
	/** Stable id used by the `disabledExtensions` setting: "hook:<type>:<tool>:<name>". */
	id: string;
	name: string;
	/** Hook event: "<pre|post>:<tool>", e.g. "pre:bash" or "post:*". */
	event: string;
	enabled: boolean;
	/** Id of the discovery provider that found this hook (e.g. "claude", "codex", "omp-plugins"). */
	source: string;
	/** Absolute path to the hook file. */
	path: string;
}
export interface RpcHooksResult {
	hooks: RpcHookInfo[];
}
/** A configured or discovered MCP server with live connection state. */
export interface RpcMcpServerInfo {
	name: string;
	/** Configured transport; "unknown" when no config exists anywhere (disabled-marker-only entries). */
	transport: "stdio" | "http" | "sse" | "unknown";
	/** Live connection state from the MCP manager ("disconnected" when no manager is running). */
	status: "connected" | "connecting" | "disconnected";
	/** Tools currently exposed by this server (0 when not connected). */
	toolCount: number;
	/** False when disabled in config (`enabled: false`) or via `/mcp disable`. */
	enabled: boolean;
	/** True when stored OAuth credentials or a static Authorization header exist. */
	authed: boolean;
	/** Which writable config file declared the server; omitted for discovered-only entries. */
	scope?: "user" | "project";
	/** Configured stdio command (stdio transports only). */
	command?: string;
	/** Configured URL (http/sse transports only). */
	url?: string;
	/**
	 * Last connection error for this server (populated when not connected).
	 */
	lastError?: string;
	/** Configured `process.platform` restriction when present in the server config. */
	platforms?: string[];
	/** True when discovery skipped this server because its `platforms` list omits the host OS. */
	platformSkipped?: boolean;
	/** Human-readable reason when skipped by platform filter. */
	platformReason?: string;
	/** True when discovery skipped this server because a built-in OMP capability already covers it (e.g. Exa, browser). */
	builtinSkipped?: boolean;
	/** Human-readable reason when skipped by a built-in filter or transform. */
	builtinReason?: string;
	/** Sorted `${VAR}` environment variables referenced by the config that are currently unset. */
	missingEnvVars?: string[];
	/**
	 * OAuth credential state derived from the config, stored credentials, and
	 * recent 401/OAuth connection errors: "none" (no OAuth configured/detected),
	 * "authorized" (usable credential or static Authorization header), "expired"
	 * (stored credential past its expiry), "required" (OAuth configured or
	 * dynamically challenged via HTTP 401 with no usable credential stored).
	 */
	authState?: "none" | "authorized" | "expired" | "required";
}
export interface RpcMcpServersResult {
	servers: RpcMcpServerInfo[];
}
/** An installed plugin (npm package or marketplace install). */
export interface RpcPluginInfo {
	name: string;
	/** Marketplace name for marketplace installs; "npm" for npm package installs. */
	marketplace: string;
	enabled: boolean;
	version: string;
	/** Full "name@marketplace" id (marketplace installs only). */
	id?: string;
	/** Install scope (marketplace installs only). */
	scope?: "user" | "project";
	/** Set when a user-scope install is shadowed by an enabled project-scope install. */
	shadowedBy?: "project";
}
export interface RpcPluginsResult {
	plugins: RpcPluginInfo[];
}
/** Theme tokens contributed by one enabled plugin's gui.theme asset. */
export interface RpcGuiThemeInfo {
	id: string;
	tokens: Record<string, string>;
}
/** Result of `get_gui_themes`: declarative GUI theme tokens from enabled plugins. */
export interface RpcGuiThemesResult {
	themes: RpcGuiThemeInfo[];
}
/** A configured marketplace source. */
export interface RpcMarketplaceInfo {
	name: string;
	/** Source URI (github repo, git/url, or local path). */
	source: string;
	/** Plugins in the cached catalog; omitted until the catalog is fetched (`/marketplace update`). */
	pluginCount?: number;
}
export interface RpcMarketplacesResult {
	marketplaces: RpcMarketplaceInfo[];
}
/** Whether a plugin mutation takes effect live or needs a sidecar restart to load/unload. */
export type RpcPluginActivation = "live" | "restart-required";
/** Result of `set_plugin_enabled`: which install channel persisted the toggle. */
export interface RpcPluginSetEnabledResult {
	id: string;
	enabled: boolean;
	channel: "npm" | "marketplace";
	/** Executable plugins report restart-required in both directions (load/unload). */
	activation?: RpcPluginActivation;
}
/** Result of `mcp_action`; `status` reports the live connection state when a manager is running. */
export interface RpcMcpActionResult {
	name: string;
	action: "enable" | "disable" | "reconnect" | "remove";
	status?: "connected" | "connecting" | "disconnected";
}
/**
 * Wire form of one MCP server definition (`mcp_add.config`, `mcp_test.config`).
 * Maps onto {@link MCPServerConfig}: stdio takes command/args/env, http/sse
 * take url/headers, `timeoutMs` maps to the config's `timeout`.
 */
export interface RpcMcpServerInput {
	transport: "stdio" | "http" | "sse";
	/** stdio: executable to spawn. */
	command?: string;
	/** stdio: argv. */
	args?: string[];
	/** stdio: environment overrides. */
	env?: Record<string, string>;
	/** http/sse: server URL. */
	url?: string;
	/** http/sse: extra headers. */
	headers?: Record<string, string>;
	/** MCP request timeout in milliseconds (maps to the config's `timeout`). */
	timeoutMs?: number;
	/** Optional `process.platform` values the server runs on (`darwin`, `linux`, `win32`). */
	platforms?: string[];
}
/** Result of `mcp_add`: the refreshed live view of the just-added server. */
export interface RpcMcpAddResult {
	added: true;
	server: RpcMcpServerInfo;
}
/** Result of `mcp_update`: the refreshed live view of the updated/renamed server. */
export interface RpcMcpUpdateResult {
	updated: true;
	server: RpcMcpServerInfo;
}
/**
 * Result of `mcp_test`. Probe failures (connect/handshake/tool-list, unknown
 * server name, invalid arguments) ride `error` with `ok:false`.
 */
export interface RpcMcpTestResult {
	ok: boolean;
	toolNames?: string[];
	toolCount?: number;
	error?: string;
}
/**
 * Result of `mcp_reauth`. User cancellation resolves `{ ok:false, error:"cancelled" }`;
 * a second reauth claimed while one is in flight is refused at the envelope
 * (`success:false, code:"oauth_busy"`), not here.
 */
export interface RpcMcpReauthResult {
	ok: boolean;
	error?: string;
}
/** Result of `mcp_reauth_cancel`: false when no reauth for that name was in flight. */
export interface RpcMcpReauthCancelResult {
	cancelled: boolean;
}
/** Where a catalog plugin's files come from, as the catalog declares it. A string is a path inside the marketplace. */
export type RpcMarketplacePluginSource = string | {
	source: "github";
	repo: string;
	ref?: string;
	sha?: string;
} | {
	source: "url";
	url: string;
	ref?: string;
	sha?: string;
} | {
	source: "git-subdir";
	url: string;
	path: string;
	ref?: string;
	sha?: string;
} | {
	source: "npm";
	package: string;
	version?: string;
	registry?: string;
};
/** Components a catalog entry declares itself, in the catalog's own shape. The plugin's files can add more. */
export interface RpcMarketplacePluginComponents {
	commands?: unknown;
	agents?: unknown;
	skills?: unknown;
	hooks?: unknown;
	mcpServers?: unknown;
	lspServers?: unknown;
}
/** One catalog entry from a marketplace, with its local install state. */
export interface RpcMarketplacePluginInfo {
	name: string;
	description?: string;
	version?: string;
	installed: boolean;
	/** Catalog metadata; each field is absent when the catalog entry omits it. */
	displayName?: string;
	author?: string;
	license?: string;
	repository?: string;
	homepage?: string;
	category?: string;
	tags?: string[];
	source?: RpcMarketplacePluginSource;
	components?: RpcMarketplacePluginComponents;
}
/**
 * Result of `marketplace_action`. Domain failures (unknown marketplace/plugin,
 * invalid source, install errors) ride `error` with `ok:false`. `plugins` is
 * populated only for `action:"list_available"`; catalogs are cache-backed
 * (populated by `add`/`update`), so the listing reflects the last fetch.
 */
export interface RpcMarketplaceActionResult {
	ok: boolean;
	error?: string;
	plugins?: RpcMarketplacePluginInfo[];
	/** install/upgrade verdict: restart-required when the plugin ships executable entry points. */
	activation?: RpcPluginActivation;
}
/**
 * Full detail for one plugin: manifest-declared features with live enable
 * state, the declared settings schema (omitted when the manifest declares
 * none), non-secret effective setting values (project overrides merged over
 * user), and the keys with persisted values. Secret values never cross the
 * RPC boundary; `configuredKeys` lets clients render their write-only state.
 */
export interface RpcPluginDetail {
	id: string;
	enabled: boolean;
	features: Array<{
		id: string;
		description?: string;
		enabled: boolean;
	}>;
	settingsSchema?: unknown;
	values: Record<string, unknown>;
	configuredKeys: string[];
}
/**
 * Result of the plugin feature/setting mutations. Validation feedback (unknown
 * feature, schema violation) rides `error` with `ok:false`.
 */
export interface RpcPluginMutationResult {
	ok: boolean;
	error?: string;
	/** Feature mutations that (de)activate executable entry points report restart-required. */
	activation?: RpcPluginActivation;
}
/** A file-based prompt template. */
export interface RpcPromptTemplateInfo {
	name: string;
	description: string;
	/** "(user)", "(project)", or a scoped variant like "(project:frontend)". */
	source: string;
	/** "[arguments]" when the template body consumes args inline; omitted otherwise. */
	argumentHint?: string;
}
export interface RpcPromptTemplatesResult {
	templates: RpcPromptTemplateInfo[];
}
/** Structured memory backend status, projected for the wire (mirrors MemoryBackendStatus). */
export interface RpcMemoryStatus {
	active: boolean;
	writable: boolean;
	searchable: boolean;
	scope?: string;
	retainBank?: string;
	recallBanks?: string[];
	workingCount?: number;
	episodicCount?: number;
	tripleCount?: number;
	lastMemory?: string;
	lastRecall?: boolean;
	database?: string;
	message?: string;
	error?: string;
}
/** One project's local memory as the workbench shows it. */
export type RpcMemoryOverview = MemoryOverview;
/** A workbench edit. Notes and lessons are named by their stored `line`. */
export type RpcMemoryEdit = {
	kind: "note";
	action: "add";
	text: string;
} | {
	kind: "note" | "lesson";
	action: "update";
	line: string;
	text: string;
	context?: string;
} | {
	kind: "note" | "lesson";
	action: "delete";
	line: string;
} | {
	kind: "source";
	action: "forget" | "restore";
	threadId: string;
} | {
	kind: "erase";
};
export interface RpcMemoryEditResult {
	/** `ok: false` names an expected refusal (empty text, entry changed elsewhere, notes full). */
	result: MemoryListEditResult;
	overview: RpcMemoryOverview;
}
export interface RpcMemoryUpdateResult {
	/** False when this process was already updating the project. */
	started: boolean;
	overview: RpcMemoryOverview;
}
/** Read-only memory backend report. Optional fields are omitted when the backend lacks (or fails) that hook. */
export interface RpcMemoryReport {
	backend: MemoryBackendId;
	/** working + episodic entry counts, when the backend reports them. */
	entryCount?: number;
	status?: RpcMemoryStatus;
	/** `/memory stats` markdown payload. */
	stats?: string;
	/** `/memory diagnose` markdown payload. */
	diagnosis?: string;
}
export type RpcSecurityDispositionStatus = "open" | "false_positive" | "accepted_risk" | "fixed" | "wont_fix";
export type RpcSecuritySeverityLevel = "critical" | "high" | "medium" | "low" | "informational";
export type RpcSecurityTargetInput = {
	kind: "repository";
} | {
	kind: "working_tree";
} | {
	kind: "ref_diff";
	baseRevision: string;
	headRevision: string;
};
export interface RpcSecurityFindingInfo {
	id: string;
	scanId: string;
	title: string;
	summary: string;
	severity: RpcSecuritySeverityLevel;
	confidence: "high" | "medium" | "low";
	path?: string;
	line?: number;
	disposition: RpcSecurityDispositionStatus;
	validation: "unvalidated" | "validated" | "rejected" | "partial" | "error";
	remediation?: string;
	evidence: Array<{
		label: string;
		explanation: string;
		excerpt?: string;
		path?: string;
		line?: number;
	}>;
}
export interface RpcSecurityScanInfo {
	id: string;
	status: "planned" | "running" | "completed" | "partial" | "cancelled" | "failed";
	createdAt: string;
	completedAt?: string;
	producer: string;
	findingCount: number;
	target: {
		kind: "repository" | "scoped_path" | "ref_diff" | "working_tree" | "imported";
		displayName: string;
		revision?: string;
		baseRevision?: string;
		headRevision?: string;
	};
}
export interface RpcSecurityOperationInfo {
	operationId: string;
	planId: string;
	scanId: string;
	phase: "queued" | "preparing" | "reviewing" | "publishing" | "completed" | "partial" | "cancelled" | "failed";
	createdAt: string;
	updatedAt: string;
	findingCount: number;
	error?: string;
}
export interface RpcSecurityDashboardResult {
	enabled: boolean;
	modelReady: boolean;
	modelLabel?: string;
	repositoryRoot: string;
	revision?: string;
	scans: RpcSecurityScanInfo[];
	operations: RpcSecurityOperationInfo[];
	latest?: RpcSecurityScanResult;
}
export interface RpcSecurityScanResult {
	scan: RpcSecurityScanInfo;
	findings: RpcSecurityFindingInfo[];
}
export interface RpcSshHostInput {
	host: string;
	username?: string;
	port?: number;
	keyPath?: string;
	description?: string;
	compat?: boolean;
}
export interface RpcSshHostInfo extends RpcSshHostInput {
	name: string;
	scope: "user" | "project" | "native";
	editable: boolean;
	source: string;
	os?: "windows" | "linux" | "macos" | "unknown";
	shell?: "cmd" | "powershell" | "bash" | "zsh" | "sh" | "unknown";
	compatShell?: "bash" | "sh";
	transferShell?: "sh" | "bash" | "zsh";
}
export interface RpcSshHostsResult {
	openSshAvailable: boolean;
	hosts: RpcSshHostInfo[];
	warnings: string[];
}
export interface RpcSshTestResult {
	name: string;
	ok: boolean;
	checkedAt: string;
	os?: RpcSshHostInfo["os"];
	shell?: RpcSshHostInfo["shell"];
	compatShell?: RpcSshHostInfo["compatShell"];
	transferShell?: RpcSshHostInfo["transferShell"];
	error?: string;
}
export interface RpcOmpUpdateResult {
	currentVersion: string;
	latestVersion: string;
	updateAvailable: boolean;
	checkedAt: string;
	distribution: "bundled";
	installStrategy: "gui-update";
}
/** A node in the session's branch tree (visual session navigation). */
export interface RpcSessionTreeNode {
	entryId: string;
	/** Nearest ancestor that is itself included in the tree array (null for roots). */
	parentId: string | null;
	role: "user" | "assistant" | "system";
	/** Whitespace-collapsed, pre-truncated preview (~200 chars). */
	textPreview: string;
	/** ms epoch. */
	timestamp: number;
	label?: string;
	/** True when this node lies on the path from root to the active leaf. */
	onActiveBranch: boolean;
	/** True when no other included node lists this as its parent. */
	isLeaf: boolean;
}
export interface RpcSessionTreeResult {
	tree: RpcSessionTreeNode[];
	/** The active leaf, resolved to the nearest included message entry (null when none). */
	activeLeafId: string | null;
}
/** An available UI theme (built-in or custom file). */
export interface RpcThemeInfo {
	name: string;
	path?: string;
}
export interface RpcThemesResult {
	themes: RpcThemeInfo[];
}
/** A UI theme's resolved colors as CSS hex strings, keyed by theme token (accent, statusLineBg, …). */
export interface RpcThemeColorsResult {
	name: string;
	colors: Record<string, string>;
}
export type RpcSubagentSubscriptionLevel = "off" | "progress" | "events";
export interface RpcSubagentSnapshot {
	id: string;
	index: number;
	agent: string;
	agentSource?: AgentProgress$1["agentSource"];
	description?: string;
	status: string;
	/** False when a registry ref claims running but has no turn in flight. */
	live?: boolean;
	task?: string;
	assignment?: string;
	sessionFile?: string;
	lastUpdate: number;
	/** When the agent first started, ms since the epoch; a revival keeps the first start. */
	spawnedAt?: number;
	progress?: AgentProgress$1;
	parentToolCallId?: string;
	/** Registry id of the spawning subagent for nested spawns; absent at the root. */
	parentSubagentId?: string;
	kind?: "sub" | "advisor";
}
export interface RpcAgentDefinitionInfo {
	name: string;
	description: string;
	filePath?: string;
	model?: string[];
	thinkingLevel?: string;
	tools?: string[];
	spawns?: string[] | "*";
	autoloadSkills?: string[];
	output?: unknown;
	blocking?: boolean;
	readSummarize?: boolean;
	prewalk?: boolean | string;
	defaultPatterns: string[];
	defaultResolved?: string;
	effectivePatterns: string[];
	effectiveResolved?: string;
	effectiveThinkingLevel?: string;
	prewalkPattern?: string;
	prewalkResolved?: string;
	source: "bundled" | "user" | "project";
}
export interface RpcAgentDefinitionsResult {
	agents: RpcAgentDefinitionInfo[];
}
export interface RpcSubagentMessagesResult {
	sessionFile: string;
	fromByte: number;
	nextByte: number;
	reset: boolean;
	entries: FileEntry[];
	messages: AgentMessage[];
	hasMore?: boolean;
}
/** One session workspace root. Exactly one entry — the session cwd — is primary. */
export interface RpcWorkspaceDirectory {
	path: string;
	primary: boolean;
}
/**
 * Result of get_directories / add_directory / remove_directory: the session's
 * workspace roots, primary (cwd) first, additional directories in their
 * stored order.
 */
export interface RpcWorkspaceDirectoriesResult {
	directories: RpcWorkspaceDirectory[];
}
/**
 * Result of get_git_status: the footer git segment's live state for the
 * session cwd (TUI gitSegment parity). `isRepo` false outside a repository
 * (counts zeroed, branch null); `branch` null when detached.
 */
/** Net changes from the current HEAD to this checkout, including untracked files. */
export interface RpcGitChanges {
	isRepo: boolean;
	root: string | null;
	base: string | null;
	files: {
		path: string;
		oldPath?: string;
		status: string;
	}[];
	truncated: boolean;
}
export interface RpcGitDiff {
	path: string;
	diff: string;
	kind: "text" | "binary" | "large" | "symlink" | "directory";
	truncated: boolean;
}
export interface RpcGitStatus {
	isRepo: boolean;
	branch: string | null;
	staged: number;
	unstaged: number;
	untracked: number;
}
/**
 * Result of worktree_create: the materialized worktree. `path` is the
 * checkout root (~/.omp/wt/gui-<name>-<hash7>), `branch` the new
 * omp/gui/<name> ref, `baseCwd` the repo's primary checkout it forked from.
 */
export interface RpcWorktreeCreateResult {
	path: string;
	branch: string;
	baseCwd: string;
}
/** pr_repo: gh availability + the session cwd's GitHub repo, or the typed reason it's unusable. */
export type RpcPrRepo = {
	available: true;
	repo: string;
	defaultBranch: string | null;
} | {
	available: false;
	reason: "gh_missing" | "not_a_repo" | "no_github_remote";
};
/** pr_list row: one PR with rollup CI counts (success/failure/pending). */
export interface RpcPrListItem {
	number: number;
	title: string;
	url: string;
	isDraft: boolean;
	authorLogin: string;
	headRefName: string;
	baseRefName: string;
	additions: number;
	deletions: number;
	updatedAt: string;
	reviewDecision: string | null;
	checks: {
		success: number;
		failure: number;
		pending: number;
	};
}
/** pr_get detail: everything the PR Center renders except per-file diff text. */
export interface RpcPrDetail {
	number: number;
	title: string;
	url: string;
	isDraft: boolean;
	authorLogin: string;
	body: string;
	baseRefName: string;
	headRefName: string;
	mergeStateStatus: string;
	additions: number;
	deletions: number;
	reviewDecision: string | null;
	files: Array<{
		path: string;
		changeType: string;
		additions: number;
		deletions: number;
	}>;
	checks: Array<{
		name: string;
		status: string;
		conclusion: string | null;
	}>;
}
/** pr_draft result (AI-drafted, user-editable before pr_create). */
export interface RpcPrDraftResult {
	title: string;
	body: string;
}
/** pr_create result. */
export interface RpcPrCreateResult {
	url: string;
	number: number;
}
/**
 * Result of get_context_report: the provider-anchored token breakdown from
 * `session.getContextBreakdown()` verbatim, plus the header fields the TUI
 * renders above it. `contextWindow` is 0 (and `model` empty) when no model
 * is selected — the TUI's "unavailable" state.
 */
export interface RpcContextReportResult {
	breakdown: ContextUsageBreakdown | undefined;
	contextWindow: number;
	/** Active model id; empty when no model is selected. */
	model: string;
}
/** Tool provenance bucket. `plugin` is reserved: plugin-shipped tools load
 * through the extension/custom-tool path and surface as `extension`. */
export type RpcToolSource = "builtin" | "mcp" | "extension" | "plugin";
export interface RpcActiveTool {
	name: string;
	description?: string;
	source: RpcToolSource;
	/** Set on xd:// mounted entries (the `~ xd://name` rows), absent on top-level tools. */
	mounted?: true;
}
/**
 * Result of get_active_tools: active top-level tools (TUI /tools rows),
 * followed by mounted tool-command entries.
 */
export interface RpcActiveToolsResult {
	tools: RpcActiveTool[];
}
/** Result of share_session. `truncated` rides only when content was trimmed. */
export interface RpcShareSessionPreview {
	/** The local preview already reflects upload size limits. */
	truncated?: boolean;
	snapshotId: string;
	preview: string;
	serverUrl: string;
	store: "blob" | "gist";
	redactionEnabled: boolean;
}
export interface RpcShareSessionResult {
	url: string;
	truncated?: boolean;
}
/**
 * One get_jobs tree row: a job (a task job also heads the subagent it runs), or
 * a header for a subagent whose task job is no longer listed.
 */
export interface RpcJobTreeRow {
	/** 0 for the viewing agent's own jobs; one more per subagent level. */
	depth: number;
	job?: AsyncJobSnapshotItem;
	/** Registry id of the subagent this row heads. */
	agentId?: string;
	/** Set when `oryn_cancel_job` can cancel this row's job: running and owned by the viewing agent. */
	cancellable?: true;
}
/**
 * Result of get_jobs: running jobs first, then recent (TUI /jobs ordering),
 * items as-is from the session's async-job snapshot. Empty when the session
 * has no job registry.
 */
export interface RpcJobOutput {
	streams: {
		id: string;
		kind: "pipe" | "file";
		producer: string;
		consumer: string;
	}[];
	text?: string;
	truncated: boolean;
}
export interface RpcJobsResult {
	jobs: AsyncJobSnapshotItem[];
	/** This agent's and its subagents' jobs nested as the TUI /jobs tree shows them, in display order. */
	tree?: RpcJobTreeRow[];
}
/** Result of set_prewalk: the armed state after the toggle. */
export interface RpcPrewalkState {
	enabled: boolean;
}
/** Result of fresh (provider stream state reset); deliberately empty. */
export type RpcFreshResult = Record<string, never>;
/** Result of shake_context. `removed` is the one-line operator summary (TUI formatShakeSummary). */
export interface RpcShakeContextResult {
	removed: string;
}
/** Result of reload_plugins: post-reload inventory counts. */
export interface RpcReloadPluginsResult {
	plugins: number;
	skills: number;
	commands: number;
}
/** Result of reload (/reload [tree] [keep]): post-reload counts and head-fold status. */
export interface RpcReloadResult extends RpcReloadPluginsResult {
	changed: boolean;
	headChangeHeld: boolean;
	subagents?: {
		reloaded: number;
		changed: number;
		failed: string[];
	};
}
/** Result of set_force_tool / get_force_tool: the pending forced tool, or null. */
export interface RpcForceToolState {
	tool: string | null;
}
export interface RpcAtomRefInfo {
	kind: "IMG" | "VID" | "ATT" | "MDL" | "SEC";
	n: number;
	label: string;
	detail?: string;
	sourcePath?: string;
	selector?: string;
	secretId?: string;
	ephemeral?: boolean;
	dims?: {
		w: number;
		h: number;
	};
}
export interface RpcAtomRefsResult {
	refs: Record<string, RpcAtomRefInfo>;
}
export interface RpcStoredSecretMeta {
	id: string;
	createdAt: number;
	updatedAt: number;
	active?: boolean;
}
export interface RpcSessionEphemeralSecret {
	id: string;
	n: number;
}
export interface RpcSecretsResult {
	mode: "auto" | "on" | "off";
	enabled: boolean;
	encrypted: boolean;
	saved: RpcStoredSecretMeta[];
	ephemeral: RpcSessionEphemeralSecret[];
}
export interface RpcSaveSecretResult {
	id: string;
	ephemeral: boolean;
	n?: number;
	encrypted: boolean;
	ref: string;
}
export interface RpcSamplingState {
	temperature?: number;
	topP?: number;
	topK?: number;
	/** Active neuron doses (`/dose`), null when unset. */
	doses?: ModelDoses | null;
	overrides: {
		temperature?: number;
		topP?: number;
		topK?: number;
	};
}
export interface RpcSessionOAuthAccount {
	credentialId: number;
	label: string;
	active: boolean;
	email?: string;
	accountId?: string;
}
export interface RpcSessionOAuthAccountsResult {
	provider: string;
	providerName: string;
	pinned: boolean;
	accounts: RpcSessionOAuthAccount[];
}
export type RpcResponse = {
	id?: string;
	type: "response";
	command: "set_sampling_override";
	success: true;
	data: RpcSamplingState;
} | {
	id?: string;
	type: "response";
	command: "get_session_oauth_accounts";
	success: true;
	data: RpcSessionOAuthAccountsResult | null;
} | {
	id?: string;
	type: "response";
	command: "set_session_oauth_account";
	success: true;
	data: {
		pinned: boolean;
		changed: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_atom_refs";
	success: true;
	data: RpcAtomRefsResult;
} | {
	id?: string;
	type: "response";
	command: "get_secrets";
	success: true;
	data: RpcSecretsResult;
} | {
	id?: string;
	type: "response";
	command: "save_secret";
	success: true;
	data: RpcSaveSecretResult;
} | {
	id?: string;
	type: "response";
	command: "delete_secret";
	success: true;
	data: {
		deleted: boolean;
		id: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_gitlab_diff_slice";
	success: true;
	data: {
		text: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_workspace_presets";
	success: true;
	data: {
		names: string[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_mention_candidates";
	success: true;
	data: {
		items: {
			value: string;
			label: string;
			description?: string;
			group: string;
		}[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_internal_url_candidates";
	success: true;
	data: {
		prefix: string;
		items: {
			value: string;
			label: string;
			description?: string;
		}[];
	};
} | {
	id?: string;
	type: "response";
	command: "review_foreign_config";
	success: true;
	data: {
		sources: {
			name: string;
			items: {
				kind: string;
				name: string;
			}[];
			notes: string[];
		}[];
		kept: number;
		skipped: string[];
	};
} | {
	id?: string;
	type: "response";
	command: "negotiate_protocol";
	success: true;
	data: {
		protocolVersion: 2;
	};
} | {
	id?: string;
	type: "response";
	command: "prompt";
	success: true;
	data?: {
		agentInvoked: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "steer";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "follow_up";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "remove_queued_message";
	success: true;
	data: RpcRemoveQueuedMessageResult;
} | {
	id?: string;
	type: "response";
	command: "promote_queued_message";
	success: true;
	data: {
		promoted: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "abort";
	success: true;
	/** Oryn：没有回合在跑，取消的是排好的自动续跑 */
	data?: {
		orynCancelled: OrynNextTurn["kind"];
	};
} | {
	id?: string;
	type: "response";
	command: "sync_editor_draft";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "ensure_local_directory";
	success: true;
	data: {
		directory: string;
	};
} | {
	id?: string;
	type: "response";
	command: "abort_and_prompt";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "abort_and_restore_queue";
	success: true;
	data: RpcAbortAndRestoreQueueResult;
} | {
	id?: string;
	type: "response";
	command: "abort_and_deliver_queue";
	success: true;
	data: {
		aborted: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "resume";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "new_session";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "drop_session";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "open_session";
	success: true;
	data: RpcOpenSessionResult;
} | {
	id?: string;
	type: "response";
	command: "clear_context";
	success: true;
	data: {
		droppedCount: number;
	};
} | {
	id?: string;
	type: "response";
	command: "get_state";
	success: true;
	data: RpcSessionState;
} | {
	id?: string;
	type: "response";
	command: "set_fast_mode";
	success: true;
	data: {
		enabled: boolean;
		active: boolean;
		ultrafast: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_ultrafast_mode";
	success: true;
	data: {
		enabled: boolean;
		active: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_slow_mode";
	success: true;
	data: {
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "goal";
	success: true;
	data: RpcGoalResult;
} | {
	id?: string;
	type: "response";
	command: "set_ask_dialog";
	success: true;
	data: {
		enabled: boolean;
		searchSelect?: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "search_select_query";
	success: true;
	data: RpcSearchSelectQueryResult;
} | {
	id?: string;
	type: "response";
	command: "get_available_commands";
	success: true;
	data: {
		commands: RpcAvailableSlashCommand[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_entries";
	success: true;
	data: {
		entries: SessionEntry[];
		leafId: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "get_tree";
	success: true;
	data: {
		tree: SessionTreeNode[];
		leafId: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "set_todos";
	success: true;
	data: {
		todoPhases: TodoPhase[];
	};
} | {
	id?: string;
	type: "response";
	command: "set_host_tools";
	success: true;
	data: {
		toolNames: string[];
	};
} | {
	id?: string;
	type: "response";
	command: "set_host_uri_schemes";
	success: true;
	data: {
		schemes: string[];
	};
} | {
	id?: string;
	type: "response";
	command: "set_event_filter";
	success: true;
	data: {
		events: string[] | null;
		messageUpdates: RpcMessageUpdates;
	};
} | {
	id?: string;
	type: "response";
	command: "set_subagent_subscription";
	success: true;
	data: {
		level: RpcSubagentSubscriptionLevel;
	};
} | {
	id?: string;
	type: "response";
	command: "get_subagents";
	success: true;
	data: {
		subagents: RpcSubagentSnapshot[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_subagent_messages";
	success: true;
	data: RpcSubagentMessagesResult;
} | {
	id?: string;
	type: "response";
	command: "cancel_subagent";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_subagent_queue";
	success: true;
	data: RpcSubagentQueueResult;
} | {
	id?: string;
	type: "response";
	command: "subagent_queue_remove";
	success: true;
	data: RpcSubagentQueueRemoveResult;
} | {
	id?: string;
	type: "response";
	command: "steer_subagent";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_subagent_selection";
	success: true;
	data: {
		model: string;
		effort?: ConfiguredThinkingLevel;
	};
} | {
	id?: string;
	type: "response";
	command: "set_model";
	success: true;
	data: Model;
} | {
	id?: string;
	type: "response";
	command: "cycle_model";
	success: true;
	data: {
		model: Model;
		thinkingLevel: ThinkingLevel | undefined;
		isScoped: boolean;
	} | null;
} | {
	id?: string;
	type: "response";
	command: "get_available_models";
	success: true;
	data: RpcAvailableModelsResult;
} | {
	id?: string;
	type: "response";
	command: "discover_provider_models";
	success: true;
	data: {
		models: RpcDiscoveredModel[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_model_picker";
	success: true;
	data: RpcModelPickerResult;
} | {
	id?: string;
	type: "response";
	command: "set_thinking_level";
	success: true;
	data: RpcThinkingLevelState;
} | {
	id?: string;
	type: "response";
	command: "cycle_thinking_level";
	success: true;
	data: {
		level: Effort;
	} | null;
} | {
	id?: string;
	type: "response";
	command: "get_available_thinking_levels";
	success: true;
	data: {
		levels: ThinkingLevel[];
	};
} | {
	id?: string;
	type: "response";
	command: "set_steering_mode";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_follow_up_mode";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_interrupt_mode";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "dequeue";
	success: true;
	data: RpcDequeueResult;
} | {
	id?: string;
	type: "response";
	command: "compact";
	success: true;
	data: CompactionResult;
} | {
	id?: string;
	type: "response";
	command: "set_auto_compaction";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_cache_warming";
	success: true;
	data: {
		mode: CacheWarmingMode;
	};
} | {
	id?: string;
	type: "response";
	command: "set_auto_retry";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "abort_retry";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "retry";
	success: true;
	data: {
		retried: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "clear_context";
	success: true;
	data: {
		cleared: boolean;
		droppedCount?: number;
	};
} | {
	id?: string;
	type: "response";
	command: "abort_subagent";
	success: true;
	data: {
		ok: boolean;
		reason?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "revive_subagent";
	success: true;
	data: {
		ok: boolean;
		reason?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "write_local_paste";
	success: true;
	data: {
		name: string;
		url: string;
	};
} | {
	id?: string;
	type: "response";
	command: "list_foreign_sessions";
	success: true;
	data: {
		sessions: RpcForeignSessionInfo[];
	};
} | {
	id?: string;
	type: "response";
	command: "import_foreign_session";
	success: true;
	data: {
		sessionPath: string;
		sessionId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_command_arg_completions";
	success: true;
	data: {
		items: Array<{
			value: string;
			label?: string;
			description?: string;
			hint?: string;
		}>;
	};
} | {
	id?: string;
	type: "response";
	command: "bash";
	success: true;
	data: BashResult;
} | {
	id?: string;
	type: "response";
	command: "abort_bash";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "eval";
	success: true;
	data: RpcEvalResult;
} | {
	id?: string;
	type: "response";
	command: "abort_eval";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "get_chat_config";
	success: true;
	data: RpcChatConfig;
} | {
	id?: string;
	type: "response";
	command: "set_chat_config";
	success: true;
	data: RpcChatConfig;
} | {
	id?: string;
	type: "response";
	command: "get_session_stats";
	success: true;
	data: SessionStats & {
		localDirectory?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_session_lease";
	success: true;
	data: SessionLeaseReport;
} | {
	id?: string;
	type: "response";
	command: "set_session_pinned";
	success: true;
	data: {
		pinned: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "export_html";
	success: true;
	data: {
		path: string;
	};
} | {
	id?: string;
	type: "response";
	command: "switch_session";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "branch";
	success: true;
	data: {
		text: string;
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "fork";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "fork_from";
	success: true;
	data: {
		sessionPath: string;
		sessionId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "switch_leaf";
	success: true;
	data: RpcSwitchLeafResult;
} | {
	id?: string;
	type: "response";
	command: "resume_after_ask_reanswer";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "navigate_tree";
	success: true;
	data: RpcNavigateTreeResult;
} | {
	id?: string;
	type: "response";
	command: "abort_branch_summary";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_label";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "get_branch_messages";
	success: true;
	data: {
		messages: Array<{
			entryId: string;
			text: string;
		}>;
	};
} | {
	id?: string;
	type: "response";
	command: "get_config_warnings";
	success: true;
	data: {
		warnings: string[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_advisor_status";
	success: true;
	data: RpcAdvisorStatus;
} | {
	id?: string;
	type: "response";
	command: "list_reset_credits";
	success: true;
	data: {
		accounts: RpcResetCreditAccount[];
	};
} | {
	id?: string;
	type: "response";
	command: "redeem_reset_credit";
	success: true;
	data: RpcResetCreditRedeemResult;
} | {
	id?: string;
	type: "response";
	command: "get_last_assistant_text";
	success: true;
	data: {
		text: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "get_copy_targets";
	success: true;
	data: {
		targets: CopyTarget[];
	};
} | {
	id?: string;
	type: "response";
	command: "guided_goal";
	success: true;
	data: {
		started: true;
	};
} | {
	id?: string;
	type: "response";
	command: "btw_branch";
	success: true;
	data: {
		cancelled: boolean;
		sessionFile?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "tan";
	success: true;
	data: {
		jobId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "omfg";
	success: true;
	data: {
		state: "saved" | "rejected" | "aborted";
		savedPath?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "set_agents_paused";
	success: true;
	data: {
		paused: boolean;
		pausedAt?: number;
		heldMs?: number;
	};
} | {
	id?: string;
	type: "response";
	command: "set_session_name";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "set_entry_label";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "handoff";
	success: true;
	data: RpcHandoffResult | null;
} | {
	id?: string;
	type: "response";
	command: "live_start";
	success: true;
	data: {
		voice?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "live_connect";
	success: true;
	data: {
		voice?: string;
		sdpAnswer: string;
	};
} | {
	id?: string;
	type: "response";
	command: "live_stop";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "host_dictation_start";
	success: true;
	data: {
		state: RpcHostDictationState;
	};
} | {
	id?: string;
	type: "response";
	command: "host_dictation_audio";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "host_dictation_stop";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "host_dictation_cancel";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "terminal_open";
	success: true;
	data: RpcTerminalInfo;
} | {
	id?: string;
	type: "response";
	command: "terminal_run_cli";
	success: true;
	data: RpcTerminalInfo;
} | {
	id?: string;
	type: "response";
	command: "tui_open";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "terminal_input";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "terminal_resize";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "terminal_close";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "terminal_list";
	success: true;
	data: {
		terminals: RpcTerminalInfo[];
	};
} | {
	id?: string;
	type: "response";
	command: "terminal_snapshot";
	success: true;
	data: RpcTerminalSnapshot;
} | {
	id?: string;
	type: "response";
	command: "terminal_configure";
	success: true;
	data: {
		interactiveCommands: boolean;
		agentTools: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "browser_host_start";
	success: true;
	data: RpcBrowserHostInfo;
} | {
	id?: string;
	type: "response";
	command: "browser_host_stop";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "live_mute";
	success: true;
	data: {
		muted: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "dictation_start";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "dictation_stop";
	success: true;
	data: {
		text: string;
	};
} | {
	id?: string;
	type: "response";
	command: "handoff";
	success: true;
	data: RpcHandoffResult | null;
} | {
	id?: string;
	type: "response";
	command: "get_messages";
	success: true;
	data: {
		messages: AgentMessage[];
	};
} | {
	id?: string;
	type: "response";
	command: "get_messages_page";
	success: true;
	data: RpcMessagesPage;
} | {
	id?: string;
	type: "response";
	command: "get_transcript_page";
	success: true;
	data: RpcMessagesPage;
} | {
	id?: string;
	type: "response";
	command: "get_login_providers";
	success: true;
	data: {
		providers: Array<{
			id: string;
			name: string;
			available: boolean;
			authenticated: boolean;
			loginGroup?: {
				title: string;
				label: string;
				order: number;
			};
			storeCredentialsAs?: string;
			logo?: string;
		}>;
	};
} | {
	id?: string;
	type: "response";
	command: "login";
	success: true;
	data: {
		providerId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_usage";
	success: true;
	data: RpcUsageResult;
} | {
	id?: string;
	type: "response";
	command: "get_settings_schema";
	success: true;
	data: RpcSettingsSchemaResult;
} | {
	id?: string;
	type: "response";
	command: "get_settings";
	success: true;
	data: {
		values: Record<string, unknown>;
		provenance?: Record<string, RpcSettingProvenance>;
		advisorEnabled: boolean;
		advisorActive: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_setting";
	success: true;
	data: {
		path: string;
		value: unknown;
		savedValue?: unknown;
		provenance?: RpcSettingProvenance;
		advisorEnabled?: boolean;
		advisorActive?: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_providers";
	success: true;
	data: RpcProvidersResult;
} | {
	id?: string;
	type: "response";
	command: "set_plan_mode";
	success: true;
	data: RpcPlanModeState;
} | {
	id?: string;
	type: "response";
	command: "set_precise_mode";
	success: true;
	data: {
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_precise_mode";
	success: true;
	data: {
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "cancel_pending_cold_compaction";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_plan_mode";
	success: true;
	data: RpcPlanModeState;
} | {
	id?: string;
	type: "response";
	command: "plan_approval";
	success: true;
	data: RpcPlanApprovalResult;
} | {
	id?: string;
	type: "response";
	command: "get_vibe_mode";
	success: true;
	data: RpcVibeModeState;
} | {
	id?: string;
	type: "response";
	command: "set_vibe_mode";
	success: true;
	data: RpcVibeModeState;
} | {
	id?: string;
	type: "response";
	command: "get_goal";
	success: true;
	data: RpcGoalState;
} | {
	id?: string;
	type: "response";
	command: "set_goal";
	success: true;
	data: RpcGoalState;
} | {
	id?: string;
	type: "response";
	command: "get_loop_mode";
	success: true;
	data: RpcLoopModeState;
} | {
	id?: string;
	type: "response";
	command: "set_loop_mode";
	success: true;
	data: RpcLoopModeState;
} | {
	id?: string;
	type: "response";
	command: "get_model_roles";
	success: true;
	data: RpcModelRolesResult;
} | {
	id?: string;
	type: "response";
	command: "set_model_role";
	success: true;
	/** `modelId` is the stored role value, `:level` suffix included. */
	data: {
		role: string;
		modelId: string | null;
		savedToPreset?: string;
		savedToSession?: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_model_presets";
	success: true;
	data: RpcModelPresetsResult;
} | {
	id?: string;
	type: "response";
	command: "apply_model_preset";
	success: true;
	data: {
		kind: "switched" | "missing" | "invalid" | "unavailable" | "failed";
		message: string;
		activeModelPreset: RpcActiveModelPreset | null;
		defaultModelPreset: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "save_model_preset";
	success: true;
	data: {
		name: string;
		message: string;
		shadowed: boolean;
		activeModelPreset: RpcActiveModelPreset | null;
		defaultModelPreset: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "clear_model_preset";
	success: true;
	data: {
		kind: "switched" | "missing" | "invalid" | "unavailable" | "failed";
		message: string;
		activeModelPreset: RpcActiveModelPreset | null;
		defaultModelPreset: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "delete_model_preset";
	success: true;
	data: {
		result: "deleted" | "missing" | "project";
		activeModelPreset: RpcActiveModelPreset | null;
		defaultModelPreset: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "get_model_role_metadata";
	success: true;
	data: RpcModelRoleMetadataResult;
} | {
	id?: string;
	type: "response";
	command: "get_skills";
	success: true;
	data: RpcSkillsResult;
} | {
	id?: string;
	type: "response";
	command: "get_skill_detail";
	success: true;
	data: RpcSkillDetail;
} | {
	id?: string;
	type: "response";
	command: "get_agent_definitions";
	success: true;
	data: RpcAgentDefinitionsResult;
} | {
	id?: string;
	type: "response";
	command: "get_hooks";
	success: true;
	data: RpcHooksResult;
} | {
	id?: string;
	type: "response";
	command: "get_mcp_servers";
	success: true;
	data: RpcMcpServersResult;
} | {
	id?: string;
	type: "response";
	command: "get_plugins";
	success: true;
	data: RpcPluginsResult;
} | {
	id?: string;
	type: "response";
	command: "get_marketplaces";
	success: true;
	data: RpcMarketplacesResult;
} | {
	id?: string;
	type: "response";
	command: "get_gui_themes";
	success: true;
	data: RpcGuiThemesResult;
} | {
	id?: string;
	type: "response";
	command: "get_prompt_templates";
	success: true;
	data: RpcPromptTemplatesResult;
} | {
	id?: string;
	type: "response";
	command: "get_memory_report";
	success: true;
	data: RpcMemoryReport;
} | {
	id?: string;
	type: "response";
	command: "get_memory_overview";
	success: true;
	data: RpcMemoryOverview;
} | {
	id?: string;
	type: "response";
	command: "get_memory_activity";
	success: true;
	data: Pick<RpcMemoryOverview, "activity">;
} | {
	id?: string;
	type: "response";
	command: "edit_memory";
	success: true;
	data: RpcMemoryEditResult;
} | {
	id?: string;
	type: "response";
	command: "update_memory";
	success: true;
	data: RpcMemoryUpdateResult;
} | {
	id?: string;
	type: "response";
	command: "get_security_dashboard";
	success: true;
	data: RpcSecurityDashboardResult;
} | {
	id?: string;
	type: "response";
	command: "get_security_scan";
	success: true;
	data: RpcSecurityScanResult;
} | {
	id?: string;
	type: "response";
	command: "get_ssh_hosts";
	success: true;
	data: RpcSshHostsResult;
} | {
	id?: string;
	type: "response";
	command: "get_omp_update";
	success: true;
	data: RpcOmpUpdateResult;
} | {
	id?: string;
	type: "response";
	command: "get_context_report";
	success: true;
	data: RpcContextReportResult;
} | {
	id?: string;
	type: "response";
	command: "get_active_tools";
	success: true;
	data: RpcActiveToolsResult;
} | {
	id?: string;
	type: "response";
	command: "preview_share_session";
	success: true;
	data: RpcShareSessionPreview;
} | {
	id?: string;
	type: "response";
	command: "share_session";
	success: true;
	data: RpcShareSessionResult;
} | {
	id?: string;
	type: "response";
	command: "get_jobs";
	success: true;
	data: RpcJobsResult;
} | {
	id?: string;
	type: "response";
	command: "inspect_job_output";
	success: true;
	data: RpcJobOutput;
} | {
	id?: string;
	type: "response";
	command: "cancel_job";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_prewalk";
	success: true;
	data: RpcPrewalkState;
} | {
	id?: string;
	type: "response";
	command: "fresh";
	success: true;
	data: RpcFreshResult;
} | {
	id?: string;
	type: "response";
	command: "shake_context";
	success: true;
	data: RpcShakeContextResult;
} | {
	id?: string;
	type: "response";
	command: "reload_plugins";
	success: true;
	data: RpcReloadPluginsResult;
} | {
	id?: string;
	type: "response";
	command: "reload";
	success: true;
	data: RpcReloadResult;
} | {
	id?: string;
	type: "response";
	command: "set_force_tool";
	success: true;
	data: RpcForceToolState;
} | {
	id?: string;
	type: "response";
	command: "get_force_tool";
	success: true;
	data: RpcForceToolState;
} | {
	id?: string;
	type: "response";
	command: "set_skill_enabled";
	success: true;
	data: {
		name: string;
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "manage_skill";
	success: true;
	data: RpcManageSkillResult;
} | {
	id?: string;
	type: "response";
	command: "set_hook_enabled";
	success: true;
	data: {
		id: string;
		enabled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "set_plugin_enabled";
	success: true;
	data: RpcPluginSetEnabledResult;
} | {
	id?: string;
	type: "response";
	command: "mcp_action";
	success: true;
	data: RpcMcpActionResult;
} | {
	id?: string;
	type: "response";
	command: "security_start";
	success: true;
	data: RpcSecurityOperationInfo;
} | {
	id?: string;
	type: "response";
	command: "security_cancel";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "security_validate";
	success: true;
	data: {
		accepted: true;
	};
} | {
	id?: string;
	type: "response";
	command: "security_set_disposition";
	success: true;
	data: RpcSecurityFindingInfo;
} | {
	id?: string;
	type: "response";
	command: "ssh_manage";
	success: true;
	data: RpcSshHostInfo | {
		deleted: true;
	};
} | {
	id?: string;
	type: "response";
	command: "ssh_test";
	success: true;
	data: RpcSshTestResult;
} | {
	id?: string;
	type: "response";
	command: "get_session_tree";
	success: true;
	data: RpcSessionTreeResult;
} | {
	id?: string;
	type: "response";
	command: "get_themes";
	success: true;
	data: RpcThemesResult;
} | {
	id?: string;
	type: "response";
	command: "get_theme_colors";
	success: true;
	data: RpcThemeColorsResult;
} | {
	id?: string;
	type: "response";
	command: "get_transcript";
	success: true;
	data: {
		messages: AgentMessage[];
	};
} | {
	id?: string;
	type: "response";
	command: "transcribe_audio";
	success: true;
	data: {
		text: string;
	};
} | {
	id?: string;
	type: "response";
	command: "synthesize_speech";
	success: true;
	data: {
		audioBase64: string;
		mimeType: string;
	};
} | {
	id?: string;
	type: "response";
	command: "mcp_add";
	success: true;
	data: RpcMcpAddResult;
} | {
	id?: string;
	type: "response";
	command: "mcp_update";
	success: true;
	data: RpcMcpUpdateResult;
} | {
	id?: string;
	type: "response";
	command: "mcp_test";
	success: true;
	data: RpcMcpTestResult;
} | {
	id?: string;
	type: "response";
	command: "mcp_reauth";
	success: true;
	data: RpcMcpReauthResult;
} | {
	id?: string;
	type: "response";
	command: "mcp_reauth_cancel";
	success: true;
	data: RpcMcpReauthCancelResult;
} | {
	id?: string;
	type: "response";
	command: "marketplace_action";
	success: true;
	data: RpcMarketplaceActionResult;
} | {
	id?: string;
	type: "response";
	command: "get_plugin_detail";
	success: true;
	data: RpcPluginDetail;
} | {
	id?: string;
	type: "response";
	command: "set_plugin_features";
	success: true;
	data: RpcPluginMutationResult;
} | {
	id?: string;
	type: "response";
	command: "set_plugin_setting";
	success: true;
	data: RpcPluginMutationResult;
} | {
	id?: string;
	type: "response";
	command: "delete_plugin_setting";
	success: true;
	data: RpcPluginMutationResult;
} | {
	id?: string;
	type: "response";
	command: "debug";
	success: true;
	data: {
		content: unknown;
		details?: unknown;
	};
} | {
	id?: string;
	type: "response";
	command: "collab_start";
	success: true;
	data: RpcCollabState;
} | {
	id?: string;
	type: "response";
	command: "collab_join";
	success: true;
	data: RpcCollabState;
} | {
	id?: string;
	type: "response";
	command: "collab_leave";
	success: true;
	data: RpcCollabState;
} | {
	id?: string;
	type: "response";
	command: "get_collab_state";
	success: true;
	data: RpcCollabState;
} | {
	id?: string;
	type: "response";
	command: "get_directories";
	success: true;
	data: RpcWorkspaceDirectoriesResult;
} | {
	id?: string;
	type: "response";
	command: "add_directory";
	success: true;
	data: RpcWorkspaceDirectoriesResult;
} | {
	id?: string;
	type: "response";
	command: "remove_directory";
	success: true;
	data: RpcWorkspaceDirectoriesResult;
} | {
	id?: string;
	type: "response";
	command: "move_session";
	success: true;
	data: {
		cwd: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_git_status";
	success: true;
	data: RpcGitStatus;
} | {
	id?: string;
	type: "response";
	command: "get_git_changes";
	success: true;
	data: RpcGitChanges;
} | {
	id?: string;
	type: "response";
	command: "get_git_diff";
	success: true;
	data: RpcGitDiff;
} | {
	id?: string;
	type: "response";
	command: "worktree_create";
	success: true;
	data: RpcWorktreeCreateResult;
} | {
	id?: string;
	type: "response";
	command: "worktree_remove";
	success: true;
	data: {
		removed: true;
	};
} | {
	id?: string;
	type: "response";
	command: "pr_repo";
	success: true;
	data: RpcPrRepo;
} | {
	id?: string;
	type: "response";
	command: "pr_list";
	success: true;
	data: RpcPrListItem[];
} | {
	id?: string;
	type: "response";
	command: "pr_get";
	success: true;
	data: RpcPrDetail;
} | {
	id?: string;
	type: "response";
	command: "pr_diff";
	success: true;
	data: {
		diff: string;
	};
} | {
	id?: string;
	type: "response";
	command: "pr_draft";
	success: true;
	data: RpcPrDraftResult;
} | {
	id?: string;
	type: "response";
	command: "pr_create";
	success: true;
	data: RpcPrCreateResult;
} | {
	id?: string;
	type: "response";
	command: "pr_checkout";
	success: true;
	data: {
		path: string;
		branch: string;
	};
} | {
	id?: string;
	type: "response";
	command: "login";
	success: true;
	data: {
		providerId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "set_api_key";
	success: true;
	data: {
		providerId: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_logout_accounts";
	success: true;
	data: {
		accounts: LogoutAccount[];
	};
} | {
	id?: string;
	type: "response";
	command: "logout";
	success: true;
	data: {
		remainingSource?: string;
		signOutError?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "predict_word";
	success: true;
	data: {
		suffix: string | null;
	};
} | {
	id?: string;
	type: "response";
	command: "predict_word_feedback";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "btw";
	success: true;
	data: {
		record: RpcBtwHistoryRecord;
	};
} | {
	id?: string;
	type: "response";
	command: "btw_aside";
	success: true;
	data: {
		accepted: boolean;
		asideId?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "btw_cancel";
	success: true;
	data: {
		cancelled: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "btw_inject";
	success: true;
	data: {
		sent: boolean;
		reason?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "btw_steer";
	success: true;
	data: {
		sent: boolean;
		reason?: string;
	};
} | {
	id?: string;
	type: "response";
	command: "get_btw_history";
	success: true;
	data: {
		records: readonly RpcBtwHistoryRecord[];
	};
} | {
	id?: string;
	type: "response";
	command: "composer_prediction_request";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "composer_prediction_feedback";
	success: true;
} | {
	id?: string;
	type: "response";
	command: "abort_compaction";
	success: true;
	data: {
		aborted: boolean;
	};
} | {
	id?: string;
	type: "response";
	command: "get_scheduled_prompts";
	success: true;
	data: {
		prompts: readonly ScheduledPrompt[];
	};
} | {
	id?: string;
	type: "response";
	command: "schedule_prompt";
	success: true;
	data: {
		prompt: ScheduledPrompt;
	};
} | {
	id?: string;
	type: "response";
	command: "cancel_scheduled_prompt";
	success: true;
	data: {
		cancelled: number;
	};
} | OrynRpcResponse | OrynPreciseRpcResponse | OrynUiParityRpcResponse | OrynToolExecRpcResponse | OrynSecretsRpcResponse | {
	id?: string;
	type: "response";
	command: string;
	success: false;
	error: string;
	code?: string;
};
/**
 * A BTW topic as sent to RPC hosts. The TUI-only `title` heading is never on the wire,
 * which keeps the released record shape: hosts show the topic's opening question.
 */
export type RpcBtwHistoryRecord = Omit<BtwHistoryRecord, "title"> & {
	/**
	 * The latest turn's `<inject>` block (`btw.inject`): `ready` to send with `btw_inject`,
	 * `sending`, or `sent`. Absent when the turn was not asked with the setting on or drafted none.
	 */
	inject?: RpcBtwInjectState;
};
/** Where a side answer's steering prompt stands; only this process's answers can be sent. */
export type RpcBtwInjectState = "ready" | "sending" | "sent";
/** Text appended to the running side question's latest answer. */
export interface RpcBtwDeltaFrame {
	type: "btw_delta";
	recordId: string;
	delta: string;
}
/** Loop mode changed; `null` once it ended. */
export interface RpcLoopUpdatedFrame {
	type: "loop_updated";
	loop: RpcLoopState | null;
}
/** Linked Git worktree metadata attached to {@link RpcSessionInfoUpdateFrame}. */
export interface RpcSessionInfoWorktree {
	path: string;
	branch: string;
	baseCwd: string;
}
/** Session metadata update pushed on title, session-switch, deletion, or relocation changes. */
export interface RpcSessionInfoUpdateFrame {
	type: "session_info_update";
	title: string | null;
	sessionId: string;
	kind?: "chat";
	cwd?: string;
	sessionFile?: string | null;
	worktree?: RpcSessionInfoWorktree | null;
}
/** Full record snapshot on every lifecycle change: started, complete, cancelled, error. */
export interface RpcBtwRecordFrame {
	type: "btw_record";
	record: RpcBtwHistoryRecord;
	/** Steering prompt from the `<inject>` block of a completed turn asked with `inject: true`. */
	inject?: string;
	/** False when this record belongs to a non-branchable aside span turn. */
	branchable?: boolean;
}
/** Lifecycle state of a mid-turn aside card (`steeringTarget: aside`). */
export type RpcBtwAsideStatus = "running" | "complete" | "cancelled" | "error" | "interrupted";
/** Where an aside turn's `<inject>` request to the main agent stands. */
export type RpcBtwAsideDelivery = "sending" | "sent" | "failed";
/** What became of an aside message the side answer did not settle. */
export type RpcBtwAsideHandBack = "agent" | "editor";
/** Snapshot of one mid-turn aside turn streamed into the transcript. */
export interface RpcBtwAsideState {
	id: string;
	recordId?: string;
	question: string;
	images?: ImageContent[];
	answer: string;
	status: RpcBtwAsideStatus;
	error?: string;
	delivery?: RpcBtwAsideDelivery;
	handBack?: RpcBtwAsideHandBack;
	/** Steering text passed to main as `btw-inject`, so hosts can avoid duplicating the card. */
	injectedText?: string;
	/** True when `<inject/>` forwarded the user's question verbatim, so hosts can skip repeating `→ question`. */
	verbatim?: boolean;
}
/** Lifecycle snapshot for one mid-turn aside card (`steeringTarget: aside`). */
export interface RpcBtwAsideFrame {
	type: "btw_aside";
	aside: RpcBtwAsideState;
}
/** Incremental answer text appended to a streaming aside card. */
export interface RpcBtwAsideDeltaFrame {
	type: "btw_aside_delta";
	asideId: string;
	delta: string;
}
/** Unjudged aside messages handed back to the host composer when the main run stopped or errored. */
export interface RpcBtwAsideRestoreFrame {
	type: "btw_aside_restore";
	messages: readonly {
		text: string;
		images?: ImageContent[];
	}[];
}
/** How the host used the composer prediction it was offered. */
export type RpcComposerPredictionFeedback = "shown" | "accepted" | "dismissed";
/**
 * The composer prediction for the conversation as it stands: the user's likely next message,
 * most likely first. Empty when a prediction was withdrawn (dismissed, or the conversation moved on).
 */
export interface RpcComposerPredictionFrame {
	type: "composer_prediction";
	choices: string[];
}
export interface RpcSubagentLifecycleFrame {
	type: "subagent_lifecycle";
	payload: SubagentLifecyclePayload;
}
export interface RpcSubagentProgressFrame {
	type: "subagent_progress";
	payload: SubagentProgressPayload;
}
export interface RpcSubagentEventFrame {
	type: "subagent_event";
	payload: SubagentEventPayload;
}
export interface RpcDeltaSubagentEventFrame {
	type: "subagent_event";
	payload: Omit<SubagentEventPayload, "event"> & {
		event: Omit<RpcDeltaMessageUpdateFrame, "messageId">;
	};
}
export type RpcSubagentFrame = RpcSubagentLifecycleFrame | RpcSubagentProgressFrame | RpcSubagentEventFrame | RpcDeltaSubagentEventFrame;
/** Message lifecycle event kinds that RPC mode stamps with a `messageId`. */
export type RpcMessageEventType = "message_start" | "message_update" | "message_end";
/**
 * Message lifecycle frame as written by RPC mode. `messageId` is shared by the
 * `message_start`, every `message_update`, and the `message_end` of one message;
 * it is unique within the RPC process.
 */
export type RpcMessageEventFrame = Extract<AgentSessionEvent, {
	type: RpcMessageEventType;
}> & {
	messageId: string;
};
type WithoutPartial<T> = T extends unknown ? Omit<T, "partial"> : never;
type DeltaOf<Type extends AssistantMessageEvent["type"]> = WithoutPartial<Extract<AssistantMessageEvent, {
	type: Type;
}>>;
/**
 * `assistantMessageEvent` of a delta `message_update`: `*_delta` carries only the increment; a `*_start` carries the
 * shell of the block it opened (`partial.content[contentIndex]` with its text, thinking, or tool arguments emptied, so
 * the deltas that follow apply cleanly); `text_end`/`thinking_end` carry the rest of the block (everything but the text
 * their `content` already holds); `image_end` and `toolcall_end` carry the whole block as `content` / `toolCall`. A
 * re-`start` carries the whole message it restarts from; that snapshot may already be ahead of the stream, so each
 * block's `*_end` is authoritative. `block` is absent only if the provider's `contentIndex` points at no block.
 */
export type RpcDeltaAssistantMessageEvent = DeltaOf<"text_delta" | "thinking_delta" | "toolcall_delta" | "image_end" | "toolcall_end"> | (DeltaOf<"text_start" | "thinking_start" | "toolcall_start"> & {
	block?: AssistantMessage["content"][number];
}) | (DeltaOf<"text_end"> & {
	block?: Omit<TextContent, "text">;
}) | (DeltaOf<"thinking_end"> & {
	block?: Omit<ThinkingContent, "thinking">;
}) | (DeltaOf<"start"> & {
	message: AssistantMessage;
}) | Extract<AssistantMessageEvent, {
	type: "done" | "error";
}>;
/** Opt-in projection (`messageUpdates: "delta"`): enough to rebuild the message client-side; terminal subtypes pass through. */
export type RpcDeltaMessageUpdateFrame = Omit<Extract<RpcMessageEventFrame, {
	type: "message_update";
}>, "message" | "assistantMessageEvent"> & {
	message: Pick<AgentMessage, "role">;
	assistantMessageEvent: RpcDeltaAssistantMessageEvent;
};
/** Session event as written to stdout by default: message lifecycle events carry a `messageId`. */
export type RpcAgentSessionEventFrame = Exclude<WireSessionEvent, {
	type: RpcMessageEventType;
}> | RpcMessageEventFrame;
/** Every session event shape RPC mode can write, including the opt-in `messageUpdates: "delta"` projection. */
export type RpcProjectedSessionEventFrame = RpcAgentSessionEventFrame | RpcDeltaMessageUpdateFrame;
export type RpcSessionEventFrame = RpcAgentSessionEventFrame | RpcSubagentFrame;
/** Positional presentation metadata for an RPC select option. */
export interface RpcExtensionUISelectOptionDetail {
	description?: string;
	icon?: string;
}
/** One question of an RPC `ask` dialog. Options never include "Other"; hosts always offer free text. */
export interface RpcAskDialogQuestion {
	id: string;
	question: string;
	header?: string;
	options: Array<{
		label: string;
		description?: string;
		preview?: string;
	}>;
	multi?: boolean;
	/** Index of the recommended option. */
	recommended?: number;
}
/** A form block as hosts receive it: pictures travel as their alt text. */
export type RpcFormBlock = Exclude<FormBlock, {
	kind: "image" | "svg";
}>;
/** One titled part of an RPC `form` dialog. */
export interface RpcFormSection {
	title: FormSpan[];
	blocks: RpcFormBlock[];
}
/** One yes/no card in a `<booldeck>` swipe-deck form. */
export interface RpcSwipeCard {
	name: string;
	blocks: RpcFormBlock[];
	yes: string;
	no: string;
}
/** Unsolicited push emitted when session-scoped scheduled prompts change. */
export interface RpcScheduledPromptsUpdateFrame {
	type: "scheduled_prompts_update";
	prompts: readonly ScheduledPrompt[];
}
export type RpcNativeCustomRow = {
	kind: "text";
	text: string;
} | {
	kind: "button";
	id: string;
	text: string;
	disabled: boolean;
};
/** Emitted when an extension needs user input */
export type RpcExtensionUIRequest = {
	type: "extension_ui_request";
	id: string;
	method: "customView";
	rows: RpcNativeCustomRow[];
} | {
	type: "extension_ui_request";
	id: string;
	method: "select";
	title: string;
	options: string[];
	optionDetails?: RpcExtensionUISelectOptionDetail[];
	/** Index into `options` to focus first. */
	initialIndex?: number;
	/** Marker style for the first `markableCount` options. */
	selectionMarker?: "radio" | "checkbox";
	/** For `checkbox`: indices into `options` currently checked. */
	checkedIndices?: number[];
	/** Leading options that get a marker; trailing ones are actions. */
	markableCount?: number;
	/** The select asks for a permission (such as a tool approval), not an answer. Omitted otherwise. */
	approval?: boolean;
	/** On a tool approval: the id of the tool call it gates. */
	toolCallId?: string;
	/** On a tool approval of a call dispatched from an eval cell or `bash` tool command: the id of that enclosing call. */
	parentToolCallId?: string;
	/** Absolute path of the plan a plan approval asks about; hosts can open it for review. Omitted otherwise. */
	planFilePath?: string;
	timeout?: number;
} | {
	type: "extension_ui_request";
	id: string;
	method: "searchSelect";
	title: string;
	noun?: string;
	placeholder?: string;
	minQueryLength?: number;
	debounceMs?: number;
	timeout?: number;
} | {
	type: "extension_ui_request";
	id: string;
	method: "confirm";
	title: string;
	message: string;
	timeout?: number;
} | {
	type: "extension_ui_request";
	id: string;
	method: "askDialog";
	questions: ExtensionAskDialogQuestion[];
	timeout?: number;
} | {
	type: "extension_ui_request";
	id: string;
	method: "input";
	title: string;
	placeholder?: string;
	timeout?: number;
	/**
	 * Set when the prompt asks for a pasted OAuth authorization code: the id
	 * of the `open_url` request it belongs to, so hosts can show the field
	 * inside that dialog. omp closes the prompt (`cancel` frame) when the
	 * browser callback signs in first.
	 */
	authCodeFor?: string;
	/**
	 * Set on any other login prompt asked after an authorization URL, such as
	 * an API key: the id of that `open_url` request. The login waits for this
	 * answer, so a host must show the prompt while the `open_url` is still up.
	 */
	loginPromptFor?: string;
	/** Set on a login prompt whose answer may be left blank. */
	allowEmpty?: boolean;
	secret?: boolean;
} | {
	type: "extension_ui_request";
	id: string;
	method: "editor";
	title: string;
	prefill?: string;
	promptStyle?: boolean;
}
/** Emitted only after the host opts in with `set_ask_dialog`. */
 | {
	type: "extension_ui_request";
	id: string;
	method: "ask";
	questions: RpcAskDialogQuestion[];
	timeout?: number;
}
/** The whole form of one `ask` tool call. Emitted only after `set_ask_dialog` with `form: true`. */
 | {
	type: "extension_ui_request";
	id: string;
	method: "form";
	sections: RpcFormSection[];
	cards?: RpcSwipeCard[];
	declinable?: boolean;
	timeout?: number;
}
/** The whole HTML form of one `ui.formDialog` call (the `ask` tool or an extension); no opt-in is required. */
 | {
	type: "extension_ui_request";
	id: string;
	method: "form";
	html: string;
	declinable?: boolean;
	timeout?: number;
} | {
	type: "extension_ui_request";
	id: string;
	method: "cancel";
	targetId: string;
} | {
	type: "extension_ui_request";
	id: string;
	method: "setWorkingMessage";
	message?: string;
} | {
	type: "extension_ui_request";
	id: string;
	method: "setPanel";
	position: "header" | "footer";
	lines?: string[];
} | {
	type: "extension_ui_request";
	id: string;
	method: "notify";
	message: string;
	notifyType?: "info" | "warning" | "error";
} | {
	type: "extension_ui_request";
	id: string;
	method: "setStatus";
	statusKey: string;
	statusText: string | undefined;
} | {
	type: "extension_ui_request";
	id: string;
	method: "setWidget";
	widgetKey: string;
	widgetLines: string[] | undefined;
	widgetPlacement?: "aboveEditor" | "belowEditor";
} | {
	type: "extension_ui_request";
	id: string;
	method: "setTitle";
	title: string;
} | {
	type: "extension_ui_request";
	id: string;
	method: "set_editor_text";
	operation?: "insert" | "replace";
	sessionId?: string;
	text: string;
	images?: ImageContent[];
	audios?: AudioContent[];
	prepend?: boolean;
} | {
	type: "extension_ui_request";
	id: string;
	/**
	 * Answering with `cancelled: true` cancels the `login` or `mcp_reauth`
	 * that emitted it. omp closes a dialog the host has not answered
	 * (`cancel` frame) when that flow ends.
	 */
	method: "open_url";
	url: string;
	/**
	 * Short loopback URL that 302-redirects to {@link url}. When present,
	 * hosts SHOULD surface it as the copy target so terminal viewport
	 * truncation cannot corrupt OAuth query parameters on the full URL.
	 */
	launchUrl?: string;
	instructions?: string;
};
export interface RpcHostToolDefinition {
	name: string;
	label?: string;
	description: string;
	parameters: Record<string, unknown>;
	hidden?: boolean;
	/** How this host tool is presented when enabled; omission normalizes to `"discoverable"` at the adapter boundary. */
	loadMode?: ToolLoadMode;
	/** Whether this host tool can read `skill://` instruction content. */
	readsSkillUris?: boolean;
}
/** Emitted by the RPC server when it needs the host to execute a registered tool. */
export interface RpcHostToolCallRequest {
	type: "host_tool_call";
	id: string;
	toolCallId: string;
	toolName: string;
	arguments: Record<string, unknown>;
}
/** Emitted by the RPC server when a pending host tool call should be aborted. */
export interface RpcHostToolCancelRequest {
	type: "host_tool_cancel";
	id: string;
	targetId: string;
}
/** Sent by the host to stream partial tool updates back to the RPC server. */
export interface RpcHostToolUpdate {
	type: "host_tool_update";
	id: string;
	partialResult: AgentToolResult<unknown>;
}
/** Sent by the host to complete a pending tool call. */
export interface RpcHostToolResult {
	type: "host_tool_result";
	id: string;
	result: AgentToolResult<unknown>;
	isError?: boolean;
}
export interface RpcHostUriSchemeDefinition {
	/** URL scheme without trailing `://` (e.g. `db`, `notion`). */
	scheme: string;
	/** Optional human-readable description for logs/diagnostics. */
	description?: string;
	/** When true, the write tool is allowed to dispatch writes to this scheme. */
	writable?: boolean;
	/** When true, downstream callers suppress hashline anchors for resolved content. */
	immutable?: boolean;
}
export type RpcHostUriOperation = "read" | "write";
/** Emitted by the RPC server when it needs the host to satisfy a URI operation. */
export interface RpcHostUriRequest {
	type: "host_uri_request";
	id: string;
	operation: RpcHostUriOperation;
	url: string;
	/** Present for write operations. */
	content?: string;
}
/** Emitted by the RPC server when a pending URI request should be aborted. */
export interface RpcHostUriCancelRequest {
	type: "host_uri_cancel";
	id: string;
	targetId: string;
}
/** Sent by the host to complete a pending URI request. */
export interface RpcHostUriResult {
	type: "host_uri_result";
	id: string;
	/**
	 * Required for successful `read` results. Ignored for `write` success.
	 * Set on errors when a textual explanation accompanies `isError`.
	 */
	content?: string;
	/** Defaults to `text/plain` when omitted. */
	contentType?: "text/markdown" | "application/json" | "text/plain";
	/** Optional resolution notes propagated to the read tool. */
	notes?: string[];
	/** Overrides the scheme-level `immutable` flag for this single resolution. */
	immutable?: boolean;
	/** When true, surface the result content as an error to the caller. */
	isError?: boolean;
	/** Optional error message; preferred over `content` for error surfacing. */
	error?: string;
}
/** Response to an extension UI request */
export type RpcExtensionUIResponse = {
	type: "extension_ui_response";
	id: string;
	actionId: string;
} | {
	type: "extension_ui_response";
	id: string;
	value: string;
} | {
	type: "extension_ui_response";
	id: string;
	confirmed: boolean;
} | {
	type: "extension_ui_response";
	id: string;
	askDialog: ExtensionAskDialogResult;
} | {
	type: "extension_ui_response";
	id: string;
	cancelled: true;
	timedOut?: boolean;
}
/** Explicit decline for a declinable `form` dialog (e.g. MCP form elicitation). */
 | {
	type: "extension_ui_response";
	id: string;
	declined: true;
}
/** Answers to a `form` request by control name: a string, or a string array for a multi-choice field. */
 | {
	type: "extension_ui_response";
	id: string;
	formData: Record<string, unknown>;
}
/** Answers to an `ask` request, one per question in request order. */
 | {
	type: "extension_ui_response";
	id: string;
	answers: Array<{
		id: string;
		selectedOptions: string[];
		customInput?: string;
	}>;
}
/** Submitted data of a `form` request, by control `name`; validated against the form. */
 | {
	type: "extension_ui_response";
	id: string;
	data: Record<string, unknown>;
};
export type RpcCommandType = RpcCommand["type"];

declare namespace procmgr {
	export { ShellConfig, ShellConfigOptions, __resetShellConfigCacheForTests, getShellArgs, getShellConfig, isCmdShell, isExecutable, isPosixShell, isPowerShell, refreshShellConfigCache, resolveBasicShell, resolveWindowsShell };
}

export {};
