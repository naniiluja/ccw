package translate

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func heal(t *testing.T, body string) (map[string]any, bool) {
	t.Helper()
	out, changed := HealAnthropic([]byte(body), false)
	if !changed {
		if string(out) != body {
			t.Fatalf("an untouched body must come back byte for byte:\n%s", out)
		}
		return nil, false
	}
	return mustJSON(t, out), true
}

func TestAHealthyAnthropicHistoryIsLeftAlone(t *testing.T) {
	_, changed := heal(t, `{"model":"m","max_tokens":9,"thinking":{"type":"enabled","budget_tokens":2000},"messages":[
	 {"role":"user","content":"go"},
	 {"role":"assistant","content":[{"type":"thinking","thinking":"hm","signature":"REAL"},{"type":"tool_use","id":"t1","name":"a","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"},{"type":"text","text":"more"}]}]}`)
	if changed {
		t.Error("a valid history was changed")
	}
}

func TestSystemTurnsReachTheSystemPrompt(t *testing.T) {
	// Claude Code puts the output style in a system turn; the Messages shape has
	// no such role, so dropping it lost the style on every Anthropic provider.
	out, changed := heal(t, `{"model":"m","system":[{"type":"text","text":"base"}],"messages":[
	 {"role":"system","content":"style one"},
	 {"role":"developer","content":[{"type":"text","text":"style two"}]},
	 {"role":"user","content":"hi"}]}`)
	if !changed {
		t.Fatal("a history with system turns was left alone")
	}
	var texts []string
	for _, s := range out["system"].([]any) {
		texts = append(texts, s.(map[string]any)["text"].(string))
	}
	if strings.Join(texts, "|") != "base|style one|style two" {
		t.Errorf("system = %v, want base then both leading turns in order", texts)
	}
	if msgs := out["messages"].([]any); len(msgs) != 1 || msgs[0].(map[string]any)["role"] != "user" {
		t.Errorf("messages = %v, want the one user turn", msgs)
	}
}

func messageTexts(out map[string]any) [][]string {
	var res [][]string
	for _, m := range list(out["messages"]) {
		var row []string
		for _, b := range anthropicBlocks(asObj(m)["content"]) {
			bb := asObj(b)
			if str(bb["type"]) == "text" {
				row = append(row, str(bb["text"]))
			} else {
				row = append(row, "<"+str(bb["type"])+">")
			}
		}
		res = append(res, row)
	}
	return res
}

func rem(s string) string { return "<system-reminder>\n" + s + "\n</system-reminder>" }

// The position matrix for a system turn after the first message: the system
// prompt stays untouched and the turn lands as its own block.
func TestAMidConversationSystemTurnBecomesATrailingBlockOfTheUserTurnBefore(t *testing.T) {
	tests := []struct {
		name, msgs string
		want       [][]string
	}{
		{"in the middle after a user turn",
			`[{"role":"user","content":[{"type":"text","text":"a"}]},{"role":"system","content":"S"},{"role":"assistant","content":"r"},{"role":"user","content":"b"}]`,
			[][]string{{"a", rem("S")}, {"r"}, {"b"}}},
		{"at the end",
			`[{"role":"user","content":"a"},{"role":"assistant","content":"r"},{"role":"user","content":"b"},{"role":"developer","content":"S"}]`,
			[][]string{{"a"}, {"r"}, {"b", rem("S")}}},
		{"two in a row stay two blocks",
			`[{"role":"user","content":"a"},{"role":"system","content":"S1"},{"role":"system","content":[{"type":"text","text":"S2","cache_control":{"type":"ephemeral"}}]}]`,
			[][]string{{"a", rem("S1"), rem("S2")}}},
		{"right after a tool_result user turn",
			`[{"role":"user","content":"a"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"x","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},{"role":"system","content":"S"}]`,
			[][]string{{"a"}, {"<tool_use>"}, {"<tool_result>", rem("S")}}},
		{"after an assistant turn it opens a user turn",
			`[{"role":"user","content":"a"},{"role":"assistant","content":"r"},{"role":"system","content":"S"}]`,
			[][]string{{"a"}, {"r"}, {rem("S")}}},
		{"an empty one is dropped",
			`[{"role":"user","content":"a"},{"role":"system","content":""},{"role":"assistant","content":"r"}]`,
			[][]string{{"a"}, {"r"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := heal(t, `{"model":"m","system":[{"type":"text","text":"base"}],"messages":`+tc.msgs+`}`)
			if !changed {
				t.Fatal("system turn left alone")
			}
			if got := messageTexts(out); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("messages = %q, want %q", got, tc.want)
			}
			if s := list(out["system"]); len(s) != 1 || str(asObj(s[0])["text"]) != "base" {
				t.Errorf("system = %v, want it untouched", out["system"])
			}
			for _, m := range list(out["messages"]) {
				for _, b := range list(asObj(m)["content"]) {
					if _, ok := asObj(b)["cache_control"]; ok {
						t.Errorf("a converted block kept cache_control: %v", b)
					}
				}
			}
		})
	}
}

