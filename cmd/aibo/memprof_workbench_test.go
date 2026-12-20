package main

import (
	"testing"

	"github.com/chldu2000/aibo/internal/workbench"
)

func TestWorkbenchColumns(t *testing.T) {
	s := workbench.MemoryStats{
		ContentTracked: true, ContentBytes: 10, LoadedSessions: 6,
		MessageBytes: workbench.MessageBytes{
			TextBytes: 1, ThinkingBytes: 2, ToolInputBytes: 3, ToolOutputBytes: 4, RawBytes: 5,
		},
	}
	want := map[string]string{
		"wb_content_bytes": "10", "wb_text_bytes": "1", "wb_thinking_bytes": "2",
		"wb_tool_input_bytes": "3", "wb_tool_output_bytes": "4", "wb_raw_bytes": "5",
	}
	dst := make([]string, len(workbenchColumns))
	for _, tracked := range []bool{true, false} {
		s.ContentTracked = tracked
		writeWorkbenchStats(dst, s)
		got := map[string]string{}
		for i, col := range workbenchColumns {
			got[col.Name] = dst[i]
		}
		if got["wb_sessions_loaded"] != "6" {
			t.Fatal(got)
		}
		for name, v := range want {
			if !tracked {
				v = ""
			}
			if val, ok := got[name]; !ok || val != v {
				t.Errorf("%s: want %q in %v", name, v, got)
			}
		}
	}
}
