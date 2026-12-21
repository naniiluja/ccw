package translate

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// missingToolResult answers a call whose result the history does not hold; a
// chat provider refuses a tool call left without an answer.
const missingToolResult = "[no result: the tool call was interrupted]"

// healChatMessages runs healToolPairs over a chat history built as []any.
func healChatMessages(msgs []any) []any {
	if len(msgs) == 0 {
		return msgs
	}
	objs := make([]obj, len(msgs))
	for i, m := range msgs {
		objs[i] = asObj(m)
	}
	healed := healToolPairs(objs)
	out := make([]any, len(healed))
	for i, m := range healed {
		out[i] = m
	}
	return out
}

// healToolPairs gives every tool call an answer right after its assistant
// turn, and turns a result with no call into user text: a chat provider
// refuses a history where the two do not pair.
func healToolPairs(msgs []obj) []obj {
	var out, deferred []obj
	var pending []string // call ids of the last assistant turn still unanswered
	waiting := func(id string) int {
		for i, p := range pending {
			if p == id {
				return i
			}
		}
		return -1
	}
	orphan := func(m obj) obj {
		label := "[Tool Result]"
		if id := str(m["tool_call_id"]); id != "" {
			label = "[Tool Result (" + id + ")]"
		}
		return obj{"role": "user", "content": label + ": " + str(m["content"])}
	}
	flush := func() {
		for _, id := range pending {
			out = append(out, obj{"role": "tool", "tool_call_id": id, "content": missingToolResult})
		}
		pending = nil
		for _, m := range deferred {
			out = append(out, orphan(m))
		}
		deferred = nil
	}
	for _, m := range msgs {
		if str(m["role"]) == "tool" {
			id := str(m["tool_call_id"])
			if id == "" && len(pending) > 0 {
				id = pending[0]
				m["tool_call_id"] = id
			}
			switch i := waiting(id); {
			case i >= 0:
				pending = append(pending[:i], pending[i+1:]...)
				out = append(out, m)
			case len(pending) > 0:
				deferred = append(deferred, m)
			default:
				out = append(out, orphan(m))
			}
			continue
		}
		flush()
		if calls := list(m["tool_calls"]); len(calls) > 0 {
			for _, raw := range calls {
				c := asObj(raw)
				if str(c["id"]) == "" {
					c["id"] = newID("call_")
				}
				pending = append(pending, str(c["id"]))
			}
		}
		out = append(out, m)
	}
	flush()
	return out
}

// HealAnthropic repairs a Messages request that Anthropic would refuse, before
// it goes to an Anthropic upstream untouched otherwise. Claude Code trims and
// compacts history, and an earlier turn may have been answered by another
// provider, so a history can arrive with:
//   - a thinking block whose signature is empty (ccw issues those for a
//     provider that has none; Anthropic verifies signatures and refuses them);
//   - a tool_use with no tool_result, or a tool_result with no tool_use;
//   - a tool_result that does not lead its user turn, or a tool result split
//     across two user turns;
//   - thinking on, in a tool loop whose last assistant turn does not open with
//     a thinking block.
//
// keepSystem says the upstream takes a system turn after a user turn, which
// api.anthropic.com does and other Messages endpoints refuse or ignore; see
// foldSystemTurns.
//
// It returns the repaired body and true, or the body as it came and false when
// there was nothing to repair.
func HealAnthropic(body []byte, keepSystem bool) ([]byte, bool) {
	in, err := decode(body)
	if err != nil {
		return body, false
	}
	raw, ok := in["messages"].([]any)
	if !ok {
		return body, false
	}
	raw, folded := foldSystemTurns(in, raw, keepSystem)
	msgs, changed := healTurns(raw)
	changed = changed || folded
	out, paired := pairToolResults(msgs)
	changed = changed || paired
	if dropStaleThinking(in, out) {
		changed = true
	}

	if !changed {
		return body, false
	}
	healed := make([]any, len(out))
	for i, m := range out {
		healed[i] = m
	}
	in["messages"] = healed
	b, err := json.Marshal(in)
	if err != nil {
		return body, false
	}
	return b, true
}

