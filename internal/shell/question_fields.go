package shell

import (
	"slices"
	"strconv"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

type questionDraft struct {
	single int // 0 is unanswered, options start at 1, and -1 is Other.
	multi  []bool
	other  bool
	text   string
	on     bool
	set    bool // distinguishes a boolean (or an empty default) from omission
}

func newQuestionDraft(q agent.Question) questionDraft {
	d := questionDraft{multi: make([]bool, len(q.Options))}
	if q.Field != nil && q.Field.Default != nil {
		d.set = true
		for i, o := range q.Options {
			if slices.Contains(q.Field.Default, o.Value) {
				if q.Multi {
					d.multi[i] = true
				} else {
					d.single = i + 1
				}
			}
		}
		if len(q.Options) == 0 && len(q.Field.Default) > 0 {
			d.text = q.Field.Default[0]
			d.on = d.text == "true"
		}
	}
	if q.Custom != nil && len(q.Custom.Field.Default) > 0 {
		d.text = q.Custom.Field.Default[0]
		if q.Multi {
			d.other = true
		} else {
			d.single = -1
		}
	}
	return d
}

func (d *questionDraft) usesText(q agent.Question) bool {
	if len(q.Options) == 0 {
		return q.Field == nil || q.Field.Type != agent.QuestionBoolean
	}
	return q.Other && (d.single == -1 || d.other)
}

func (d *questionDraft) collect(q agent.Question, answers map[string][]string) bool {
	if q.Field != nil && q.Field.Type == agent.QuestionBoolean {
		if d.set {
			answers[q.Key] = []string{strconv.FormatBool(d.on)}
		}
		return true
	}
	var values []string
	for i, o := range q.Options {
		if d.single == i+1 || d.multi[i] {
			values = append(values, o.Value)
		}
	}
	if d.usesText(q) {
		value := d.text
		if q.Field != nil && (q.Field.Type == agent.QuestionInteger || q.Field.Type == agent.QuestionNumber) {
			value = strings.TrimSpace(value)
		}
		filled := value != ""
		if q.Field == nil || q.Custom != nil {
			filled = strings.TrimSpace(value) != ""
		}
		if filled {
			if q.Custom != nil {
				answers[q.Custom.Key] = []string{value}
			} else {
				values = append(values, value)
			}
		} else if len(q.Options) > 0 {
			return false
		} else if d.set && value == "" && q.Field.Type == agent.QuestionString && !q.Field.Required {
			values = []string{""}
		}
	}
	if len(values) > 0 || (q.Multi && d.set) {
		answers[q.Key] = values
	}
	return true
}

func questionFields(c *ui.Context, card, index int, q agent.Question, d *questionDraft, answers map[string][]string) bool {
	t := c.Theme()
	valid := false
	ui.Column(c).Key(index).Gap(4).MinWidth(0).Children(func() {
		if q.Field == nil {
			if q.Header != "" {
				ui.Text(c, q.Header).FontSize(11).TextColor(t.TextMuted)
			}
			ui.Text(c, q.Text).Bold()
		} else {
			title := q.Header
			if q.Field.Required || (q.Custom != nil && q.Custom.Field.Required) {
				title = locales.QuestionRequired(title)
			}
			ui.Text(c, title).Bold()
			if q.Text != "" {
				ui.Text(c, q.Text).TextColor(t.TextMuted)
			}
		}
		questionChoices(c, card, index, q, d)
		if q.Field != nil && q.Field.Type == agent.QuestionBoolean {
			ui.Switch(c, &d.on).Label(locales.QuestionInputLabel(card, index)).OnChange(func() { d.set = true })
			if !d.set {
				ui.Text(c, locales.QuestionUnset()).FontSize(11).TextColor(t.TextMuted)
			}
		}
		if d.usesText(q) {
			field := q
			if q.Custom != nil {
				field = *q.Custom
				ui.Text(c, field.Header).FontSize(11).TextColor(t.TextMuted)
				if field.Text != "" {
					ui.Text(c, field.Text).FontSize(11).TextColor(t.TextMuted)
				}
			}
			questionInput(c, card, index, field, d)
		}
		if q.Field != nil && !q.Field.Required && ((q.Field.Type == agent.QuestionBoolean && d.set) ||
			(!q.Multi && d.single != 0 && (q.Custom == nil || !q.Custom.Field.Required))) {
			if ui.Button(c, locales.QuestionClear()).Label(locales.QuestionClearLabel(card, index)).Clicked() {
				d.single, d.on, d.set = 0, false, false
			}
		}
		valid = d.collect(q, answers)
		_, err := agent.QuestionContent([]agent.Question{q}, answers)
		if q.Field != nil && err != nil && (answers[q.Key] != nil || (q.Custom != nil && answers[q.Custom.Key] != nil)) {
			ui.Text(c, locales.QuestionInvalid()).FontSize(11).TextColor(t.TextMuted)
		}
		valid = valid && err == nil
	})
	return valid
}

func questionChoices(c *ui.Context, card, index int, q agent.Question, d *questionDraft) {
	if len(q.Options) == 0 {
		return
	}
	ui.RadioGroup(c, func() {
		for i, o := range q.Options {
			label := locales.QuestionChoiceLabel(card, index, i+1, o.Label)
			if q.Multi {
				ui.Checkbox(c, &d.multi[i], o.Label).Label(label).OnChange(func() { d.set = false })
			} else {
				ui.Radio(c, &d.single, i+1, o.Label).Label(label)
			}
			if o.Description != "" {
				ui.Text(c, o.Description).PaddingStart(24).FontSize(11).TextColor(c.Theme().TextMuted)
			}
		}
		if q.Other {
			label := locales.QuestionOtherLabel(card, index)
			if q.Multi {
				ui.Checkbox(c, &d.other, locales.QuestionOther()).Label(label)
			} else {
				ui.Radio(c, &d.single, -1, locales.QuestionOther()).Label(label)
			}
		}
	})
}

func questionInput(c *ui.Context, card, index int, q agent.Question, d *questionDraft) {
	placeholder := locales.QuestionInput()
	if q.Field != nil && (q.Field.Type == agent.QuestionNumber || q.Field.Type == agent.QuestionInteger) {
		placeholder = locales.QuestionNumberInput()
	}
	input := ui.TextInput(c, &d.text).Placeholder(placeholder).Label(locales.QuestionInputLabel(card, index)).
		OnChange(func() { d.set = false })
	if q.Secret {
		input.Password()
	}
	if q.Field != nil && (q.Field.Type == agent.QuestionNumber || q.Field.Type == agent.QuestionInteger) {
		// Keep the input as text so an empty number stays empty and large
		// integers retain their exact digits.
		input.Keyboard(ui.KeyboardDecimal)
	}
}
