package coord

import (
	"cmp"
	"strconv"
)

// apiOpNames 是确认卡、守门人卡与通知里接口操作的叫法（中文、英文），说清要做什么，不露接口名。
// 会出卡的操作都要有（TestAPIOpNames 核对）；同一操作带不同参数意思相反的分开写（见 apiOpKey）。
var apiOpNames = map[string]struct{ zh, en string }{
	"applyAgentConfigBatch":                {"批量修改 Agent 配置文件", "Change several agent config files"},
	"bindThreadBrowserRelay":               {"让线程操作你的浏览器", "Let the thread use your browser"},
	"clearDoneProjectTodos":                {"清除已完成的待办", "Clear completed to-dos"},
	"createGitHubTrigger":                  {"新建触发规则", "Create a trigger rule"},
	"createNotificationChannel":            {"新建通知渠道", "Add a notification channel"},
	"createSshHost":                        {"添加 SSH 主机", "Add an SSH host"},
	"createSshKey":                         {"添加 SSH 钥匙", "Add an SSH key"},
	"createThreadShare":                    {"公开分享线程", "Share the thread publicly"},
	"deleteAgentConfigFile":                {"删除 Agent 配置文件", "Delete the agent config file"},
	"deleteArtifact":                       {"永久删除 Artifact", "Delete the artifact for good"},
	"deleteArtifact_trash":                 {"把 Artifact 移到最近删除", "Move the artifact to trash"},
	"deleteAssistantFile":                  {"删除文件库里的文件", "Delete the library file"},
	"deleteAttachment":                     {"删除附件", "Delete the attachment"},
	"deleteBox":                            {"删除 Box，数据一起删", "Delete the box and its data"},
	"deleteBoxSecret":                      {"删除 Box 应用的密钥", "Delete the box app secret"},
	"deleteBrowserProfile":                 {"删除浏览器 Profile", "Delete the browser profile"},
	"deleteChatSecret":                     {"删除对话密钥", "Delete the chat secret"},
	"deleteGitHubIdentity":                 {"断开 GitHub 账号", "Disconnect the GitHub account"},
	"deleteGitHubOAuthApp":                 {"删除 GitHub OAuth App", "Remove the GitHub OAuth App"},
	"deleteGitHubTrigger":                  {"删除触发规则", "Delete the trigger rule"},
	"deleteMemoryDocument":                 {"删除一条项目记忆", "Delete a project memory"},
	"deleteMemoryEndpoint":                 {"删除记忆模型接口", "Remove the memory model endpoint"},
	"deleteNotificationChannel":            {"删除通知渠道", "Delete the notification channel"},
	"deleteOrb":                            {"删除 orb", "Delete the orb"},
	"deleteOrbFs":                          {"删除 orb 里的文件", "Delete files in the orb"},
	"deleteOwnerMemoryDecideEndpoint":      {"删除判断模型接口", "Remove the decision model endpoint"},
	"deleteOwnerMemoryExclusion":           {"重新记进助手记忆", "Allow in assistant memory again"},
	"deleteOwnerMemoryExclusion_forgotten": {"取消「从记忆里忘掉」", "Undo “forget in memory”"},
	"deleteOwnerMemoryExplicit":            {"删除一条明确记忆", "Delete an explicit memory"},
	"deleteProject":                        {"删除项目", "Delete the project"},
	"deleteProjectLink":                    {"取消项目关联", "Unlink the project"},
	"deleteProjectSecret":                  {"删除项目密钥", "Delete the project secret"},
	"deleteProjectTodo":                    {"删除待办", "Delete the to-do"},
	"deleteProjectWebhook":                 {"关闭推送后 Webhook", "Turn off the push webhook"},
	"deleteProvider":                       {"删除节点", "Delete the node"},
	"deletePushSubscription":               {"关闭一台设备的推送", "Turn off push on a device"},
	"deleteRunner":                         {"删除 runner", "Delete the runner"},
	"deleteScheduleWebhook":                {"关闭定时的入站 Webhook", "Turn off the schedule's incoming webhook"},
	"deleteSecret":                         {"删除密钥", "Delete the secret"},
	"deleteSpace":                          {"删除空间", "Delete the space"},
	"deleteSshHost":                        {"删除 SSH 主机", "Delete the SSH host"},
	"deleteSshKey":                         {"删除 SSH 钥匙", "Delete the SSH key"},
	"deleteThread":                         {"删除线程", "Delete the thread"},
	"deleteThreadPull":                     {"取消线程和 PR 的关联", "Unlink the PR from the thread"},
	"disconnectMcpOAuthServer":             {"断开 MCP 服务器的授权", "Disconnect the MCP server"},
	"forgetMemoryThread":                   {"从记忆里忘掉线程", "Forget the thread in memory"},
	"forgetOwnerMemorySource":              {"删除对话写入的助手记忆", "Delete what the conversation wrote to assistant memory"},
	"installAlipayCli":                     {"安装或更新支付宝工具", "Install or update the Alipay tool"},
	"installAntigravityBinary":             {"安装或更新 Antigravity", "Install or update Antigravity"},
	"installLinkCli":                       {"安装或更新 Link 工具", "Install or update the Link tool"},
	"patchAssistantSettings":               {"修改全局助手的设置", "Change assistant settings"},
	"patchResearchSettings":                {"修改后台研究的设置", "Change background research settings"},
	"pinOwnerMemoryTopicVersion":           {"固定或取消固定主题版本", "Pin or unpin a topic version"},
	"publishArtifact":                      {"发布 Artifact", "Publish the artifact"},
	"publishAttachment":                    {"公开附件", "Make the attachment public"},
	"publishOrbFile":                       {"公开 orb 里的文件", "Make a file in the orb public"},
	"putAgentAutoResumeSettings":           {"修改崩溃后自动续跑", "Change auto-resume after a crash"},
	"putAgentConfigFile":                   {"修改 Agent 配置文件", "Change the agent config file"},
	"putAssistantSettings":                 {"修改全局助手的设置", "Change assistant settings"},
	"putBoxSecret":                         {"保存 Box 应用的密钥", "Save a box app secret"},
	"putGenerativeUISettings":              {"修改生成式 UI 开关", "Change the generative UI setting"},
	"putGitHubSettings":                    {"修改自动任务用的 GitHub 账号", "Change the GitHub account for automated work"},
	"putMcpServer":                         {"添加 MCP 服务器", "Add an MCP server"},
	"putMemoryEndpoint":                    {"修改记忆模型接口", "Change the memory model endpoint"},
	"putMemorySettings":                    {"修改记忆设置", "Change memory settings"},
	"putNotificationSummarySettings":       {"修改通知摘要", "Change notification summary"},
	"putOwnerMemoryDecideEndpoint":         {"修改判断模型接口", "Change the decision model endpoint"},
	"putOwnerMemoryExclusion":              {"不进助手记忆，已写入的会忘掉", "Keep out of assistant memory and forget what's there"},
	"putOwnerMemorySettings":               {"修改助手记忆设置", "Change assistant memory settings"},
	"putProjectSecret":                     {"保存项目密钥", "Save the project secret"},
	"putProjectWebhook":                    {"设置推送后 Webhook", "Set the push webhook"},
	"putResearchSettings":                  {"修改后台研究的设置", "Change background research settings"},
	"putSecret":                            {"保存密钥", "Save the secret"},
	"renewOrb":                             {"在新环境继续", "Continue in a new environment"},
	"replayGitHubDelivery":                 {"重新处理 GitHub 事件", "Process the GitHub event again"},
	"resetAssistantComputer":               {"删除助手的电脑", "Delete the assistant's computer"},
	"resetSshHostKey":                      {"清除 SSH 主机指纹", "Clear the SSH host key"},
	"restartAgentConfigSessions":           {"重启会话，让配置生效", "Restart sessions to apply the config"},
	"revokeAccessToken":                    {"吊销访问令牌", "Revoke the access token"},
	"revokeDevice":                         {"吊销设备", "Revoke the device"},
	"rollbackOrbSwap":                      {"换回原来的 orb", "Go back to the previous orb"},
	"setGitHubOAuthApp":                    {"保存 GitHub OAuth App", "Save the GitHub OAuth App"},
	"setOrbPortalShare":                    {"限时公开端口", "Make the port public for a while"},
	"signOutAntigravity":                   {"登出 Antigravity", "Sign out of Antigravity"},
	"swapOrb":                              {"更换 orb", "Change the orb"},
	"testNotificationChannel":              {"发一条测试通知", "Send a test notification"},
	"triageGitHubIssue":                    {"让触发规则处理 GitHub issue", "Run trigger rules on the GitHub issue"},
	"undeployBoxApp":                       {"下线 Box 应用", "Undeploy the box app"},
	"undoOwnerMemoryChange":                {"撤销一条助手记忆改动", "Undo a change to assistant memory"},
	"updateBoxApp":                         {"修改 Box 应用的公开范围", "Change who can open the box app"},
	"updateBrowserProfile":                 {"修改浏览器 Profile", "Change the browser profile"},
	"updateGitHubTrigger":                  {"修改触发规则", "Change the trigger rule"},
	"updateNotificationChannel":            {"修改通知渠道", "Change the notification channel"},
	"updateProject":                        {"修改项目设置", "Change project settings"},
	"updateSshHost":                        {"修改 SSH 主机", "Change the SSH host"},
}

// apiOpKey 是 apiOpNames、policyNoteZH 与语言包 assistant.card.value.note 里的键。
func apiOpKey(op string, req apiRequest) string {
	if op == "deleteArtifact" {
		permanent, _ := strconv.ParseBool(req.query.Get("permanent"))
		if !permanent {
			return op + "_trash"
		}
	}
	if op == "deleteOwnerMemoryExclusion" && req.query.Get("forgotten") == "true" {
		return op + "_forgotten"
	}
	return op
}

// apiOpName 是操作在卡面上的叫法；漏写的退回规格里的中文名，再没有就只说是一项操作。
func apiOpName(key string, rt apiRoute, en bool) string {
	n := apiOpNames[key]
	if en {
		return cmp.Or(n.en, "Change something in Oryn")
	}
	return cmp.Or(n.zh, apiOpLabel(rt))
}