// foldSystemTurns moves the system and developer turns of a conversation out
// of messages, and returns the turns that remain.
//
// Claude Code sends its output style and similar instructions as a turn with
// role "system". The Messages shape has no such role, so healTurns would drop
// it and the model would answer without the instructions.
//
// A turn before the first user or assistant turn joins the top-level system
// prompt, in order: it is there from the first request, so the prompt prefix
// stays stable. A later turn must not touch the system prompt, because editing
// it invalidates the prompt cache of everything after it. It becomes its own
// text block, wrapped in <system-reminder>, at the end of the user turn right
// before it (after any tool_result), or a user turn of its own when none
// precedes; the bytes of that block never change in later requests.
//
// Claude Code also puts its attribution block, the text starting with
// "x-anthropic-billing-header", first in the system prompt. api.anthropic.com
// strips it positionally, so folding appends and never merges into it, and a
// turn with no text of its own leaves that prompt exactly as it came.
//
// With keepSystem, a system turn that follows a user turn stays where it is.
// Claude Code puts the effort of a turn in it (output_config), and the API binds
// thinking to the exact history, so a rewritten turn can cost both.
func foldSystemTurns(in obj, raw []any, keepSystem bool) ([]any, bool) {
	var extra []any
	kept := make([]any, 0, len(raw))
	found := false
	for _, r := range raw {
		m := asObj(r)
		role := str(m["role"])
		if role != "system" && role != "developer" {
			kept = append(kept, r)
			continue
		}
		if keepSystem && role == "system" && followsUser(kept) {
			kept = append(kept, r)
			continue
		}
		found = true
		if len(kept) == 0 {
			for _, b := range anthropicBlocks(m["content"]) {
				if blk := asObj(b); str(blk["type"]) == "text" && str(blk["text"]) != "" {
					extra = append(extra, blk)
				}
			}
			continue
		}
		if blk := reminderBlock(m["content"]); blk != nil {
			kept = appendReminder(kept, blk)
		}
	}
	if !found {
		return raw, false
	}
	in["system"] = foldedPrompt(in["system"], extra)
	if in["system"] == nil {
		delete(in, "system")
	}
	return kept, true
}

// followsUser reports whether the last turn is a user turn, or a system turn
// kept after one.
func followsUser(kept []any) bool {
	if len(kept) == 0 {
		return false
	}
	role := str(asObj(kept[len(kept)-1])["role"])
	return role == "user" || role == "system"
}

// foldedPrompt appends the leading system turns to the prompt the request
// carried, keeping an array prompt as an array; nil means no prompt at all.
func foldedPrompt(system any, extra []any) any {
	var prompt []any
	switch s := system.(type) {
	case string:
		if s != "" {
			extra = append([]any{obj{"type": "text", "text": s}}, extra...)
		}
		prompt = extra
	case []any:
		prompt = append(s, extra...)
	default:
		prompt = extra
	}
	if len(prompt) == 0 {
		return nil
	}
	return prompt
}

