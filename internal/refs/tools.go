package refs

import (
	"fmt"
	"strings"

	"github.com/chldu2000/aibo/internal/model"
)

// Folded tool calls: unless the reader asks for them, read_reference
// shows a run of tool calls as one entry, a line for each call, and
// search_reference does not search them.
const (
	// foldedArgsLen is about how much of a call's input its line shows.
	foldedArgsLen = 80
	// foldedLines is the most calls a run lists, one line each.
	foldedLines = 20
)

// runEnd is the index of the last message of the entry that starts at
// ms[i]: the run of tool calls there, when they fold, else ms[i] alone.
func runEnd(ms []model.Message, i int, tools bool) int {
	if tools || ms[i].Kind != model.ToolCall {
		return i
	}
	for i+1 < len(ms) && ms[i+1].Kind == model.ToolCall {
		i++
	}
	return i
}

// foldedTools renders a run of tool calls: what each was called with,
// and how to read their results.
func foldedTools(run []model.Message, q ReadRequest) string {
	first, last := run[0], run[len(run)-1]
	var b strings.Builder
	if len(run) == 1 {
		fmt.Fprintf(&b, "\n### [%d] 工具调用（已省略结果） · %s\n\n", first.Seq, first.CreatedAt.Local().Format("2006-01-02 15:04"))
	} else {
		fmt.Fprintf(&b, "\n### [%d–%d] %d 次工具调用（已省略结果） · %s\n\n", first.Seq, last.Seq, len(run), first.CreatedAt.Local().Format("2006-01-02 15:04"))
	}
	for i, m := range run {
		if i == foldedLines {
			fmt.Fprintf(&b, "- ……另有 %d 次（#%d–#%d）\n", len(run)-i, m.Seq, last.Seq)
			break
		}
		fmt.Fprintf(&b, "- #%d %s\n", m.Seq, toolLine(m))
	}
	fmt.Fprintf(&b, "\n需要结果时，用 %s(ref_id=%q, seq=序号) 读取其中一条，或加 include_tools=true 重读本页。\n", q.ToolName(ToolReadMessage), q.Ref.ID)
	return b.String()
}

// toolLine is a tool call in a line: its name, its input in short, and
// how it ended when that was not plainly.
func toolLine(m model.Message) string {
	t := m.Tool
	if t == nil {
		return "（未知工具）"
	}
	line := t.Name + "：" + Args(t.Input, foldedArgsLen)
	switch {
	case m.State == model.Interrupted:
		line += "（已中断）"
	case !t.Done:
		line += "（没有结果）"
	case t.IsError:
		line += "（出错）"
	}
	if n := len(m.Children); n > 0 {
		line += fmt.Sprintf("（子代理 %d 步）", n)
	}
	return line
}

// readArgs are the arguments a read's next page is asked with, beyond
// the reference and cursor, so that the reader keeps them.
func readArgs(thinking, tools bool) string {
	var s string
	if thinking {
		s += ", include_thinking=true"
	}
	if tools {
		s += ", include_tools=true"
	}
	return s
}
