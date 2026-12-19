package orchestrator

import "github.com/minbx/collegent/internal/core"

// Catalog lists every tool agents can be given, for the admin tools page.
// Research tools are configurable; the others are part of how teams and the
// Commander work and are always present for their role.
func Catalog() []core.ToolInfo {
	return []core.ToolInfo{
		{Name: "web_search", Group: "research", Description: "搜索网页，返回标题、链接和摘要。"},
		{Name: "web_fetch", Group: "research", Description: "读取网页正文并保存为来源，供报告引用。"},

		{Name: "memo_write", Group: "agent", Description: "写私人备忘，只有自己能看到（网页上的人也能看）。"},
		{Name: "memo_read", Group: "agent", Description: "读自己的私人备忘。"},
		{Name: "kb_search", Group: "all", Description: "查知识库：默认只给 summary/progress 的摘要（不含正文）；note 要显式指定 kinds。可在派发时关闭。"},
		{Name: "kb_read", Group: "all", Description: "按引用读知识库原文（kb_… / note: / run: / mission:），支持分页；无权限返回 forbidden。"},
		{Name: "skill_read", Group: "all", Description: "读本项目启用的某个 Skill 的全文（SKILL.md）或它的其他文件；只在项目启用了 Skill 时才有。"},

		{Name: "view_image", Group: "computer", Description: "看电脑或 NAS 上的图片（网页截图、图表），只给能看图的模型。"},
		{Name: "sandbox_run", Group: "computer", Description: "在自己的沙箱里运行命令（Python、数据处理、解析 PDF 等），不能联网。"},
		{Name: "sandbox_write_file", Group: "computer", Description: "在沙箱里写文件（/workspace 或团队 NAS /nas）。"},
		{Name: "sandbox_read_file", Group: "computer", Description: "读沙箱里的文件。"},
		{Name: "sandbox_list_files", Group: "computer", Description: "列出沙箱里的文件。"},
		{Name: "sandbox_download", Group: "computer", Description: "由平台下载文件（PDF、表格等）放进沙箱，记为来源，计入调用次数。"},
		{Name: "sandbox_import", Group: "computer", Description: "把知识库里以前团队 NAS 上的文件复制到自己的沙箱。"},

		{Name: "note_add", Group: "member", Description: "往团队白板贴条目：线索（附来源）、推断（注明依据）、疑点。"},
		{Name: "note_list", Group: "member", Description: "查看团队白板（队长也可用）。"},
		{Name: "send_message", Group: "member", Description: "给队长发消息，或填队友名字直接发给队友（队长收到抄送）；做不到、缺东西时标成阻碍（平台会记进报告）；多团队任务中也可以填代号发给任何参与者。"},
		{Name: "item_result", Group: "member", Description: "交回待办条目：结果、试过没成的路、下一步建议、文件，每项限长。"},
		{Name: "note_check", Group: "member", Description: "用了队友的突破之后，说它成立还是不成立；推翻会撤回发给所有收到过它的人。"},
		{Name: "notify_members", Group: "leader", Description: "在队员干活时把一条发现或更正推给指定的人（下一次调用工具后看到），有频率上限。"},

		{Name: "mission_directory", Group: "mission", Description: "多团队协作/分工任务：列出所有参与者的匿名代号和各自在做什么。"},
		{Name: "mission_boards", Group: "mission", Description: "多团队任务：匿名查看其他团队的白板（挑错任务中按阶段开放）。"},
		{Name: "message_participant", Group: "mission", Description: "多团队协作/分工任务：队长按代号给任何参与者发消息。"},

		{Name: "nas_list", Group: "leader", Description: "查看团队 NAS 上的文件（只读）。"},
		{Name: "nas_read", Group: "leader", Description: "读团队 NAS 上的文件（只读）。"},
		{Name: "plan_milestones", Group: "leader", Description: "把任务拆成里程碑。"},
		{Name: "note_review", Group: "leader", Description: "审核白板条目：已核实、有争议或已排除。"},
		{Name: "assign_task", Group: "leader", Description: "给成员分配任务。"},
		{Name: "list_queue", Group: "leader", Description: "看每个成员正在做的任务和排在后面的任务（带任务编号）。"},
		{Name: "withdraw_tasks", Group: "leader", Description: "撤回还没开始的排队任务，拿回原文改派给别人。"},
		{Name: "backlog_add", Group: "leader", Description: "把一批独立的工作登记进待办清单；队员一空闲，平台就自动派下一条（干净对话、带时限、附上之前尝试的结果）。"},
		{Name: "backlog_list", Group: "leader", Description: "看待办清单：每条的状态、优先级、谁在做、试过几次。"},
		{Name: "backlog_update", Group: "leader", Description: "调整待办：改优先级、加备注、把受阻的放回、撤下或关闭。"},
		{Name: "wait_for_messages", Group: "leader", Description: "等待成员的汇报和消息。"},
		{Name: "report_progress", Group: "leader", Description: "更新里程碑进度。"},
		{Name: "submit_report", Group: "leader", Description: "提交最终的结构化报告。"},
		{Name: "confidential_note", Group: "member", Description: "私下记一笔（树洞）：队友和队长都看不到，审计员和用户能看（引用了它的审计报告，主智能体也能读到）；队员和队长都有。"},
		{Name: "ask_commander", Group: "leader", Description: "停下来请示派活的主智能体，任务不结束；答复从 wait_for_messages 收到。"},

		{Name: "list_skills", Group: "commander", Description: "看平台上的 Skill：用途、来源、状态（待审核 / 可用）、本项目有没有启用。"},
		{Name: "browse_skill_repo", Group: "commander", Description: "列出一个公开 GitHub 仓库里有哪些 Skill（带 SKILL.md 的目录）及其简介；只读。"},
		{Name: "import_skill", Group: "commander", Description: "从 GitHub 导入一个 Skill 目录，进「待审核」；主智能体不能审核通过，要人在 Skill 页审核。它自己的主意要先请你确认。"},
		{Name: "enable_skill", Group: "commander", Description: "在本项目启用或停用一个已审核通过的 Skill。它自己的主意要先请你确认。"},
		{Name: "set_acceptance", Group: "leader", Description: "任务没给验收标准时，队长先定下本队的完成标准（定好之前不能派活）；报告要逐条回答，平台核对证据。"},
		{Name: "get_prompt", Group: "commander", Description: "查看本项目或某个团队的系统提示词和成员职责。"},
		{Name: "set_prompt", Group: "commander", Description: "修改本项目、某个团队的提示词或成员职责；改它自己的总是先请你确认。"},
		{Name: "get_default_prompt", Group: "commander", Description: "查看所有项目的默认提示词和按模型的版本（仅管理员的对话）。"},
		{Name: "set_default_prompt", Group: "commander", Description: "修改所有项目的默认提示词或某个按模型的版本；总是先请你确认（仅管理员的对话）。"},
		{Name: "reset_default_prompt", Group: "commander", Description: "删除按模型的版本或恢复内置模板；总是先请你确认（仅管理员的对话）。"},
		{Name: "reset_prompt", Group: "commander", Description: "让项目或团队的提示词恢复继承上一层。"},
		{Name: "list_models", Group: "commander", Description: "列出可用的模型和价格。"},
		{Name: "list_teams", Group: "commander", Description: "列出团队、成员使用的模型和团队能用的插件。"},
		{Name: "get_dossier", Group: "commander", Description: "查看模型档案（某个岗位上各模型的评分分布、评语和平台记录，不含总分和排名）。"},
		{Name: "create_team", Group: "commander", Description: "创建团队。"},
		{Name: "update_team", Group: "commander", Description: "修改团队名称或成员。"},
		{Name: "delete_team", Group: "commander", Description: "删除团队（总是先请你确认）。"},
		{Name: "start_run", Group: "commander", Description: "给团队派任务；多个团队时按你选的模式：竞赛、协作、分工或挑错。"},
		{Name: "start_solo_run", Group: "commander", Description: "让单个智能体完成任务。"},
		{Name: "list_runs", Group: "commander", Description: "列出最近的任务执行。"},
		{Name: "get_run", Group: "commander", Description: "查看某次执行的进度和报告。"},
		{Name: "get_whiteboard", Group: "commander", Description: "查看某个团队的白板，任务进行中也可以。"},
		{Name: "list_run_files", Group: "commander", Description: "列出某次执行留下的文件：团队共享文件夹和各成员电脑里的。"},
		{Name: "read_run_file", Group: "commander", Description: "读某次执行留下的文本文件（前 40 KB）。"},
		{Name: "share_files", Group: "commander", Description: "把执行留下的文件交给你：对话里出现下载卡片，可以逐个下载或打包下载。"},
		{Name: "wait_for_runs", Group: "commander", Description: "看执行现在的状态；不会等待，团队在后台跑，结束时收到平台通知。"},
		{Name: "steer_run", Group: "commander", Description: "给正在跑的任务改方向（重新掌舵），任务不中断、不重启。"},
		{Name: "request_audit", Group: "commander", Description: "请独立审计员审查一次已结束的任务；不是用户要求的要先经用户批准。报告直接给用户，结束后主智能体也能用 get_run 读到。"},
		{Name: "answer_team", Group: "commander", Description: "答复队长的请示，任务接着做。"},
		{Name: "wait_for_mission", Group: "commander", Description: "看整个任务现在的状态；不会等待，结束时收到平台通知。"},
		{Name: "get_mission", Group: "commander", Description: "查看任务的过程：各团队、阶段、状态和报告。"},
		{Name: "cancel_run", Group: "commander", Description: "停止进行中的任务。"},
		{Name: "replace_member", Group: "commander", Description: "把执行里某个队员换成另一个模型：新模型带着交接材料接手，进行中的任务重做，已结束的执行接着做。"},
		{Name: "resume_run", Group: "commander", Description: "让结束了的团队执行接着做：文件、白板、里程碑都在，成员记得之前的工作。"},
	}
}
