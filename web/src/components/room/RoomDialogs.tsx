/**
 * 选房间成员与新建房间（M46）。
 * - `BotPicker`：未归档的 Bot（主 Bot 在前），可搜索（名字、头衔）；勾满 6 个后其余项禁用并提示上限，不足 2 个时提示下限。
 * - `CreateRoomDialog`：选成员 + 房间名（按所选成员的名字自动生成，手动改过之后不再跟随）+ 可选话题；建好后进入房间页。
 * - `RoomMembersDialog`：整体替换已有房间的成员（预选当前的活跃成员）。
 * - `useRoomActions`：改名与话题、调整成员、归档 / 取消归档（直接做，归档后可撤销），页头与侧栏的菜单共用一份。
 * 对话框在手机宽度下是底部抽屉（`Dialog` 自带）。
 */
import { type ReactNode, useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useBots } from "../../api/bot-queries";
import {
	ROOM_MAX_MEMBERS,
	ROOM_MIN_MEMBERS,
	ROOM_NAME_MAX,
	ROOM_TOPIC_MAX,
	type Room,
	useCreateRoom,
	useSetRoomArchived,
	useUpdateRoom,
} from "../../api/room-queries";
import { useBackGuard } from "../../lib/back-guard";
import { roomPath } from "../../lib/bots";
import { confirmDiscard, sameDraft, useSettle } from "../../lib/dialog-draft";
import { usePhone } from "../../lib/landscape";
import { showToast } from "../../state/toasts";
import { closeOnCompact } from "../layout/pane-parts";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import {
	Button,
	Checkbox,
	Dialog,
	describeError,
	type MenuItem,
	TextInput,
} from "../ui/primitives";
import { EmptyLine, LoadError } from "../ui/QueryState";
import { useBotNames } from "./members";
import { autoRoomName } from "./room-model";
import { useRoomMembersWrite } from "./room-writes";

export function BotPicker({
	selected,
	onChange,
}: {
	selected: readonly string[];
	onChange: (next: string[]) => void;
}): ReactNode {
	const { t } = useTranslation();
	const loadedBots = useBots();
	const bots = loadedBots.data?.bots;
	const nameOf = useBotNames();
	const [query, setQuery] = useState("");
	const rowId = useId();
	const q = query.trim().toLowerCase();
	const list = (bots ?? []).filter(
		(b) =>
			!q ||
			nameOf(b.id).toLowerCase().includes(q) ||
			(b.title ?? "").toLowerCase().includes(q),
	);
	const full = selected.length >= ROOM_MAX_MEMBERS;
	const toggle = (id: string) =>
		onChange(
			selected.includes(id)
				? selected.filter((x) => x !== id)
				: [...selected, id],
		);
	return (
		<div className="flex flex-col gap-2" data-testid="bot-picker">
			<div className="flex items-center justify-between gap-2">
				<span className="font-medium text-fg text-sm">
					{t("rooms.membersLabel")}
				</span>
				<span className="text-faint text-xs tabular-nums">
					{t("rooms.picked", { n: selected.length, max: ROOM_MAX_MEMBERS })}
				</span>
			</div>
			<TextInput
				type="search"
				value={query}
				placeholder={t("rooms.search")}
				aria-label={t("rooms.search")}
				onChange={(e) => setQuery(e.target.value)}
			/>
			<LoadError query={loadedBots} />
			<ul className="flex max-h-64 flex-col overflow-y-auto rounded-md border border-border p-1 empty:hidden">
				{list.map((b) => {
					const on = selected.includes(b.id);
					const disabled = full && !on;
					return (
						<li key={b.id}>
							<label
								htmlFor={`${rowId}-${b.id}`}
								className={`flex min-h-10 items-center gap-2.5 rounded-sm px-2 text-sm ${disabled ? "opacity-50" : "cursor-pointer hover:bg-hover"}`}
							>
								<Checkbox
									id={`${rowId}-${b.id}`}
									checked={on}
									disabled={disabled}
									onChange={() => toggle(b.id)}
									data-bot={b.id}
								/>
								<AssistantAvatar botId={b.id} size={24} shape="circle" />
								<span className="min-w-0 flex-1">
									<span className="block truncate text-fg">{nameOf(b.id)}</span>
									{b.title && (
										<span className="block truncate text-faint text-xs">
											{b.title}
										</span>
									)}
								</span>
							</label>
						</li>
					);
				})}
				{bots && list.length === 0 && (
					<li className="px-2">
						<EmptyLine>{t("rooms.noMatch")}</EmptyLine>
					</li>
				)}
			</ul>
			<p
				role="status"
				className="flex min-h-4 items-center gap-1.5 text-faint text-xs"
			>
				{full ? (
					<>
						<Icon name="info" size={12} aria-hidden className="shrink-0" />
						{t("rooms.limitReached", { max: ROOM_MAX_MEMBERS })}
					</>
				) : selected.length < ROOM_MIN_MEMBERS ? (
					t("rooms.needMore", { min: ROOM_MIN_MEMBERS })
				) : null}
			</p>
		</div>
	);
}

