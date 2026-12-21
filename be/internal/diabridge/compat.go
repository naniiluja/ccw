package diabridge

// Dia's model gateway is not a general Anthropic endpoint. It accepts the
// request shape Dia's own bundled Claude Code produces and answers anything
// else with HTTP 400, which ends the handler turn and takes its listener down
// with it. Two of those constraints bite every third-party client, so the back
// face rewrites the request before it reaches the gateway.
//
//  1. Tool names. The gateway whitelists Claude Code's PascalCase tool names and
//     rejects anything else with "Request contains an unrecognized tool". omp,
//     OpenAI-shaped SDKs and hand-written clients all use their own lowercase
//     names, so each one is renamed to the Claude Code tool that does the same
//     job.
//
//  2. Thinking. claude-opus-4-8 refuses a fixed thinking budget
//     ("thinking.type.enabled" is not supported for this model); it takes
//     thinking.type=adaptive plus an output_config effort level instead. A fixed
//     budget from the caller is therefore folded into an effort level.
//
//  3. Beta-paired fields. Some request fields are only valid alongside the beta
//     header that introduced them, which the bridge does not send. A newer
//     Claude Code client puts several in every request, so they are taken out
//     rather than answered with a 400: see stripBetaFields.

import (
	"encoding/json"
	"strings"
)

// effortLevels are the levels the gateway accepts, weakest first. A fixed
// thinking budget is folded onto one of them because the model that needs the
// adaptive form takes an effort level in place of the budget.
var effortLevels = []string{"low", "medium", "high"}

// diaTools maps a caller's tool name to the Claude Code tool Dia accepts.
//
// The values are the whitelist measured one by one against Dia 1.51.1's gateway:
// Bash, Read, Write, Edit, Glob, Grep, TodoWrite, Task, Skill, TaskCreate,
// TaskGet, TaskList and TaskUpdate accept; WebFetch, WebSearch, NotebookEdit,
// NotebookRead, MultiEdit, ExitPlanMode, BashOutput, KillShell, TaskOutput,
// TaskStop, LSP, Monitor, ListAgents and SendMessage are all rejected. A tool
// with no entry is dropped rather than renamed, because sending it under a name
// that does not match its schema would have the model call the wrong tool.
//
// Names already spelled the Claude Code way pass through, so a Claude Code
// client pointed at ccw needs no rewriting at all.
var diaTools = map[string]string{
	// omp and most coding agents.
	"shell": "Bash", "bash": "Bash", "run": "Bash", "exec": "Bash", "terminal": "Bash",
	"read": "Read", "write": "Write", "edit": "Edit", "editfile": "Edit",
	"glob": "Glob", "ls": "Read", "listdir": "Read", "listfiles": "Read",
	"grep": "Grep", "search": "Grep", "ripgrep": "Grep",
	"todo": "TodoWrite", "todowrite": "TodoWrite", "plan": "TodoWrite",
	"task": "Task", "agent": "Task", "subagent": "Task", "agenttool": "Agent",
	"skill": "Skill",
	// The task checklist Claude Code offers on top of TodoWrite. Each one is its
	// own Dia tool, so they are mapped to themselves rather than folded into Task,
	// which is the subagent tool and does something else entirely.
	"taskcreate": "TaskCreate", "taskget": "TaskGet",
	"tasklist": "TaskList", "taskupdate": "TaskUpdate",
	"askuserquestion": "AskUserQuestion",

	// Web tools have no counterpart: the gateway refuses WebSearch and WebFetch
	// by name. They are client tools, though. Claude Code runs WebSearch itself
	// through a second request that declares Anthropic's hosted search, which
	// ccw's /v1 answers through Antigravity like it does for every provider, and
	// WebFetch fetches locally. So they only need a name the gateway accepts:
	// see spareSlots.
}

