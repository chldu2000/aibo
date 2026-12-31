package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/chldu2000/aibo/locales"
	"strconv"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/refs"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// bigOutput is the size from which a tool's output shows in a read-only
// editor rather than as text.
const bigOutput = 4 << 10

// A call's arguments and small output scroll within these heights, and
// a big output's editor is outputHeight tall, so that opening a call does
// not stretch the conversation.
const (
	argsHeight   = 160
	textHeight   = 240
	outputHeight = 320
)

// open remembers which disclosures of a session's messages are open.
type open struct {
	thinking map[int]bool
	tools    map[string]bool // by seq, and child index under it
	outputs  map[string]output
	// picked is the call a group shows open, by its seq, by the group's key.
	picked map[string]int
	// diffs are the diff viewers of files changed, by call and file.
	diffs map[string]patchDiff
}

// output is a big tool output's editor, and the length it was made for.
type output struct {
	st *editor.State
	n  int
}

func (o *open) init() {
	if o.thinking == nil {
		o.thinking, o.tools, o.outputs, o.picked = map[int]bool{}, map[string]bool{}, map[string]output{}, map[string]int{}
		o.diffs = map[string]patchDiff{}
	}
}

// reply shows an Agent's reply: its reasoning folded above its text.
func (s *Shell) reply(c *ui.Context, v *sessionView, m model.Message) {
	t := c.Theme()
	v.open.init()
	if strings.TrimSpace(m.Thinking) != "" {
		o := v.open.thinking[m.Seq]
		fold(c, locales.Thinking(), locales.ThinkingLabel(strconv.Itoa(m.Seq)), &o, func() {
			ui.Text(c, m.Thinking).FontSize(12).TextColor(t.TextMuted).Selectable().Padding(0, 0, 0, 12)
		})
		v.open.thinking[m.Seq] = o
	}
	if m.CommandOutput {
		if m.Text != "" {
			commandOutput(c, m)
		}
		return
	}
	text, wait := v.streamFrame(m, c.Now())
	if wait > 0 {
		c.After(wait)
	}
	if text == "" {
		return
	}
	opts := &s.md
	if v.frame.seq == m.Seq && v.frame.batched {
		// Animating the intermediate words would lay out the paragraph
		// again on each animation frame, defeating the batching above.
		if s.longMD.Reveal == nil {
			s.longMD.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
		}
		opts = &s.longMD
	}
	if m.State == model.Streaming {
		markdown.Stream(c, text, opts)
	} else {
		markdown.View(c, text, opts)
	}
}

// toolLabel is a tool call in one line: its name, the gist of its input,
// and how it is going.
func toolLabel(m model.Message) string {
	tl := m.Tool
	label := tl.Name + " · " + gist(tl.Input)
	if tl.Name == "" { // an imported result whose call is missing
		label = locales.ToolUnnamed()
		if len(tl.Input) > 0 {
			label += " · " + gist(tl.Input)
		}
	}
	if len(tl.Changes) > 0 {
		label = changesLabel(tl.Changes)
	}
	switch {
	case m.State == model.Streaming:
		label = locales.ToolRunning(label)
	case m.State == model.Interrupted:
		label = locales.ToolInterrupted(label)
	case tl.IsError:
		label = locales.ToolFailed(label)
	}
	if n := len(m.Children); n > 0 {
		label = locales.ToolSteps(label, n)
	}
	return label
}

// gist is the input a tool call is mostly about: a path, a command, a
// pattern, a prompt; else its JSON, short.
func gist(input json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(input, &in) == nil {
		for _, k := range []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt", "plan"} {
			if s, ok := in[k].(string); ok && s != "" {
				// A line break shows, so that "ls⏎cat x" does not read
				// as "ls cat x".
				return oneLine(strings.ReplaceAll(strings.TrimSpace(s), "\n", " ↵ "), 80)
			}
		}
	}
	return refs.Args(input, 80)
}

