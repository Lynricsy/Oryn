// pdf.js 的 legacy 构建自带 core-js 垫片，但没有补下面两个接口（都是 Safari 17.4 才有），iOS 16.4–17.3 上 PDF 打不开。
// 主线程由 PdfView.tsx 引入；worker 是原样发布的第三方文件，vite.config.ts 把本文件的内容接在它前面。
// 所以这里只写不带 import / export 的普通脚本。原生有的不动。
if (typeof Promise.withResolvers !== "function")
	Promise.withResolvers = () => {
		let resolve;
		let reject;
		const promise = new Promise((res, rej) => {
			resolve = res;
			reject = rej;
		});
		return { promise, resolve, reject };
	};

// 原生会让原来的 buffer 失效；pdf.js 取走结果后不再用原来的，这里只复制
if (typeof ArrayBuffer.prototype.transferToFixedLength !== "function")
	ArrayBuffer.prototype.transferToFixedLength = function (
		length = this.byteLength,
	) {
		const out = new Uint8Array(length);
		out.set(new Uint8Array(this, 0, Math.min(length, this.byteLength)));
		return out.buffer;
	};
