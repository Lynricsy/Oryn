package coord

// 内置技能 learn-from-demonstration（M47 C）：从一段屏幕录像学成 Bot 自己的技能。正文 skilldocs/learn-from-demonstration.md
// 原样下发（与 oryn、oryn-docs 一起经协调宿主的 omp-home 到 ~/.omp/agent/skills/learn-from-demonstration/），所有 Bot 的
// 技能白名单都带它。抽帧在 Bot 的电脑上用 ffprobe / ffmpeg 做；草稿经 write_skill（source = demonstration）一律出确认卡。
const (
	// DemoSkillName 是演示学技能的技能名（与 orbdrt 的 coordinatorSkills 一致）。
	DemoSkillName = "learn-from-demonstration"
	// demoSkillDir 是它在 omp-home 里的相对目录。
	demoSkillDir = "skills/" + DemoSkillName + "/"
)

func buildDemoSkillFiles() map[string][]byte {
	b, err := skillDocs.ReadFile("skilldocs/" + DemoSkillName + ".md")
	if err != nil {
		panic("coord: 缺少内嵌的 " + DemoSkillName + ".md: " + err.Error())
	}
	return map[string][]byte{demoSkillDir + "SKILL.md": b}
}