// tool shows a tool call, folded: open, the gist of its input with the
// whole of it folded below, the subagent's steps and its result. id is the
// call's activity ID, which a command or a subagent opens in the details.
func (s *Shell) tool(c *ui.Context, v *sessionView, key, id string, m model.Message) {
	t := c.Theme()
	v.open.init()
	if m.Tool == nil {
		return
	}
	o := v.open.tools[key]
	defer func() {
		// The approval shows whether or not the call is open.
		if a := m.Tool.Approval; a != nil {
			s.approvalCard(c, s.current, a)
		}
	}()
	ui.Collapsible(c, toolLabel(m), &o, func() {
		ui.Column(c).Gap(6).Padding(4, 0, 4, 12).Children(func() {
			ui.Text(c, gist(m.Tool.Input)).Font("Menlo").FontSize(11).TextColor(t.Text).MaxLines(1).Selectable()
			args := v.open.tools[key+"/args"]
			fold(c, locales.ShowArgs(), locales.ShowArgsLabel(id), &args, func() {
				ui.Scroll(c).MaxHeight(argsHeight).MinWidth(0).Children(func() {
					ui.Text(c, pretty(m.Tool.Input)).Font("Menlo").FontSize(11).TextColor(t.Text).Selectable()
				})
			})
			v.open.tools[key+"/args"] = args
			for i, ch := range m.Children {
				ui.Row(c).Key(i).Gap(6).AlignItems(ui.Start).Children(func() {
					icon(c, "arrow.turn.down.right").Size(11).Color(t.TextMuted)
					ui.Column(c).Grow(1).Children(func() {
						if ch.Kind == model.ToolCall {
							s.tool(c, v, fmt.Sprintf("%s/%d", key, i), fmt.Sprintf("%s.%d", id, i+1), ch)
						} else {
							ui.Text(c, ch.Text).FontSize(12).TextColor(t.Text).Selectable()
						}
					})
				})
			}
			if chs := m.Tool.Changes; len(chs) > 0 {
				s.fileChanges(c, v, key, chs)
				// Its result only says it went well, or repeats the diffs.
				if !m.Tool.IsError {
					return
				}
			}
			if !m.Tool.Done {
				return
			}
			label := locales.ToolResult()
			if m.Tool.IsError {
				label = locales.ToolResultError()
			}
			if m.Tool.Truncated {
				label = locales.ToolTruncated(label)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(11).TextColor(t.TextMuted)
				if kind := workbench.ActivityOf(m.Tool.Name); kind != "" && !v.aside {
					ui.Spacer(c)
					if iconButton(c, "sidebar.trailing", locales.OpenInDetails(id)).Clicked() {
						s.openActivity(s.current, kind, id)
					}
				}
			})
			readOutput(c, &v.open, key, m.Tool.Output, outputHeight)
		})
	})
	v.open.tools[key] = o
}

// readOutput shows a call's output: small, as text that scrolls past
// textHeight; big, in a read-only editor height tall, or, of no height,
// taking the rest of what holds it, at least outputHeight.
func readOutput(c *ui.Context, o *open, key, data string, height float32) {
	if len(data) < bigOutput {
		ui.Scroll(c).MaxHeight(textHeight).MinWidth(0).Children(func() {
			ui.Text(c, strings.TrimRight(data, "\n")).Font("Menlo").FontSize(11).TextColor(c.Theme().Text).Selectable()
		})
		return
	}
	o.init()
	out, ok := o.outputs[key]
	if !ok || out.n != len(data) {
		out = output{st: &editor.State{Buffer: editor.NewBuffer(data), ReadOnly: true}, n: len(data)}
		o.outputs[key] = out
	}
	view := editor.View(c, out.st).Radius(8)
	if height > 0 {
		view.Height(height)
	} else {
		view.Grow(1).MinHeight(outputHeight)
	}
}

func pretty(input json.RawMessage) string {
	var b bytes.Buffer
	if json.Indent(&b, input, "", "  ") != nil {
		return string(input)
	}
	return b.String()
}

// plan shows a plan's steps, checked off as they are done.
func plan(c *ui.Context, m model.Message) {
	t := c.Theme()
	ui.Column(c).Gap(4).Padding(8, 12).Radius(12).Background(t.Surface).Children(func() {
		ui.Text(c, locales.PlanHeading()).FontSize(12).Bold().TextColor(t.TextMuted)
		for i, it := range m.Plan {
			ui.Row(c).Key(i).Gap(6).AlignItems(ui.Center).Children(func() {
				symbol, color := "circle", t.TextMuted
				switch it.Status {
				case agent.PlanCompleted:
					symbol, color = "checkmark.circle.fill", t.Success
				case agent.PlanInProgress:
					symbol, color = "circle.dotted", t.Accent
				}
				icon(c, symbol).Size(13).Color(color)
				text := ui.Text(c, it.Text).TextColor(t.Text)
				if it.Status == agent.PlanCompleted {
					text.TextColor(t.TextMuted)
				}
			})
		}
	})
}