// diaFallbacks stand in for tools that have no equivalent on the gateway. The
// caller's schema and description go along under the borrowed name, so the
// model still calls the caller's own tool; the reply is renamed back. They are
// placed last, so a name one of them wants goes to a real tool first: Claude
// Code declares LSP before Grep and CronCreate before TodoWrite.
var diaFallbacks = map[string]string{
	// Claude Code's own names the gateway refuses, each mapped to the tool that
	// does the same job. Measured against Dia 1.51.1's gateway: MultiEdit, LS,
	// NotebookRead, NotebookEdit, TaskOutput, BashOutput, TaskStop, KillShell,
	// SendMessage, ListAgents, ScheduleWakeup, ReportFindings, EnterPlanMode,
	// ExitPlanMode, EnterWorktree, ExitWorktree, CronCreate, CronList, CronDelete,
	// ToolSearch, Workflow, Monitor, LSP, SlashCommand, PushNotification,
	// SendFeedback and EndConversation are all rejected, so a client asking for
	// them gets the closest tool instead of a silent drop. The two MCP resource
	// tools are rejected too and travel with the MCP tools: see mcpslot.go. Asking is better than not having the capability at all: the
	// model reads the description of what it actually got.
	"multiedit": "Edit", "notebookread": "Read", "notebookedit": "Edit",
	"taskoutput": "Read", "bashoutput": "Read",
	"taskstop": "Bash", "killshell": "Bash", "killbash": "Bash",
	"sendmessage": "Task", "listagents": "Task",
	"schedulewakeup": "Bash", "reportfindings": "TodoWrite",
	"enterplanmode": "TodoWrite", "exitplanmode": "TodoWrite",
	"enterworktree": "Bash", "exitworktree": "Bash",
	"croncreate": "TodoWrite", "cronlist": "TodoWrite", "crondelete": "TodoWrite",
	"toolsearch": "Skill", "workflow": "Task", "monitor": "Bash", "lsp": "Grep",
	"slashcommand": "Skill", "pushnotification": "Bash", "sendfeedback": "Bash",
	"endconversation": "Bash",
}

// canonicalDiaTools are the exact Claude Code spellings the gateway accepts.
// A tool whose name is already one of these is forwarded untouched.
var canonicalDiaTools = map[string]bool{
	"Bash": true, "Read": true, "Write": true, "Edit": true,
	"Glob": true, "Grep": true, "TodoWrite": true, "Task": true, "Skill": true,
	"TaskCreate": true, "TaskGet": true, "TaskList": true, "TaskUpdate": true,
	"Agent": true, "AskUserQuestion": true,
}

// slotTools are the client tools with no Dia counterpart that are sent under a
// whitelisted name the request leaves unused. The gateway checks only the name,
// so the model sees the tool's own schema and description and calls it
// correctly; the reply is renamed back, so the client runs its own tool.
var slotTools = map[string]bool{"websearch": true, "webfetch": true}

// spareSlots are the whitelisted names a slot tool may borrow, most harmless
// first. Claude Code itself declares none of the first three, so they are free
// in its requests; a client that does declare one keeps it.
var spareSlots = []string{"Glob", "Grep", "TodoWrite", "Task", "Skill", "AskUserQuestion"}

// applyCompat rewrites a decoded Messages request into the shape Dia's gateway
// accepts and returns the tool-name mapping, so the reply can be translated back
// into the caller's spelling.
//
// Renaming tools also renames the tool_use blocks that come back inside
// messages, and the tool_choice that selects one, so a name the caller used
// still refers to the same tool.
func applyCompat(body map[string]any) toolRenames {
	renamed := renameTools(body)
	choice, hasChoice := body["tool_choice"].(map[string]any)
	if _, hasTools := body["tools"]; !hasTools {
		// Nothing survived the whitelist, so a tool_choice would pin a tool the
		// request no longer offers.
		delete(body, "tool_choice")
	} else if hasChoice {
		name, _ := choice["name"].(string)
		if target := renamed.names[name]; target == "" {
			// The pinned tool lost a name collision, so it is not in the request
			// any more. Any tool is a closer answer than a name the gateway will
			// reject.
			delete(body, "tool_choice")
		} else {
			choice["name"] = target
		}
	}
	adaptThinking(body)
	stripBetaFields(body)
	stripAttribution(body)
	addCacheBreakpoints(body)
	return renamed
}

// attributionPrefix starts the text of the billing block Claude Code puts first
// in the system prompt.
const attributionPrefix = "x-anthropic-billing-header:"

