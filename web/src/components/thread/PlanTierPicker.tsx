/**
 * 计划提案的执行档位（omp TUI 的「continue with」）：用 role 体系表达「交给谁执行」。
 *
 * 触发器是一枚染了所选 role 角色色的胶囊：role 头像（右下角是该档显式配置的思考级别）、role 名、所用模型；
 * 点开是锚在胶囊上的弹层，每档一行（头像 + 级别角标、role 名、完整模型名与厂商 logo），选中行同样染角色色。
 * role 再多也只占一枚胶囊的位置，列表在弹层里滚动；窄屏弹层夹在视口内、放不下时自动翻面。
 *
 * 头像、色相、显示名与 Ctrl+P 轨道 / 回合头同源：色相按 cycleOrder 位置取色板（跳过与强调色相近的），
 * 不在 cycleOrder 里的用内置固定色或名字哈希；显示名取 role 配置里的名字（用户改过名就原样显示）。
 * 键盘：打开后焦点在选中行，↑↓ 移动，↵ / 空格选中，Esc 关闭并回到胶囊。
 */
import {
	type CSSProperties,
	type KeyboardEvent,
	type ReactNode,
	useCallback,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import { BUILTIN_ROLE_NAMES, roleHue } from "../../lib/model-roles";
import { roleLabel } from "../../lib/role-label";
import type { RpcPlanProposalFrame } from "../../omp/types";
import { agentQueryable, useThread } from "../../state/stores";
import type { RailSlot } from "../composer/RoleRail";
import { useRoleAvatar, useRoleView } from "../composer/RoleTrack";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Popover, PopoverLabel } from "../ui/PickerPopover";
import { CornerLevel } from "../ui/ThinkingDial";

type PlanTier = NonNullable<RpcPlanProposalFrame["tiers"]>[number];

/** 一档在界面上需要的全部：显示名、色相、头像、模型短名。 */
interface TierView {
	tier: PlanTier;
	role: string;
	hue: string;
	face: RailSlot["avatar"];
	model: string;
}

function TierFace({ v, size }: { v: TierView; size: number }): ReactNode {
	return (
		<span className="relative inline-flex shrink-0">
			<IdentityAvatar
				identity={v.face.identity}
				of={v.face.of}
				glyph={v.face.glyph}
				size={size}
				shape="circle"
			/>
			{v.tier.thinkingLevel && <CornerLevel level={v.tier.thinkingLevel} />}
		</span>
	);
}

