/**
 * 用 WebGL 画：每个部件是一张贴图，铺在网格上弯曲。整页共用一个画布，画完一个角色就拷到它自己的画布上，
 * 台上人再多也只占一个 WebGL 上下文（浏览器一般只给 16 个）。
 */
import { STAGE } from "../format";
import { type LayeredPack, VIEW } from "./format";
import { LIP_PART, type Lips } from "./lips";
import type { Images } from "./load";
import { meshOf, type Paint, partOf } from "./scene";

const VERTEX = `#version 300 es
in vec2 at;in vec2 uv;in vec2 clip;uniform vec4 view;out vec2 vUv;out vec2 vClip;out float vY;
void main(){vUv=uv;vClip=clip;vY=at.y;gl_Position=vec4((at.x-view.x)/view.z*2.-1.,1.-(at.y-view.y)/view.w*2.,0.,1.);}`;
// 贴图缩小时偏清楚一级；台面以下裁掉；瞳孔只画在眼白里
const FRAGMENT = `#version 300 es
precision highp float;in vec2 vUv;in vec2 vClip;in float vY;uniform sampler2D art;uniform sampler2D mask;uniform float alpha;uniform float masked;uniform float desk;out vec4 color;
void main(){vec4 c=texture(art,vUv,-.6);if(masked>.5){vec2 z=step(vec2(0.),vClip)*step(vClip,vec2(1.));c*=texture(mask,vClip).a*z.x*z.y;}color=c*alpha*(1.-smoothstep(desk-.25,desk+.25,vY));}`;
/** 每个顶点：位置、贴图坐标、遮罩坐标。 */
const STRIDE = 6;
const NEVER = 1e4;

export class GlSurface {
	private static shared: GlSurface | null | undefined;
	/** 拿不到 WebGL2 时是 null。 */
	static get(): GlSurface | null {
		if (GlSurface.shared === undefined || GlSurface.shared?.lost) {
			const canvas = document.createElement("canvas");
			const gl = canvas.getContext("webgl2", {
				alpha: true,
				premultipliedAlpha: true,
				antialias: false,
			});
			GlSurface.shared = gl ? new GlSurface(canvas, gl) : null;
		}
		return GlSurface.shared;
	}

	lost = false;
	private readonly uniform: Record<
		"view" | "art" | "mask" | "alpha" | "masked" | "desk",
		WebGLUniformLocation | null
	>;
	private readonly textures = new Map<
		HTMLImageElement,
		{ texture: WebGLTexture; users: number }
	>();
	/** 唇线的贴图：谁要画就换成谁的。 */
	private mouth: { texture: WebGLTexture; of: Lips; drawn: number } | undefined;
	private readonly meshes = new Map<
		string,
		{ index: WebGLBuffer; count: number; data: Float32Array }
	>();

	private readonly canvas: HTMLCanvasElement;
	private readonly gl: WebGL2RenderingContext;