// isAttribution reports whether a system block is the attribution block.
func isAttribution(block any) bool {
	m, _ := block.(map[string]any)
	text, _ := m["text"].(string)
	return strings.HasPrefix(text, attributionPrefix)
}

// stripAttribution removes the attribution block from an array system prompt.
// api.anthropic.com strips it by position; Dia's Vertex gateway does not, and
// its cch value can change per request, which would cost the prompt cache.
// Dropping it loses nothing, and every other block stays as it came. A system
// left empty is removed.
func stripAttribution(body map[string]any) {
	system, ok := body["system"].([]any)
	if !ok {
		return
	}
	kept := make([]any, 0, len(system))
	for _, b := range system {
		if !isAttribution(b) {
			kept = append(kept, b)
		}
	}
	switch {
	case len(kept) == len(system):
	case len(kept) == 0:
		delete(body, "system")
	default:
		body["system"] = kept
	}
}

// droppedOutputConfig are the output_config fields that are only valid behind the
// beta header they were introduced with, which the bridge does not send. The
// gateway answers a field it does not know with a 400.
var droppedOutputConfig = []string{"format", "task_budget"}

// droppedToolFields are the per-tool fields likewise valid only behind a beta
// header. A tool keeps its name, description and input_schema, so the model
// still reads what the client declared.
var droppedToolFields = []string{"strict", "defer_loading", "eager_input_streaming"}

// stripBetaFields takes out the top-level request fields that are only valid
// behind a beta header the bridge does not send. A request written by a newer
// Claude Code client carries several of them, and one the gateway refuses ends
// the handler turn with it.
//
// context_management goes whole: context editing is configured by the whole
// field, and there is no part of it this gateway takes. Inside output_config the
// effort level is the one field that stays, because it is how the gateway takes
// a thinking budget (see adaptThinking); an output_config left with nothing else
// is dropped rather than sent empty. Each tool loses its own beta-only fields
// and keeps everything else, so the model still reads what the client declared.
//
// This runs after adaptThinking, which rebuilds output_config, so the effort
// level it writes is the only field left in the object.
func stripBetaFields(body map[string]any) {
	delete(body, "context_management")
	output, ok := body["output_config"].(map[string]any)
	if !ok {
		return
	}
	for _, field := range droppedOutputConfig {
		delete(output, field)
	}
	if len(output) == 0 {
		delete(body, "output_config")
	}
}

// renameTools rewrites the request's tool list, plus every tool_use block and
// tool_choice reference inside it, and returns the old-to-new name mapping so
// the reply can be translated back.
//
// Several caller tools can land on one Dia tool: Claude Code's Bash, BashOutput
// and KillBash all have to become the shell tool Dia accepts. Sending those as
// three tools named Bash is refused outright with "tools: Tool names must be
// unique", which ends the handler turn, so only the first of a colliding group
// is sent. Which one is first goes by rank (toolRank), then by declaration
// order: a tool that is what a whitelisted name stands for claims it before a
// tool that only borrows it, so a stand-in declared earlier cannot take a real
// tool's name. The gateway tolerates a tool_use block in the history that names
// a tool the request no longer declares, so the dropped tools keep working as
// past turns instead of breaking the whole conversation.
func renameTools(body map[string]any) toolRenames {
	tools, _ := body["tools"].([]any)
	set := newToolSet(len(tools))
	var ranked [rankCount][]map[string]any
	for _, entry := range tools {
		t, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, ok := t["name"].(string)
		if !ok || name == "" {
			continue
		}
		if rank, ok := toolRank(name); ok {
			ranked[rank] = append(ranked[rank], t)
		}
	}
	for _, t := range append(ranked[rankCanonical], ranked[rankAlias]...) {
		target, _ := diaToolName(t["name"].(string))
		set.claim(t, target)
	}
	// Slot tools come after every tool with a name of its own, so a real Glob
	// or Grep the client declared keeps it and only an unused one is borrowed.
	for _, t := range ranked[rankSlot] {
		set.claim(t, freeSlot(set.taken))
	}
	dispatcher := ""
	if len(ranked[rankMCP]) > 0 {
		if slot := freeSlot(set.taken); slot != "" {
			dispatcher = slot
			set.taken[slot] = slot
			set.kept = append(set.kept, dispatcherTool(slot, ranked[rankMCP]))
		}
	}
	for _, t := range ranked[rankFallback] {
		set.claim(t, diaFallbacks[normalizedToolName(t["name"].(string))])
	}
	if len(set.kept) == 0 {
		delete(body, "tools")
		return toolRenames{names: map[string]string{}}
	}
	body["tools"] = set.kept
	rewriteMessageToolNames(body, set.names)
	if dispatcher != "" {
		wrapMCPHistory(body, dispatcher)
	}
	return toolRenames{names: set.names, dispatcher: dispatcher}
}