// Request N+1 adds one system turn mid-conversation. Everything heal made of
// request N, up to the insertion point, must be a byte-exact prefix.
func TestAMidConversationSystemTurnKeepsThePriorPrefixByteForByte(t *testing.T) {
	head := `{"role":"system","content":"lead"},{"role":"user","content":[{"type":"text","text":"a"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"x","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`
	pre := `{"model":"m","tools":[{"name":"x"}],"system":[{"type":"text","text":"base"}],"messages":[`
	n, _ := HealAnthropic([]byte(pre+head+`]}`), false)
	n1, _ := HealAnthropic([]byte(pre+head+`,{"role":"system","content":"late"}]}`), false)
	var a, b map[string]json.RawMessage
	if json.Unmarshal(n, &a) != nil || json.Unmarshal(n1, &b) != nil {
		t.Fatal("bad json")
	}
	for _, k := range []string{"tools", "system"} {
		if string(a[k]) != string(b[k]) {
			t.Errorf("%s changed:\n%s\n%s", k, a[k], b[k])
		}
	}
	var ma, mb []json.RawMessage
	_ = json.Unmarshal(a["messages"], &ma)
	_ = json.Unmarshal(b["messages"], &mb)
	if len(ma) != len(mb) {
		t.Fatalf("turn count %d vs %d", len(ma), len(mb))
	}
	for i := 0; i < len(ma)-1; i++ {
		if string(ma[i]) != string(mb[i]) {
			t.Errorf("turn %d changed", i)
		}
	}
	var la, lb struct{ Content []json.RawMessage }
	_ = json.Unmarshal(ma[len(ma)-1], &la)
	_ = json.Unmarshal(mb[len(mb)-1], &lb)
	if len(lb.Content) != len(la.Content)+1 {
		t.Fatalf("last turn blocks %d vs %d, want one more", len(la.Content), len(lb.Content))
	}
	for i := range la.Content {
		if string(la.Content[i]) != string(lb.Content[i]) {
			t.Errorf("block %d of the last turn changed", i)
		}
	}
}

func TestAStringSystemPromptLeadsTheFoldedTurns(t *testing.T) {
	out, _ := heal(t, `{"model":"m","system":"base","messages":[
	 {"role":"system","content":"style"},{"role":"user","content":"hi"}]}`)
	system, _ := out["system"].([]any)
	if len(system) != 2 || system[0].(map[string]any)["text"] != "base" || system[1].(map[string]any)["text"] != "style" {
		t.Errorf("system = %v, want base then style", system)
	}
}