	private constructor(canvas: HTMLCanvasElement, gl: WebGL2RenderingContext) {
		this.canvas = canvas;
		this.gl = gl;
		canvas.addEventListener("webglcontextlost", () => {
			// 贴图跟着上下文一起没了，别再攥着图片
			this.lost = true;
			this.textures.clear();
			this.meshes.clear();
		});
		const program = gl.createProgram();
		for (const [type, source] of [
			[gl.VERTEX_SHADER, VERTEX],
			[gl.FRAGMENT_SHADER, FRAGMENT],
		] as const) {
			const shader = gl.createShader(type);
			if (!shader) continue;
			gl.shaderSource(shader, source);
			gl.compileShader(shader);
			gl.attachShader(program, shader);
		}
		gl.linkProgram(program);
		// biome-ignore lint/correctness/useHookAtTopLevel: 这是 WebGL 的 useProgram，不是 React 的 hook
		gl.useProgram(program);
		const at = (name: string) => gl.getUniformLocation(program, name);
		this.uniform = {
			view: at("view"),
			art: at("art"),
			mask: at("mask"),
			alpha: at("alpha"),
			masked: at("masked"),
			desk: at("desk"),
		};
		gl.uniform1i(this.uniform.art, 0);
		gl.uniform1i(this.uniform.mask, 1);
		gl.uniform4f(this.uniform.view, VIEW.x, VIEW.y, VIEW.width, VIEW.height);
		gl.enable(gl.BLEND);
		gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
		gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true);
		gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
		for (const [i, name] of ["at", "uv", "clip"].entries()) {
			const place = gl.getAttribLocation(program, name);
			gl.enableVertexAttribArray(place);
			gl.vertexAttribPointer(place, 2, gl.FLOAT, false, STRIDE * 4, i * 8);
		}
	}

	/** 把图片送上显卡；同一张只送一次，都不用了才删。 */
	keep(images: Images): void {
		if (this.lost) return;
		for (const image of images.values()) {
			const known = this.textures.get(image);
			if (known) {
				known.users++;
				continue;
			}
			const texture = this.newTexture();
			this.fill(image);
			this.textures.set(image, { texture, users: 1 });
		}
	}
	private newTexture(): WebGLTexture {
		const { gl } = this;
		const texture = gl.createTexture();
		gl.bindTexture(gl.TEXTURE_2D, texture);
		gl.texParameteri(
			gl.TEXTURE_2D,
			gl.TEXTURE_MIN_FILTER,
			gl.LINEAR_MIPMAP_LINEAR,
		);
		gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
		gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
		return texture;
	}
	/** 把图片放进现在绑着的贴图。 */
	private fill(image: HTMLImageElement | HTMLCanvasElement): void {
		const { gl } = this;
		gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, image);
		gl.generateMipmap(gl.TEXTURE_2D);
	}
	drop(images: Images): void {
		for (const image of images.values()) {
			const known = this.textures.get(image);
			if (!known || --known.users > 0) continue;
			this.gl.deleteTexture(known.texture);
			this.textures.delete(image);
		}
	}

	/** 画一帧到 `target`，填满它。 */
	draw(
		target: CanvasRenderingContext2D,
		pack: LayeredPack,
		images: Images,
		scene: (paint: Paint) => void,
	): void {
		const { gl, canvas } = this;
		const { width, height } = target.canvas;
		if (canvas.width < width) canvas.width = width;
		if (canvas.height < height) canvas.height = height;
		gl.viewport(0, canvas.height - height, width, height);
		gl.clearColor(0, 0, 0, 0);
		gl.clear(gl.COLOR_BUFFER_BIT);
		scene((id, warp, { alpha = 1, free = false, within, lips } = {}) => {
			const part = lips ? LIP_PART : partOf(pack, id);
			const texture = lips ? this.lipsOf(lips) : this.textureOf(images, id);
			if (!part || !texture || alpha < 0.01) return;
			const [cols, rows] = meshOf(part);
			const { index, count, data } = this.mesh(cols, rows);
			const [x0, y0, w, h] = part.box;
			let n = 0;
			for (let j = 0; j <= rows; j++)
				for (let i = 0; i <= cols; i++) {
					const x = x0 + (i / cols) * w;
					const y = y0 + (j / rows) * h;
					const to = warp(x, y);
					const over = within?.uv(x, y);
					data[n++] = to[0];
					data[n++] = to[1];
					data[n++] = i / cols;
					data[n++] = j / rows;
					data[n++] = over?.[0] ?? 0;
					data[n++] = over?.[1] ?? 0;
				}
			if (within) {
				gl.activeTexture(gl.TEXTURE1);
				gl.bindTexture(gl.TEXTURE_2D, this.textureOf(images, within.part));
			}
			gl.activeTexture(gl.TEXTURE0);
			gl.bindTexture(gl.TEXTURE_2D, texture);
			gl.uniform1f(this.uniform.masked, within ? 1 : 0);
			gl.uniform1f(this.uniform.alpha, alpha);
			gl.uniform1f(this.uniform.desk, free ? NEVER : STAGE.table + 0.3);
			gl.bufferData(gl.ARRAY_BUFFER, data, gl.STREAM_DRAW);
			gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, index);
			gl.drawElements(gl.TRIANGLES, count, gl.UNSIGNED_SHORT, 0);
		});
		target.clearRect(0, 0, width, height);
		target.drawImage(canvas, 0, 0, width, height, 0, 0, width, height);
	}

	private lipsOf(lips: Lips): WebGLTexture {
		const drawn = lips.refresh();
		const { mouth } = this;
		if (mouth?.of === lips && mouth.drawn === drawn) return mouth.texture;
		const texture = mouth?.texture ?? this.newTexture();
		this.gl.bindTexture(this.gl.TEXTURE_2D, texture);
		this.fill(lips.canvas);
		this.mouth = { texture, of: lips, drawn };
		return texture;
	}

	private textureOf(images: Images, id: string): WebGLTexture | null {
		const image = images.get(id);
		return (image && this.textures.get(image)?.texture) ?? null;
	}

	/** 网格的三角形只跟列数行数有关，存着反复用。 */
	private mesh(cols: number, rows: number) {
		const key = `${cols}x${rows}`;
		let made = this.meshes.get(key);
		if (!made) {
			const { gl } = this;
			const list: number[] = [];
			for (let j = 0; j < rows; j++)
				for (let i = 0; i < cols; i++) {
					const a = j * (cols + 1) + i;
					const b = a + cols + 1;
					list.push(a, a + 1, b, a + 1, b + 1, b);
				}
			const index = gl.createBuffer();
			gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, index);
			gl.bufferData(
				gl.ELEMENT_ARRAY_BUFFER,
				new Uint16Array(list),
				gl.STATIC_DRAW,
			);
			made = {
				index,
				count: list.length,
				data: new Float32Array((cols + 1) * (rows + 1) * STRIDE),
			};
			this.meshes.set(key, made);
		}
		return made;
	}
}
