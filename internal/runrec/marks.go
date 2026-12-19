package runrec

import "strings"

// Marks the platform leaves in tool results, for those who read the record
// later.

// OtherRunWarning is added to the result of a call that reached into
// another run's directory.
const OtherRunWarning = "这条操作访问了其他任务的目录。那是别的任务的私有工作区：内容没有核对过，可能是半成品，也不是这次任务交给你的材料。" +
	"需要以前任务的文件，到 /nas（远程电脑上是 $NAS）里找；那里没有，就报阻碍，由队长请派活的人用 continue_from 把它带过来。"

// UnknownTool is the error for a tool name an agent made up: the name, then
// the names it may use.
const UnknownTool = "没有名为 %q 的工具。工具名只能是这些之一：%s。工具返回的错误文字不是工具名，不要把它当成工具来调用。"

// MadeUpTool reports whether a tool result is the UnknownTool error.
func MadeUpTool(content string) bool {
	return strings.Contains(content, "的工具。工具名只能是")
}
