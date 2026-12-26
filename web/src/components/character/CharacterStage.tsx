/** 台面上会动的角色：填满外层容器，脚贴底边，头顶可以溢出。外层缩放时不重建，动作也不重置。 */
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useReducedMotion } from "../../lib/motion";
import { characterOf } from "./builtin";
import type { CharacterPack, CharacterState, CharacterWork } from "./format";
import { CharacterPlayer } from "./player";

export function CharacterStage({
	character,
	state = "idle",
	action,
	paused = false,
	poke = false,
	fallback = null,
}: {
	/** 自带角色的 id，或一个角色包。 */
	character: string | CharacterPack;
	state?: CharacterState;
	/** `run` 时具体在做什么。 */
	action?: CharacterWork;
	/** 还在屏幕里但不用动（页头收成一条时）。 */
	paused?: boolean;
	/** 点一下有反应；几个角色同台、点了另有用处时不要开。 */
	poke?: boolean;
	/** 没有这个角色、或画不出来时放什么。 */
	fallback?: ReactNode;
}): ReactNode {
	const pack = characterOf(character);
	const host = useRef<HTMLDivElement>(null);
	const [player, setPlayer] = useState<CharacterPlayer | null>(null);
	const greeted = useRef<CharacterPlayer | null>(null);
	const [broken, setBroken] = useState<CharacterPack | null>(null);
	const reduced = useReducedMotion();
	const doing = state === "run" && action ? action : state;
	const usable = pack !== undefined && broken !== pack;

	useLayoutEffect(() => {
		if (!host.current || !pack) return;
		let made: CharacterPlayer;
		try {
			made = new CharacterPlayer(host.current, pack);
		} catch {
			setBroken(pack);
			return;
		}
		setPlayer(made);
		return () => made.destroy();
	}, [pack]);
	useLayoutEffect(() => player?.setReduced(reduced), [player, reduced]);
	useLayoutEffect(() => player?.setPaused(paused), [player, paused]);
	useLayoutEffect(() => {
		// 一打开就已经做完的，不再庆祝一遍
		const fresh = greeted.current !== player;
		greeted.current = player;
		if (!fresh || doing !== "done") player?.play(doing);
	}, [player, doing]);

	if (!usable) return fallback;
	return (
		<div
			ref={host}
			aria-hidden
			data-testid="character-stage"
			className="size-full"
			onPointerDown={poke ? () => player?.poke() : undefined}
		/>
	);
}