// reminderBlock writes a mid-conversation system turn as one text block, or
// nil when the turn has no text. The block carries no cache_control of its
// own, which keeps the request inside the four-breakpoint limit.
func reminderBlock(content any) obj {
	var parts []string
	for _, b := range anthropicBlocks(content) {
		if blk := asObj(b); str(blk["type"]) == "text" && str(blk["text"]) != "" {
			parts = append(parts, str(blk["text"]))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return obj{"type": "text", "text": "<system-reminder>\n" + strings.Join(parts, "\n\n") + "\n</system-reminder>"}
}

// appendReminder puts the block last in the user turn that ends kept, or in a
// new user turn when the last kept turn is not a user turn.
func appendReminder(kept []any, blk obj) []any {
	if n := len(kept); n > 0 {
		if last := asObj(kept[n-1]); str(last["role"]) == "user" {
			content := append(anthropicBlocks(last["content"]), blk)
			kept[n-1] = withContent(last, content)
			return kept
		}
	}
	return append(kept, obj{"role": "user", "content": []any{blk}})
}

// healTurns drops turns that are neither user, assistant nor a system turn
// foldSystemTurns kept, and thinking blocks with no signature, and merges adjacent user turns so that a
// tool_result split into a later turn still finds its tool_use. It reports
// whether anything changed.
func healTurns(raw []any) ([]obj, bool) {
	changed := false
	var msgs []obj
	for _, r := range raw {
		m := asObj(r)
		role := str(m["role"])
		if role != "user" && role != "assistant" && role != "system" {
			changed = true
			continue
		}
		content := m["content"]
		if blocks, isList := content.([]any); isList && role == "assistant" {
			kept := dropUnsignedThinking(blocks)
			if len(kept) != len(blocks) {
				changed, content = true, kept
			}
			if len(kept) == 0 {
				changed = true
				continue
			}
		}
		if n := len(msgs); role == "user" && n > 0 && str(msgs[n-1]["role"]) == "user" {
			msgs[n-1]["content"] = append(anthropicBlocks(msgs[n-1]["content"]), anthropicBlocks(content)...)
			changed = true
			continue
		}
		msgs = append(msgs, withContent(m, content))
	}
	return msgs, changed
}

// dropUnsignedThinking returns the blocks without the thinking blocks whose
// signature is empty; the kept blocks are the same values, not copies.
func dropUnsignedThinking(blocks []any) []any {
	kept := make([]any, 0, len(blocks))
	for _, b := range blocks {
		if bb := asObj(b); str(bb["type"]) == "thinking" && str(bb["signature"]) == "" {
			continue
		}
		kept = append(kept, b)
	}
	return kept
}

// pairToolResults gives every tool_use a tool_result at the head of the next
// user turn, adding a user turn when none follows. It reports whether
// anything changed.
func pairToolResults(msgs []obj) ([]obj, bool) {
	changed := false
	var out []obj
	for i, m := range msgs {
		if str(m["role"]) == "system" {
			out = append(out, m)
			continue
		}
		if str(m["role"]) == "assistant" {
			out = append(out, m)
			if ids := toolUseIDs(m["content"]); len(ids) > 0 && (i+1 >= len(msgs) || str(msgs[i+1]["role"]) != "user") {
				out = append(out, obj{"role": "user", "content": placeholderResults(ids)})
				changed = true
			}
			continue
		}
		var pending []string
		if n := len(out); n > 0 && str(out[n-1]["role"]) == "assistant" {
			pending = toolUseIDs(out[n-1]["content"])
		}
		healed, c := pairUserTurn(m, pending)
		out = append(out, healed)
		changed = changed || c
	}
	return out, changed
}

// pairUserTurn puts the results of the pending calls first in a user turn, in
// call order, with a placeholder for a missing one, and turns any other
// tool_result into text. A turn that needs no repair comes back as it came.
func pairUserTurn(m obj, pending []string) (obj, bool) {
	changed := false
	blocks := anthropicBlocks(m["content"])
	results := map[string]any{}
	var rest []any
	sawResult := false
	for _, b := range blocks {
		bb := asObj(b)
		if str(bb["type"]) != "tool_result" {
			rest = append(rest, b)
			continue
		}
		sawResult = true
		if id := str(bb["tool_use_id"]); slices.Contains(pending, id) && results[id] == nil {
			results[id] = b
			continue
		}
		rest = append(rest, obj{"type": "text", "text": toolResultText(bb)})
		changed = true
	}
	if !sawResult && len(pending) == 0 {
		return m, changed
	}
	var content []any
	for _, id := range pending {
		if r := results[id]; r != nil {
			content = append(content, r)
		} else {
			content = append(content, placeholderResult(id))
			changed = true
		}
	}
	content = append(content, rest...)
	if sameBlocks(content, blocks) {
		return m, changed
	}
	if len(content) == 0 {
		content = []any{obj{"type": "text", "text": "(empty)"}}
	}
	return withContent(m, content), true
}

// dropStaleThinking removes thinking from a request that has it on in a tool
// loop whose last assistant turn does not open with thinking: Anthropic
// refuses that, so this one request runs without thinking. It reports whether
// it removed it.
func dropStaleThinking(in obj, out []obj) bool {
	for len(out) > 0 && str(out[len(out)-1]["role"]) == "system" {
		out = out[:len(out)-1]
	}
	if t := str(asObj(in["thinking"])["type"]); t == "" || t == "disabled" || len(out) < 2 {
		return false
	}
	last, before := out[len(out)-1], out[len(out)-2]
	first := anthropicBlocks(before["content"])
	if str(last["role"]) != "user" || !hasBlockOfType(last["content"], "tool_result") ||
		str(before["role"]) != "assistant" || len(first) == 0 {
		return false
	}
	if ft := str(asObj(first[0])["type"]); ft == "thinking" || ft == "redacted_thinking" {
		return false
	}
	delete(in, "thinking")
	return true
}

// anthropicBlocks reads message content, a string or a list, as a list of blocks.
func anthropicBlocks(content any) []any {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []any{obj{"type": "text", "text": c}}
	case []any:
		return slices.DeleteFunc(slices.Clone(c), func(b any) bool { return b == nil })
	}
	return nil
}

func withContent(m obj, content any) obj {
	c := make(obj, len(m))
	for k, v := range m {
		c[k] = v
	}
	c["content"] = content
	return c
}

func toolUseIDs(content any) []string {
	var ids []string
	for _, b := range anthropicBlocks(content) {
		if bb := asObj(b); str(bb["type"]) == "tool_use" && str(bb["id"]) != "" {
			ids = append(ids, str(bb["id"]))
		}
	}
	return ids
}

func hasBlockOfType(content any, typ string) bool {
	for _, b := range anthropicBlocks(content) {
		if str(asObj(b)["type"]) == typ {
			return true
		}
	}
	return false
}

func placeholderResult(id string) obj {
	return obj{"type": "tool_result", "tool_use_id": id, "content": missingToolResult}
}

func placeholderResults(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = placeholderResult(id)
	}
	return out
}

// sameBlocks reports whether two block lists hold the very same blocks in the
// same order: a turn that needed no repair comes out as it went in.
func sameBlocks(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		ma, mb := asObj(a[i]), asObj(b[i])
		if ma == nil || mb == nil || reflect.ValueOf(ma).Pointer() != reflect.ValueOf(mb).Pointer() {
			return false
		}
	}
	return true
}

// toolResultText writes a result that has no call as text, so its content is
// not lost with the block.
func toolResultText(b obj) string {
	label := "[Tool Result"
	if id := str(b["tool_use_id"]); id != "" {
		label += " (" + id + ")"
	}
	var text string
	switch c := b["content"].(type) {
	case string:
		text = c
	case []any:
		parts := make([]string, len(c))
		for i, p := range c {
			switch pb := asObj(p); str(pb["type"]) {
			case "text":
				parts[i] = str(pb["text"])
			case "image":
				parts[i] = "[image omitted]"
			default:
				j, _ := json.Marshal(p)
				parts[i] = string(j)
			}
		}
		text = strings.Join(parts, "\n")
	case nil:
	default:
		j, _ := json.Marshal(c)
		text = string(j)
	}
	return label + "]: " + text
}
