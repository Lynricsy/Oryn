/**
 * 新增 / 编辑浏览器出口代理（M36）：名字 + 上游 URL（`http|https|socks5h://[user:pass@]host:port`）。
 * URL 输入框里的密码段用掩码显示（实际值另存，编辑按显示串与新串的差异映射回实际值）。
 * 编辑时响应里从来没有凭据：URL 不写 userinfo 即保留原凭据，另有「清除凭据」；改了什么发什么。保存成功后由调用方自动测试一次。
 */
import {
	type ReactNode,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	useCreateBrowserProxy,
	useUpdateBrowserProxy,
} from "../../api/queries";
import { validProfileName } from "../../components/desktop/ProfileCreateDialog";
import {
	Button,
	Checkbox,
	Dialog,
	ErrorText,
	FIELD,
	TextInput,
} from "../../components/ui/primitives";
import { FormField } from "../../components/ui/workbench";
import { useDialogDraft } from "../../lib/dialog-draft";

type Proxy = Schemas["BrowserProxy"];

const MASK = "•";

/** URL 里密码段的位置 `[起, 止)`（`scheme://user:pass@…` 的 `pass`）；没有密码时返回 null。 */
export function passwordRange(url: string): [number, number] | null {
	const i = url.indexOf("://");
	if (i < 0) return null;
	const start = i + 3;
	const at = url.lastIndexOf("@");
	if (at < start) return null;
	const colon = url.indexOf(":", start);
	if (colon < 0 || colon > at) return null;
	return [colon + 1, at];
}

/** URL 是否带 userinfo（`user[:pass]@`）。 */
export function hasUserinfo(url: string): boolean {
	const i = url.indexOf("://");
	return i >= 0 && url.lastIndexOf("@") >= i + 3;
}

/** 显示串：密码段按 UTF-16 单元逐个换成掩码，长度与原串相同（编辑映射依赖这一点）。 */
export function maskPassword(url: string): string {
	const r = passwordRange(url);
	if (!r) return url;
	return url.slice(0, r[0]) + MASK.repeat(r[1] - r[0]) + url.slice(r[1]);
}

/**
 * 把对显示串的一次编辑（输入、删除、粘贴、替换选区都是一段连续改动）映射回实际值。
 * 掩码是一串相同的字符，只比公共前后缀分不清删的是其中哪一个，所以以编辑后的光标为界：
 * 光标之后是未改动的后缀，之前与原串的公共前缀之后是新输入的文字。拿不到光标时退回只比前后缀。
 */
export function applyMaskedEdit(
	real: string,
	shown: string,
	next: string,
	caret: number | null,
): string {
	const max = Math.min(shown.length, next.length);
	let s = 0;
	if (caret !== null) s = Math.min(next.length - caret, shown.length);
	else
		while (s < max && shown[shown.length - 1 - s] === next[next.length - 1 - s])
			s++;
	const end = next.length - s;
	let p = 0;
	while (p < Math.min(end, shown.length - s) && shown[p] === next[p]) p++;
	return real.slice(0, p) + next.slice(p, end) + real.slice(real.length - s);
}

/** 密码段掩码显示的 URL 输入框；光标位置在重新掩码后恢复。 */
function MaskedUrlInput({
	value,
	onChange,
	...rest
}: {
	value: string;
	onChange: (v: string) => void;
	id: string;
	"aria-labelledby": string;
	"aria-describedby"?: string;
	placeholder?: string;
}): ReactNode {
	const ref = useRef<HTMLInputElement>(null);
	const caret = useRef<number | null>(null);
	const shown = maskPassword(value);
	useLayoutEffect(() => {
		const el = ref.current;
		if (el && caret.current !== null && document.activeElement === el)
			el.setSelectionRange(caret.current, caret.current);
		caret.current = null;
	});
	return (
		<input
			{...rest}
			ref={ref}
			type="text"
			inputMode="url"
			autoComplete="off"
			autoCapitalize="off"
			spellCheck={false}
			maxLength={2048}
			className={`${FIELD} py-[7px] font-mono text-[13px]! leading-5`}
			value={shown}
			onChange={(e) => {
				caret.current = e.target.selectionStart;
				onChange(applyMaskedEdit(value, shown, e.target.value, caret.current));
			}}
		/>
	);
}

export function ProxyEditDialog({
	proxy,
	onClose,
	onSaved,
}: {
	/** 缺省 = 新增 */
	proxy?: Proxy;
	onClose: () => void;
	onSaved: (proxy: Proxy) => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const create = useCreateBrowserProxy();
	const update = useUpdateBrowserProxy();
	const [name, setName] = useState(proxy?.name ?? "");
	const [url, setUrl] = useState(proxy?.url ?? "");
	const [clear, setClear] = useState(false);
	const draft = { name, url, clear };
	const [opened] = useState(draft);
	const { dirty, leave } = useDialogDraft(draft, opened, onClose);
	const pending = create.isPending || update.isPending;
	const withAuth = hasUserinfo(url.trim());
	const valid = validProfileName(name) && url.trim().length > 0;
	const done = (p: Proxy) => {
		onClose();
		onSaved(p);
	};
	const submit = () => {
		if (!valid || pending) return;
		const nextName = name.trim();
		const nextUrl = url.trim();
		if (!proxy) {
			create.mutate({ name: nextName, url: nextUrl }, { onSuccess: done });
			return;
		}
		const patch: Schemas["BrowserProxyPatch"] = {};
		if (nextName !== proxy.name) patch.name = nextName;
		if (nextUrl !== proxy.url) patch.url = nextUrl;
		// URL 带新凭据时就是替换，不再同时清除（服务端会拒绝两者同时出现）
		if (clear && !withAuth) patch.clearCredentials = true;
		if (Object.keys(patch).length === 0) {
			onClose();
			return;
		}
		update.mutate({ id: proxy.id, patch }, { onSuccess: done });
	};
	return (
		<Dialog
			open
			unsaved={dirty || pending}
			onClose={leave}
			title={
				proxy
					? t("browserProfiles.proxy.editTitle")
					: t("browserProfiles.proxy.newTitle")
			}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={pending}
						disabled={!valid}
					>
						{proxy ? t("common.save") : t("common.create")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				data-testid="proxy-edit"
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<FormField label={t("browserProfiles.proxy.name")}>
					{(p) => (
						<TextInput
							{...p}
							autoFocus
							maxLength={40}
							placeholder={t("browserProfiles.proxy.namePlaceholder")}
							value={name}
							onChange={(e) => setName(e.target.value)}
						/>
					)}
				</FormField>
				<div className="flex flex-col gap-1.5">
					<FormField label={t("browserProfiles.proxy.url")}>
						{(p) => (
							<MaskedUrlInput
								{...p}
								placeholder="socks5h://user:pass@proxy.example.com:1080"
								value={url}
								onChange={setUrl}
							/>
						)}
					</FormField>
					<p className="text-faint text-xs leading-normal">
						{proxy?.hasCredentials
							? t("browserProfiles.proxy.urlKeepHint")
							: t("browserProfiles.proxy.urlHint")}
					</p>
				</div>
				{proxy?.hasCredentials && (
					// biome-ignore lint/a11y/noLabelWithoutControl: Checkbox 内部是原生 input
					<label className="inline-flex items-center gap-2 text-sm has-disabled:text-faint">
						<Checkbox
							checked={clear && !withAuth}
							disabled={withAuth}
							onChange={(e) => setClear(e.target.checked)}
						/>
						{t("browserProfiles.proxy.clearCredentials")}
					</label>
				)}
				<ErrorText error={create.error ?? update.error} />
			</form>
		</Dialog>
	);
}