export function PlanTierPicker({
	threadId,
	tiers,
	value,
	onChange,
	disabled,
}: {
	threadId: string;
	tiers: readonly PlanTier[];
	value: string;
	onChange: (role: string) => void;
	disabled?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const listId = useId();
	const [open, setOpen] = useState(false);
	const close = useCallback(() => setOpen(false), []);
	// 弹层在 mousedown 就把胶囊当外点关掉了：按下时记住当时开没开，随后的 click 据此切换，再点胶囊才能收起
	const openAtDown = useRef<boolean | undefined>(undefined);
	const queryable = useThread(threadId, agentQueryable);
	// 与模型对话框同一份角色视图（共用缓存）：cycleOrder 定色相，role 配置给显示名
	const view = useRoleView(threadId, queryable, true);
	const avatar = useRoleAvatar();
	const views = useMemo<TierView[]>(() => {
		const names = new Map(
			[...view.cycle, ...view.others, ...view.more].map((s) => [
				s.id,
				roleLabel(s),
			]),
		);
		return tiers.map((tier) => ({
			tier,
			role:
				names.get(tier.role) ??
				roleLabel({
					id: tier.role,
					name: Object.hasOwn(BUILTIN_ROLE_NAMES, tier.role)
						? BUILTIN_ROLE_NAMES[tier.role as keyof typeof BUILTIN_ROLE_NAMES]
						: tier.role,
				}),
			hue: roleHue(
				tier.role,
				view.cycle.findIndex((s) => s.id === tier.role),
				view.accent,
			),
			face: avatar(tier.role),
			model: shortModelName(tier.name, modelBrand(tier.model, tier.provider)),
		}));
	}, [tiers, view.cycle, view.others, view.more, view.accent, avatar]);
	const current = views.find((v) => v.tier.role === value) ?? views[0];
	if (!current) return null;
	const label = t("plan.continueWith");
	const pick = (role: string) => {
		onChange(role);
		setOpen(false);
	};
	// 列表里 ↑↓ 在行间移动焦点（首尾循环）
	const onListKey = (e: KeyboardEvent<HTMLDivElement>) => {
		if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
		e.preventDefault();
		const rows = [
			...e.currentTarget.querySelectorAll<HTMLElement>("[role=option]"),
		];
		const at = rows.indexOf(document.activeElement as HTMLElement);
		const step = e.key === "ArrowDown" ? 1 : -1;
		rows[(at + step + rows.length) % rows.length]?.focus();
	};
	return (
		<span className="relative inline-flex min-w-0 max-w-full">
			<button
				type="button"
				aria-haspopup="listbox"
				aria-expanded={open}
				aria-controls={open ? listId : undefined}
				aria-label={`${label}：${current.role} · ${current.tier.name}`}
				title={`${current.role} · ${current.tier.name}`}
				disabled={disabled}
				data-role={current.tier.role}
				style={{ "--role-h": current.hue } as CSSProperties}
				onMouseDown={() => {
					openAtDown.current = open;
				}}
				onClick={() => {
					const was = openAtDown.current ?? open;
					openAtDown.current = undefined;
					setOpen(!was);
				}}
				onKeyDown={(e) => {
					if ((e.key === "ArrowDown" || e.key === "ArrowUp") && !open) {
						e.preventDefault();
						setOpen(true);
					}
				}}
				className="role-tone inline-flex h-8 min-w-0 max-w-full items-center gap-2 rounded-full bg-[var(--role-fill)] py-1 pr-2 pl-1 text-[var(--role-ink)] text-xs ring-1 ring-[var(--role-line)] transition-[box-shadow,scale,opacity] duration-150 ease-out hover:shadow-xs active:scale-[0.98] disabled:opacity-50"
			>
				<TierFace v={current} size={22} />
				<span className="shrink-0 font-semibold">{current.role}</span>
				<span aria-hidden className="h-3 w-px shrink-0 bg-current/25" />
				<span className="inline-flex min-w-0 items-center gap-1">
					<ModelLogo
						model={current.tier.model}
						provider={current.tier.provider}
						size={12}
						className="shrink-0"
					/>
					<span className="truncate">{current.model}</span>
				</span>
				<Icon
					name="caretUpDown"
					size={12}
					aria-hidden
					className="shrink-0 opacity-70"
				/>
			</button>
			{open && (
				<Popover
					side="top"
					align="end"
					onClose={close}
					className="w-72"
					maxHeight={320}
				>
					<PopoverLabel>{label}</PopoverLabel>
					<div
						id={listId}
						role="listbox"
						aria-label={label}
						tabIndex={-1}
						className="flex flex-col gap-0.5"
						onKeyDown={onListKey}
					>
						{views.map((v) => {
							const on = v === current;
							return (
								<button
									key={v.tier.role}
									type="button"
									role="option"
									aria-selected={on}
									data-role={v.tier.role}
									// 打开时焦点落在选中行（↑↓ 从这里开始）
									// biome-ignore lint/a11y/noAutofocus: 弹层打开即把焦点交给选中项
									autoFocus={on}
									style={{ "--role-h": v.hue } as CSSProperties}
									onClick={() => pick(v.tier.role)}
									className={`role-tone flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors duration-150 focus-visible:outline-offset-[-2px] ${
										on
											? "bg-[var(--role-fill)] text-[var(--role-ink)]"
											: "text-fg hover:bg-hover"
									}`}
								>
									<TierFace v={v} size={24} />
									<span className="flex min-w-0 flex-1 flex-col">
										<span
											className={`truncate text-sm ${on ? "font-semibold" : "font-medium"}`}
										>
											{v.role}
										</span>
										<span
											className={`inline-flex min-w-0 items-center gap-1 text-xs ${on ? "" : "text-faint"}`}
										>
											<ModelLogo
												model={v.tier.model}
												provider={v.tier.provider}
												size={11}
												className="shrink-0"
											/>
											<span className="truncate">{v.tier.name}</span>
										</span>
									</span>
									{on && (
										<Icon
											name="check"
											size={14}
											weight="bold"
											aria-hidden
											className="shrink-0"
										/>
									)}
								</button>
							);
						})}
					</div>
				</Popover>
			)}
		</span>
	);
}
