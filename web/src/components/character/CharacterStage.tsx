/** 台面上会动的角色：填满外层容器，脚贴底边，头顶可以溢出。外层缩放时不重建，动作也不重置。 */
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useReducedMotion } from "../../lib/motion";
import type { Character, CharacterState, CharacterWork } from "./format";
import { WithCharacter } from "./LibraryCharacter";
import { CharacterPlayer } from "./player";

interface Playback {
	state?: CharacterState;
	/** `run` 时具体在做什么。 */
	action?: CharacterWork;
	/** 还在屏幕里但不用动（页头收成一条时）。 */
	paused?: boolean;
	/** 点一下有反应；几个角色同台、点了另有用处时不要开。 */
	poke?: boolean;
}

export function CharacterStage({
	character,
	fallback = null,
	...playback
}: Playback & {
	/** 角色 id，或一个角色包。 */
	character: string | Character;
	/** 没有这个角色、还没取到、或画不出来时放什么。 */
	fallback?: ReactNode;
}): ReactNode {
	return (
		<WithCharacter character={character} fallback={fallback}>
			{(pack) => <Guarded pack={pack} fallback={fallback} {...playback} />}
		</WithCharacter>
	);
}

function Guarded({
	pack,
	fallback,
	...playback
}: Playback & { pack: Character; fallback: ReactNode }): ReactNode {
	const [broken, setBroken] = useState<Character | null>(null);
	if (broken === pack) return fallback;
	return <Playing pack={pack} onBroken={setBroken} {...playback} />;
}

/** 单独一个组件：换成替代内容时整个卸下，播放器清自己的画面不会碰到替代内容。 */
function Playing({
	pack,
	onBroken,
	state = "idle",
	action,
	paused = false,
	poke = false,
}: Playback & {
	pack: Character;
	onBroken: (pack: Character) => void;
}): ReactNode {
	const host = useRef<HTMLDivElement>(null);
	const [player, setPlayer] = useState<CharacterPlayer | null>(null);
	const greeted = useRef<CharacterPlayer | null>(null);
	const reduced = useReducedMotion();
	const doing = state === "run" && action ? action : state;

	useLayoutEffect(() => {
		if (!host.current) return;
		let made: CharacterPlayer;
		try {
			made = new CharacterPlayer(host.current, pack, () => onBroken(pack));
		} catch {
			onBroken(pack);
			return;
		}
		setPlayer(made);
		return () => made.destroy();
	}, [pack, onBroken]);
	useLayoutEffect(() => player?.setReduced(reduced), [player, reduced]);
	useLayoutEffect(() => player?.setPaused(paused), [player, paused]);
	useLayoutEffect(() => {
		// 一打开就已经做完的，不再庆祝一遍
		const fresh = greeted.current !== player;
		greeted.current = player;
		if (!fresh || doing !== "done") player?.play(doing);
	}, [player, doing]);

	return (
		<div
			ref={host}
			aria-hidden
			data-testid="character-stage"
			className="relative size-full"
			onPointerDown={poke ? () => player?.poke() : undefined}
		/>
	);
}