const BLANK_ROOM = { selected: [], typed: null, topic: "" };

/** 新建房间：建好后进入房间页（手机上随之收起侧栏）。 */
export function CreateRoomDialog({
	open,
	onClose,
}: {
	open: boolean;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const nameOf = useBotNames();
	const create = useCreateRoom();
	const nameId = useId();
	const topicId = useId();
	const [selected, setSelected] = useState<string[]>([]);
	// 名字按所选成员自动生成；手动改过（null 以外）之后不再跟随成员
	const [typed, setTyped] = useState<string | null>(null);
	const [topic, setTopic] = useState("");
	const auto = useMemo(
		() => autoRoomName(selected.map(nameOf), t("rooms.nameSep")),
		[selected, nameOf, t],
	);
	const name = typed ?? auto;
	const valid =
		selected.length >= ROOM_MIN_MEMBERS &&
		selected.length <= ROOM_MAX_MEMBERS &&
		name.trim().length > 0;
	const reset = () => {
		setSelected([]);
		setTyped(null);
		setTopic("");
		create.reset();
	};
	const close = () => {
		reset();
		onClose();
	};
	const dirty = !sameDraft({ selected, typed, topic }, BLANK_ROOM);
	// 弹窗跨页面留着，后退由它自己拦：只关弹窗，不换页。改过就一直拦着：改回原样时不撤标记，
	// 否则接着再改会和异步的 history.back() 抢先后
	const [guarded, setGuarded] = useState(false);
	if (dirty && !guarded) setGuarded(true);
	const leave = async () => {
		if (create.isPending) return;
		if (!dirty || (await confirmDiscard(t))) close();
	};
	// 手机上由对话框自己接返回
	useBackGuard(!usePhone() && guarded, () => void leave());
	const submit = () => {
		if (!valid || create.isPending) return;
		create.mutate(
			{
				name: name.trim(),
				botIds: selected,
				...(topic.trim() ? { topic: topic.trim() } : {}),
			},
			{
				onSuccess: (room) => {
					reset();
					onClose();
					navigate(roomPath(room.id));
					closeOnCompact();
				},
			},
		);
	};
	return (
		<Dialog
			open={open}
			unsaved={dirty || create.isPending}
			onClose={() => void leave()}
			title={t("rooms.createTitle")}
			footer={
				<>
					<Button onClick={() => void leave()}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={create.isPending}
						disabled={!valid}
						onClick={submit}
					>
						{t("rooms.create")}
					</Button>
				</>
			}
		>
			<form
				className="flex flex-col gap-4"
				data-testid="room-create"
				// 建好就换到新房间：等结果期间接着改的字没有地方可去
				inert={create.isPending}
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<p className="text-muted text-sm">{t("rooms.createHint")}</p>
				<BotPicker selected={selected} onChange={setSelected} />
				<div className="flex flex-col gap-1.5">
					<label htmlFor={nameId} className="font-medium text-fg text-sm">
						{t("rooms.nameLabel")}
					</label>
					<TextInput
						id={nameId}
						value={name}
						maxLength={ROOM_NAME_MAX}
						placeholder={t("rooms.namePlaceholder")}
						onChange={(e) => setTyped(e.target.value)}
					/>
				</div>
				<div className="flex flex-col gap-1.5">
					<label htmlFor={topicId} className="font-medium text-fg text-sm">
						{t("rooms.topicLabel")}
					</label>
					<TextInput
						id={topicId}
						value={topic}
						maxLength={ROOM_TOPIC_MAX}
						placeholder={t("rooms.topicPlaceholder")}
						onChange={(e) => setTopic(e.target.value)}
					/>
				</div>
				{create.error && (
					<p role="alert" className="text-err text-xs">
						{t("rooms.createFailed")} · {describeError(create.error, t)}
					</p>
				)}
				{/* 回车提交（按钮在 Dialog 页脚，不在表单里） */}
				<button type="submit" hidden aria-hidden tabIndex={-1} />
			</form>
		</Dialog>
	);
}

/** 调整成员：预选当前的活跃成员，整体替换。 */
export function RoomMembersDialog({
	room,
	open,
	onClose,
}: {
	room: Room;
	open: boolean;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const write = useRoomMembersWrite(room.id);
	const current = room.members.filter((m) => m.active).map((m) => m.botId);
	const [selected, setSelected] = useState<string[] | null>(null);
	const picked = selected ?? current;
	const changed =
		picked.length !== current.length ||
		picked.some((id) => !current.includes(id));
	const valid =
		picked.length >= ROOM_MIN_MEMBERS && picked.length <= ROOM_MAX_MEMBERS;
	const close = () => {
		setSelected(null);
		write.reset();
		onClose();
	};
	const settle = useSettle(selected, close);
	return (
		<Dialog
			open={open}
			onClose={close}
			wrapTitle
			title={t("rooms.membersTitle", { name: room.name })}
			footer={
				<>
					<Button onClick={close}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={write.pending}
						disabled={!valid || !changed}
						onClick={() =>
							void write.run({ botIds: picked })?.then(
								() => settle(selected),
								// 原因由 `write.error` 显示
								() => undefined,
							)
						}
					>
						{t("rooms.save")}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-3">
				<p className="text-muted text-sm">{t("rooms.membersHint")}</p>
				<BotPicker selected={picked} onChange={setSelected} />
				{write.error && write.sent?.removing === undefined && (
					<p role="alert" className="text-err text-xs">
						{t("rooms.saveFailed")} · {describeError(write.error, t)}
					</p>
				)}
			</div>
		</Dialog>
	);
}

/** 改名与话题（已归档的房间也能改）；话题清空即清除。 */
export function RoomRenameDialog({
	room,
	open,
	onClose,
}: {
	room: Room;
	open: boolean;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const update = useUpdateRoom(room.id);
	const nameId = useId();
	const topicId = useId();
	const [name, setName] = useState<string | null>(null);
	const [topic, setTopic] = useState<string | null>(null);
	const shownName = name ?? room.name;
	const shownTopic = topic ?? room.topic ?? "";
	const close = () => {
		setName(null);
		setTopic(null);
		update.reset();
		onClose();
	};
	const valid = shownName.trim().length > 0;
	const draft = { name, topic };
	const settle = useSettle(draft, close);
	const submit = () => {
		if (!valid || update.isPending) return;
		update.mutate(
			// null = 没动过，不交：别处刚改的不跟着旧值写回去
			{
				...(name !== null ? { name: name.trim() } : {}),
				...(topic !== null ? { topic: topic.trim() } : {}),
			},
			{ onSuccess: () => settle(draft) },
		);
	};
	return (
		<Dialog
			open={open}
			onClose={close}
			title={t("rooms.rename")}
			footer={
				<>
					<Button onClick={close}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={update.isPending}
						disabled={!valid}
						onClick={submit}
					>
						{t("rooms.save")}
					</Button>
				</>
			}
		>
			<form
				className="flex flex-col gap-4"
				onSubmit={(e) => {
					e.preventDefault();
					submit();
				}}
			>
				<div className="flex flex-col gap-1.5">
					<label htmlFor={nameId} className="font-medium text-fg text-sm">
						{t("rooms.nameLabel")}
					</label>
					<TextInput
						id={nameId}
						value={shownName}
						maxLength={ROOM_NAME_MAX}
						onChange={(e) => setName(e.target.value)}
					/>
				</div>
				<div className="flex flex-col gap-1.5">
					<label htmlFor={topicId} className="font-medium text-fg text-sm">
						{t("rooms.topicLabel")}
					</label>
					<TextInput
						id={topicId}
						value={shownTopic}
						maxLength={ROOM_TOPIC_MAX}
						placeholder={t("rooms.topicPlaceholder")}
						onChange={(e) => setTopic(e.target.value)}
					/>
				</div>
				{update.error && (
					<p role="alert" className="text-err text-xs">
						{t("rooms.saveFailed")} · {describeError(update.error, t)}
					</p>
				)}
				<button type="submit" hidden aria-hidden tabIndex={-1} />
			</form>
		</Dialog>
	);
}

export interface RoomActions {
	/** 改名与话题、调整成员（归档的房间不能改成员） */
	edit: MenuItem[];
	archive: MenuItem;
	open: (which: "rename" | "members") => void;
	/** 随页面挂一次 */
	dialogs: ReactNode;
}

export function useRoomActions(room: Room): RoomActions {
	const { t } = useTranslation();
	const [open, setOpen] = useState<"rename" | "members" | null>(null);
	const put = useSetRoomArchived(room.id);
	const changing = useRoomMembersWrite(room.id).pending;
	const failed = (e: unknown) =>
		showToast({
			tone: "err",
			text: `${t("rooms.saveFailed")} · ${describeError(e, t)}`,
		});
	const archived = room.archivedAt !== undefined;
	// 归档随时能恢复：直接做，给一个撤销；取消归档就是恢复本身
	const toggleArchive = async () => {
		try {
			await put.mutateAsync(!archived);
		} catch (e) {
			failed(e);
			return;
		}
		if (archived) return;
		showToast({
			text: t("rooms.archivedToast", { name: room.name }),
			action: {
				label: t("rooms.undo"),
				run: () => void put.mutateAsync(false).catch(failed),
			},
		});
	};
	return {
		edit: [
			{
				key: "rename",
				icon: "edit",
				label: t("rooms.rename"),
				onSelect: () => setOpen("rename"),
			},
			{
				key: "members",
				icon: "room",
				label: t("rooms.editMembers"),
				// 上一次换成员落定之前，这里的名单是旧的
				disabled: archived || changing,
				onSelect: () => setOpen("members"),
			},
		],
		archive: {
			key: "archive",
			icon: "archive",
			label: archived ? t("rooms.unarchive") : t("rooms.archive"),
			onSelect: () => void toggleArchive(),
		},
		open: setOpen,
		dialogs: (
			<>
				<RoomRenameDialog
					room={room}
					open={open === "rename"}
					onClose={() => setOpen(null)}
				/>
				<RoomMembersDialog
					room={room}
					open={open === "members"}
					onClose={() => setOpen(null)}
				/>
			</>
		),
	};
}