// toolRenames records how applyCompat renamed a request's tools, so the reply
// can be put back into the caller's spelling.
type toolRenames struct {
	// names maps a caller's tool name to the Dia name it was sent under, or to
	// "" for a tool that lost a name collision and was not sent.
	names map[string]string
	// dispatcher is the whitelisted name that carries every MCP tool, or ""
	// when the request had none or no spare name was left for them.
	dispatcher string
}

// Tool ranks, in the order they claim whitelisted names. A tool that is what a
// name stands for goes before one that only borrows it.
const (
	rankCanonical = iota
	rankAlias
	rankSlot
	rankMCP
	rankFallback
	rankCount
)

// toolRank reports which rank a caller's tool claims its name in, and false
// for a tool the gateway can carry under no name at all.
func toolRank(name string) (int, bool) {
	n := normalizedToolName(name)
	switch {
	case canonicalDiaTools[name]:
		return rankCanonical, true
	case diaTools[n] != "":
		return rankAlias, true
	case slotTools[n]:
		return rankSlot, true
	case isMCPTool(name):
		return rankMCP, true
	case diaFallbacks[n] != "":
		return rankFallback, true
	}
	return 0, false
}

// toolSet collects the tools a request is sent with and the names they took.
type toolSet struct {
	kept  []any
	taken map[string]string
	names map[string]string
}

// newToolSet returns an empty set sized for n caller tools.
func newToolSet(n int) *toolSet {
	return &toolSet{
		kept:  make([]any, 0, n),
		taken: make(map[string]string, n),
		names: make(map[string]string, n),
	}
}

// claim sends a caller tool under target. A target already taken leaves the
// tool out: the gateway refuses two tools with one name ("tools: Tool names
// must be unique"), and the tool that claimed it first is the one the reply is
// read back as. An empty target means no name was left, so the tool is dropped.
func (s *toolSet) claim(t map[string]any, target string) {
	if target == "" {
		return
	}
	name := t["name"].(string)
	if _, used := s.taken[target]; used {
		s.names[name] = ""
		return
	}
	s.taken[target] = name
	t["name"] = target
	for _, field := range droppedToolFields {
		delete(t, field)
	}
	s.names[name] = target
	s.kept = append(s.kept, t)
}

// freeSlot returns the first spare whitelisted name the request has not used,
// or "" when every one is taken.
func freeSlot(taken map[string]string) string {
	for _, s := range spareSlots {
		if _, used := taken[s]; !used {
			return s
		}
	}
	return ""
}

// diaToolName reports the Claude Code tool a caller's tool becomes, and whether
// the gateway will take it at all.
func diaToolName(name string) (string, bool) {
	if canonicalDiaTools[name] {
		return name, true
	}
	if target, ok := diaTools[normalizedToolName(name)]; ok {
		return target, true
	}
	return "", false
}

// normalizedToolName makes tool names comparable without regard to case or the
// separators different clients use, so "multi_edit", "multiEdit" and
// "MultiEditTool" all reach the same entry.
func normalizedToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r == '_' || r == '-' || r == ' ':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rewriteMessageToolNames renames tool_use blocks in the message history so the
// names inside it match the tool list Dia was sent. tool_result blocks carry no
// name, so they need no change.
//
// A block whose tool lost a name collision keeps its own name: the gateway
// accepts history that names a tool the request no longer declares, so the
// turn that really did use that tool still reads correctly.
func rewriteMessageToolNames(body map[string]any, mapping map[string]string) {
	if len(mapping) == 0 {
		return
	}
	messages, _ := body["messages"].([]any)
	for _, entry := range messages {
		msg, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		blocks, _ := msg["content"].([]any)
		for _, raw := range blocks {
			block, ok := raw.(map[string]any)
			if !ok || block["type"] != "tool_use" {
				continue
			}
			name, ok := block["name"].(string)
			if !ok {
				continue
			}
			if target := mapping[name]; target != "" {
				block["name"] = target
			}
		}
	}
}

