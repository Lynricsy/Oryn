/**
 * 设备带不带得动：全页的图层角色一起量。画画占的时间太多，或该来的帧总晚到一倍以上，就算吃力。
 * 吃力一阵先把帧数减半，还不行才停在姿势上；页面刚打开时卡几秒不算。缓过来了会恢复，停住的不再恢复。
 */
const SPELL_MS = 2_000;
/** 连着几段吃力才降一档：先减半，再停住。 */
const PATIENCE = [2, 4] as const;
const EASY_SPELLS = 5;

export class Strain {
	/** 0 照常，1 帧数减半，2 停在姿势上。 */
	level = 0;
	private spent = 0;
	private wanted = 0;
	private took = 0;
	private since = Number.NaN;
	private hard = 0;
	private easy = 0;

	/** `now` 画完了一帧：花了多久、本来隔多久、实际隔了多久。暂停的、看不见的不用报。 */
	add(now: number, spent: number, wanted: number, took: number): void {
		if (this.level > 1) return;
		// 中间全都停过一阵，重新量
		if (!(now - this.since < SPELL_MS * 2)) this.restart(now);
		this.spent += spent;
		this.wanted += wanted;
		this.took += took;
		if (now - this.since < SPELL_MS) return;
		const share = this.spent / (now - this.since);
		const late = this.took / this.wanted;
		this.restart(now);
		this.hard = share > 0.35 || late > 2 ? this.hard + 1 : 0;
		// 恢复照常后要多画一倍，所以要很宽裕才算
		this.easy = share < 0.15 && late < 1.3 ? this.easy + 1 : 0;
		if (this.hard >= (PATIENCE[this.level] ?? 1)) {
			this.level++;
			this.hard = 0;
		} else if (this.level === 1 && this.easy >= EASY_SPELLS) {
			this.level = 0;
			this.easy = 0;
		}
	}

	private restart(now: number): void {
		this.since = now;
		this.spent = this.wanted = this.took = 0;
	}
}