// The attribution block Claude Code prepends to the system prompt is stripped
// positionally by api.anthropic.com, so it has to stay the first entry and stay
// alone: a merged block that starts with the header is dropped whole. Folding a
// system turn must not reorder, merge into or move that entry.
func TestTheAttributionBlockStaysFirstWhenSystemTurnsAreFolded(t *testing.T) {
	const attribution = `x-anthropic-billing-header: cc_version=2.1.0; cc_entrypoint=cli; cch=0abc`
	// An array prompt keeps its entries as they came, so the attribution block is
	// first and alone; a string prompt arrives as one block and stays one block,
	// still first.
	for _, tc := range []struct {
		name   string
		system string
		want   []string
	}{
		{
			"an array prompt",
			`[{"type":"text","text":"` + attribution + `","cache_control":{"type":"ephemeral"}},{"type":"text","text":"base"}]`,
			[]string{attribution, "base", "style one", "style two"},
		},
		{
			"a string prompt",
			`"` + attribution + `\n\nYou are Claude."`,
			[]string{attribution + "\n\nYou are Claude.", "style one", "style two"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := heal(t, `{"model":"m","system":`+tc.system+`,"messages":[
			 {"role":"system","content":"style one"},
			 {"role":"developer","content":[{"type":"text","text":"style two"}]},
			 {"role":"user","content":"hi"}]}`)
			if !changed {
				t.Fatal("a history with system turns was left alone")
			}
			var got []string
			for _, s := range list(out["system"]) {
				got = append(got, str(asObj(s)["text"]))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("system = %q, want the attribution block first and alone, then what was there, then the turns", got)
			}
		})
	}
}

// An empty system turn contributes nothing, but it must not cost the request the
// system prompt it already carried: that prompt holds the attribution block, and
// dropping it is the one reshape the gateway docs warn about.
func TestAnEmptySystemTurnKeepsTheSystemPromptItFound(t *testing.T) {
	const attribution = "x-anthropic-billing-header: cc_version=2.1.0; cc_entrypoint=cli; cch=0abc"
	out, changed := heal(t, `{"model":"m","system":[{"type":"text","text":"`+attribution+`"}],"messages":[
	 {"role":"system","content":""},
	 {"role":"user","content":"hi"}]}`)
	if !changed {
		t.Fatal("the system turn was left in messages")
	}
	system := list(out["system"])
	if len(system) != 1 || str(asObj(system[0])["text"]) != attribution {
		t.Errorf("system = %v, want the attribution block kept on its own", out["system"])
	}
}

func TestAnEmptySystemTurnLeavesNoEmptyPrompt(t *testing.T) {
	out, _ := heal(t, `{"model":"m","messages":[{"role":"system","content":""},{"role":"user","content":"hi"}]}`)
	if _, ok := out["system"]; ok {
		t.Errorf("an empty system turn produced a system prompt: %v", out["system"])
	}
}

func TestAThinkingBlockWithNoSignatureIsDropped(t *testing.T) {
	m, changed := heal(t, `{"model":"m","max_tokens":9,"messages":[
	 {"role":"user","content":"go"},
	 {"role":"assistant","content":[{"type":"thinking","thinking":"from another provider","signature":""},{"type":"text","text":"hi"}]},
	 {"role":"user","content":"next"},
	 {"role":"assistant","content":[{"type":"thinking","thinking":"only thinking","signature":""}]},
	 {"role":"user","content":"again"}]}`)
	if !changed {
		t.Fatal("not healed")
	}
	got := j(m["messages"])
	if strings.Contains(got, "another provider") || strings.Contains(got, "only thinking") {
		t.Errorf("an unsigned thinking block was kept: %s", got)
	}
	// The assistant turn that held nothing else goes, and its neighbours merge.
	if strings.Count(got, `"role":"assistant"`) != 1 || !strings.Contains(got, `"text":"hi"`) {
		t.Errorf("messages = %s", got)
	}
}