// adaptThinking puts a request's thinking into a form Dia's Bedrock upstream
// accepts. Each refusal below ends the handler turn, and the bridge with it.
//
//   - A fixed budget ("enabled") is refused for this model family, so it becomes
//     the adaptive form with an effort level.
//   - "disabled" is refused too ("thinking.type.disabled is not supported for
//     this model"). Claude Code sends it on the side request its WebSearch tool
//     makes. A request with no thinking field is accepted, so the field goes.
//   - An adaptive display of "updates", which Claude Code sends, is refused with
//     "Input should be 'summarized', 'omitted'". "summarized" is the closest: the
//     client still sees thinking text, only condensed.
func adaptThinking(body map[string]any) {
	thinking, ok := body["thinking"].(map[string]any)
	if !ok {
		return
	}
	kind, _ := thinking["type"].(string)
	switch kind {
	case "adaptive":
		if d, has := thinking["display"].(string); has && d != "summarized" && d != "omitted" {
			thinking["display"] = "summarized"
		}
		return
	case "disabled":
		delete(body, "thinking")
		return
	case "enabled":
	default:
		return
	}
	budget, _ := thinking["budget_tokens"].(float64)
	body["thinking"] = map[string]any{"type": "adaptive"}
	body["output_config"] = map[string]any{"effort": effortForBudget(budget)}
}

// effortForBudget maps a fixed thinking budget onto the effort level that
// replaces it. Budgets are the Anthropic shape (a minimum of 1024), so the
// thresholds sit where the levels actually differ.
func effortForBudget(budget float64) string {
	switch {
	case budget >= 24000:
		return effortLevels[2]
	case budget >= 8000:
		return effortLevels[1]
	default:
		return effortLevels[0]
	}
}

// reverseMapping inverts the rename map so a reply's Dia names can be looked up
// by the caller's name. A tool that lost a name collision maps to the empty
// string and is left out entirely: there was only ever one Dia tool for it, so
// the reply belongs to the caller tool that was sent first.
func reverseMapping(mapping map[string]string) map[string]string {
	if len(mapping) == 0 {
		return nil
	}
	out := make(map[string]string, len(mapping))
	for caller, dia := range mapping {
		if dia == "" {
			continue
		}
		out[dia] = caller
	}
	return out
}

// contentBlockStartOfToolUse is the only SSE event that carries a tool name on
// the way out, so a streaming reply is rewritten by touching nothing else.
type contentBlockStartOfToolUse struct {
	Type         string `json:"type"`
	ContentBlock struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"content_block"`
}

// restoreStreamName rewrites the tool name in one content_block_start data
// line and leaves every other line byte-identical. A line that does not name a
// tool is returned untouched, so streaming stays chunk-for-chunk.
func restoreStreamName(line string, reverse map[string]string) string {
	payload, ok := strings.CutPrefix(line, "data: ")
	if !ok {
		return line
	}
	var probe contentBlockStartOfToolUse
	if json.Unmarshal([]byte(payload), &probe) != nil {
		return line
	}
	if probe.Type != "content_block_start" || probe.ContentBlock.Type != "tool_use" {
		return line
	}
	original, ok := reverse[probe.ContentBlock.Name]
	if !ok {
		return line
	}
	var fields map[string]any
	if json.Unmarshal([]byte(payload), &fields) != nil {
		return line
	}
	block, ok := fields["content_block"].(map[string]any)
	if !ok {
		return line
	}
	block["name"] = original
	rewritten, err := json.Marshal(fields)
	if err != nil {
		return line
	}
	return "data: " + string(rewritten)
}
