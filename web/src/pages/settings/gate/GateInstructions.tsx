/**
 * 守门人设置 → 允许说明 / 禁止说明（M42）。两类都是逐条增删即保存（在服务端最新的列表上增删），每条 ≤500 字、各 ≤50 条。
 * - 允许说明：每条显示添加时间、绑定的定时（经定时查询取名字；只对该定时触发的回合生效）与有效期，可改有效期或删除；
 *   新加的可选有效天数（`expiresAt` = 现在 + N 天，缺省不过期）。
 * - 禁止说明：命中即先问主人，不是硬禁（硬禁用工具表的「禁用」）。
 * 400 的字段错误（`allowInstructions[i]` / `blockInstructions[i]`）落到那一条所在的行；新加的那条不在列表里时落到输入框下。
 */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	GATE_ITEM_MAX,
	GATE_LIST_MAX,
	type GateAllowInstruction,
} from "../../../api/gate-queries";
import { useSchedules } from "../../../api/schedule-queries";
import { GroupNote } from "../../../components/settings/agent-config-ui";
import {
	Button,
	IconButton,
	Select,
	TextArea,
} from "../../../components/ui/primitives";
import {
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../../components/ui/workbench";
import { clearSent } from "../../../lib/dialog-draft";
import { formatDateTime } from "../../../lib/format";
import { useUnsaved } from "../../../lib/leave-page";
import { FieldMessage, type GateEditor } from "./gate-ui";

const DAY = 86_400_000;
/** 有效期选项：不过期或 N 天。 */
const EXPIRY = ["never", "1", "7", "30", "90"] as const;
type Expiry = (typeof EXPIRY)[number];

/** 服务端按「说明 + 绑定的定时」去重，列表在别处变过时据此找到同一条。 */
const isSame = (a: GateAllowInstruction, b: GateAllowInstruction) =>
	a.text === b.text && a.scheduleId === b.scheduleId;

/** 选项对应的 `expiresAt`（不过期为 undefined）。 */
function expiresAtOf(e: Expiry): number | undefined {
	return e === "never" ? undefined : Date.now() + Number(e) * DAY;
}

export function GateInstructions({
	editor,
	kind,
}: {
	editor: GateEditor;
	kind: "allow" | "block";
}): ReactNode {
	const { t } = useTranslation();
	const { current, busy, save, fieldError, submitted } = editor;
	const schedules = useSchedules({}, kind === "allow");
	const [text, setText] = useState("");
	const [expiry, setExpiry] = useState<Expiry>("never");
	useUnsaved(text.trim() !== "", true);
	const field = kind === "allow" ? "allowInstructions" : "blockInstructions";
	const texts =
		kind === "allow"
			? current.allowInstructions.map((a) => a.text)
			: current.blockInstructions;
	const count = texts.length;
	const len = [...text.trim()].length;
	const tooLong = len > GATE_ITEM_MAX;
	const full = count >= GATE_LIST_MAX;

	// 字段错误：下标指向提交的那份列表；那一条还在当前列表里时落到它的行，否则（新加的、整表的错误）落到输入框下
	let errorText: string | null = null;
	let errorRow = -1;
	if (fieldError?.field === field) {
		errorText = t("gateSettings.fieldError", { detail: fieldError.detail });
		if (fieldError.index !== undefined && submitted) {
			const at =
				kind === "allow"
					? submitted.allowInstructions[fieldError.index]?.text
					: submitted.blockInstructions[fieldError.index];
			errorRow = at === undefined ? -1 : texts.indexOf(at);
		}
	}

	const add = () => {
		const v = text.trim();
		if (!v) return;
		const done = () => {
			setText(clearSent(text, ""));
			setExpiry(clearSent(expiry, "never"));
		};
		if (kind === "allow") {
			const exp = expiresAtOf(expiry);
			save(
				"allow",
				(latest) => ({
					allowInstructions: [
						...latest.allowInstructions,
						{ text: v, createdAt: 0, ...(exp ? { expiresAt: exp } : {}) },
					],
				}),
				done,
			);
		} else {
			save(
				"block",
				(latest) => ({ blockInstructions: [...latest.blockInstructions, v] }),
				done,
			);
		}
	};
	const remove = (text: string, item: GateAllowInstruction | undefined) =>
		item
			? save("allow", (latest) => ({
					allowInstructions: latest.allowInstructions.filter(
						(a) => !isSame(a, item),
					),
				}))
			: save("block", (latest) => ({
					blockInstructions: latest.blockInstructions.filter((v) => v !== text),
				}));
	const setRowExpiry = (item: GateAllowInstruction, e: Expiry) => {
		const exp = expiresAtOf(e);
		save("allow", (latest) => ({
			allowInstructions: latest.allowInstructions.map((a) => {
				if (!isSame(a, item)) return a;
				const { expiresAt: _, ...rest } = a;
				return exp ? { ...rest, expiresAt: exp } : rest;
			}),
		}));
	};

	const allowMeta = (a: GateAllowInstruction) => {
		const scheduleId = a.scheduleId;
		return [
			t("gateSettings.allow.created", { at: formatDateTime(a.createdAt) }),
			scheduleId
				? t("gateSettings.allow.schedule", {
						name:
							schedules.data?.schedules.find((s) => s.id === scheduleId)
								?.name ?? scheduleId,
					})
				: t("gateSettings.allow.global"),
			!a.expiresAt
				? t("gateSettings.allow.noExpiry")
				: a.expiresAt <= Date.now()
					? t("gateSettings.allow.expired")
					: t("gateSettings.allow.expires", {
							at: formatDateTime(a.expiresAt),
						}),
		].join(" · ");
	};

	return (
		<Group
			id={`gate-${kind}`}
			title={t(`gateSettings.${kind}.title`)}
			meta={
				<span className="tabular-nums">
					{count} / {GATE_LIST_MAX}
				</span>
			}
		>
			<div data-gate-list={kind} className="contents">
				{count > 0 && (
					<GroupList>
						{texts.map((v, i) => {
							const a =
								kind === "allow" ? current.allowInstructions[i] : undefined;
							return (
								<GroupRow
									key={`${a?.scheduleId ?? ""}:${v}`}
									icon={kind === "allow" ? "checkCircle" : "xCircle"}
									title={
										<span
											data-gate-instruction={i}
											className="min-w-0 whitespace-pre-wrap break-words font-normal"
										>
											{v}
										</span>
									}
									meta={a ? <span>{allowMeta(a)}</span> : undefined}
									trailing={
										<>
											{a && (
												<Select<Expiry | "keep">
													size="sm"
													className="w-28"
													aria-label={t("gateSettings.allow.expiryLabel")}
													value="keep"
													disabled={busy}
													options={[
														{
															value: "keep",
															label: t("gateSettings.allow.expiryKeep"),
														},
														...EXPIRY.map((e) => ({
															value: e,
															label: t(`gateSettings.allow.expiry.${e}`),
														})),
													]}
													onChange={(e) => {
														if (e !== "keep") setRowExpiry(a, e);
													}}
												/>
											)}
											<IconButton
												icon="trash"
												box="sm"
												pending={busy}
												label={t("gateSettings.removeNamed", { text: v })}
												onClick={() => remove(v, a)}
											/>
										</>
									}
								>
									{errorRow === i && errorText && (
										<FieldMessage>{errorText}</FieldMessage>
									)}
								</GroupRow>
							);
						})}
					</GroupList>
				)}
				<GroupPanel>
					<TextArea
						mono={false}
						rows={2}
						data-gate-add={kind}
						data-draft-kept=""
						aria-label={t(`gateSettings.${kind}.add`)}
						aria-invalid={tooLong || (errorRow < 0 && !!errorText) || undefined}
						placeholder={t(`gateSettings.${kind}.placeholder`)}
						disabled={busy || full}
						value={text}
						onChange={(e) => setText(e.target.value)}
					/>
					<div className="flex flex-wrap items-center justify-between gap-2">
						<span className="min-w-0 text-xs">
							{tooLong ? (
								<FieldMessage>
									{t("gateSettings.itemTooLong", { max: GATE_ITEM_MAX })}
								</FieldMessage>
							) : full ? (
								<span className="text-faint">
									{t("gateSettings.tooMany", { max: GATE_LIST_MAX })}
								</span>
							) : errorRow < 0 && errorText ? (
								<FieldMessage>{errorText}</FieldMessage>
							) : null}
						</span>
						<span className="ml-auto flex items-center gap-2">
							<span
								className={`text-xs tabular-nums ${tooLong ? "text-err" : "text-faint"}`}
							>
								{len} / {GATE_ITEM_MAX}
							</span>
							{kind === "allow" && (
								<Select<Expiry>
									size="sm"
									className="w-28"
									aria-label={t("gateSettings.allow.expiryLabel")}
									value={expiry}
									disabled={busy || full}
									options={EXPIRY.map((e) => ({
										value: e,
										label: t(`gateSettings.allow.expiry.${e}`),
									}))}
									onChange={setExpiry}
								/>
							)}
							<Button
								size="sm"
								variant="primary"
								data-gate-add-button={kind}
								pending={busy}
								disabled={full || tooLong || len === 0}
								onClick={add}
							>
								{t(`gateSettings.${kind}.addButton`)}
							</Button>
						</span>
					</div>
				</GroupPanel>
			</div>
			{kind === "allow" && (
				<GroupNote>{t("gateSettings.allow.hint")}</GroupNote>
			)}
			{editor.areaError(kind)}
		</Group>
	);
}