func TestBrokenAnthropicToolPairsAreRepaired(t *testing.T) {
	m, changed := heal(t, `{"model":"m","max_tokens":9,"messages":[
	 {"role":"user","content":"go"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"a","input":{}},{"type":"tool_use","id":"t2","name":"b","input":{}}]},
	 {"role":"user","content":[{"type":"text","text":"note"},{"type":"tool_result","tool_use_id":"t2","content":"two"},{"type":"tool_result","tool_use_id":"gone","content":"stray"}]}]}`)
	if !changed {
		t.Fatal("not healed")
	}
	msgs := list(m["messages"])
	user := asObj(msgs[len(msgs)-1])
	blocks := list(user["content"])
	// t1 has no result and gets a placeholder; t2's result follows it; both lead
	// the turn, ahead of the note and the stray result turned into text.
	types := []string{}
	for _, b := range blocks {
		types = append(types, str(asObj(b)["type"])+":"+str(asObj(b)["tool_use_id"]))
	}
	if strings.Join(types, ",") != "tool_result:t1,tool_result:t2,text:,text:" {
		t.Fatalf("blocks = %v", types)
	}
	got := j(user["content"])
	if !strings.Contains(got, missingToolResult) || !strings.Contains(got, "[Tool Result (gone)]: stray") {
		t.Errorf("content = %s", got)
	}
}

func TestAToolUseWithNoNextTurnGetsAPlaceholderResult(t *testing.T) {
	m, changed := heal(t, `{"model":"m","max_tokens":9,"messages":[
	 {"role":"user","content":"go"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"a","input":{}}]}]}`)
	if !changed {
		t.Fatal("not healed")
	}
	msgs := list(m["messages"])
	if len(msgs) != 3 || !strings.Contains(j(msgs[2]), `"tool_use_id":"t1"`) {
		t.Errorf("messages = %s", j(m["messages"]))
	}
}

func TestThinkingIsSwitchedOffWhenAToolLoopHasNoThinkingBlock(t *testing.T) {
	m, changed := heal(t, `{"model":"m","max_tokens":9,"thinking":{"type":"enabled","budget_tokens":2000},"messages":[
	 {"role":"user","content":"go"},
	 {"role":"assistant","content":[{"type":"text","text":"calling"},{"type":"tool_use","id":"t1","name":"a","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`)
	if !changed {
		t.Fatal("not healed")
	}
	if _, has := m["thinking"]; has {
		t.Errorf("thinking left on: %s", j(m))
	}
}

func TestASystemTurnAfterAUserTurnStaysForAnthropic(t *testing.T) {
	// Claude Code 2.1.353 puts the effort of a turn on a system turn, which may
	// have no content at all.
	body := `{"model":"m","system":"base","messages":[
	 {"role":"user","content":"hi"},
	 {"role":"system","content":[],"output_config":{"effort":"medium"}},
	 {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},
	 {"role":"system","content":"late"}]}`
	if out, changed := HealAnthropic([]byte(body), true); changed || string(out) != body {
		t.Errorf("a history Anthropic accepts was changed:\n%s", out)
	}
}

func TestARepairKeepsTheSystemTurnsForAnthropic(t *testing.T) {
	out, changed := HealAnthropic([]byte(`{"model":"m","thinking":{"type":"adaptive"},"messages":[
	 {"role":"system","content":"lead"},
	 {"role":"user","content":"hi"},
	 {"role":"system","content":"mid","output_config":{"effort":"low"}},
	 {"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"t1","name":"f","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},
	 {"role":"system","content":"late"}]}`), true)
	if !changed {
		t.Fatal("the unsigned thinking and the leading system turn need a repair")
	}
	m := mustJSON(t, out)
	if m["thinking"] != nil {
		t.Error("a tool loop that lost its thinking block must run without thinking, a system turn at the end or not")
	}
	var roles []string
	for _, r := range m["messages"].([]any) {
		roles = append(roles, r.(map[string]any)["role"].(string))
	}
	if want := []string{"user", "system", "assistant", "user", "system"}; !slices.Equal(roles, want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	mid := m["messages"].([]any)[1].(map[string]any)
	if effort := mid["output_config"].(map[string]any)["effort"]; effort != "low" {
		t.Errorf("the turn's effort = %v, want low", effort)
	}
}
