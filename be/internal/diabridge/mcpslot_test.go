package diabridge

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// toolsByDescription maps each tool the gateway was sent from its description
// to the name it went under, so a test can follow a tool through a rename.
func toolsByDescription(t *testing.T, body map[string]any) map[string]map[string]any {
	t.Helper()
	tools, _ := body["tools"].([]any)
	out := make(map[string]map[string]any, len(tools))
	for _, raw := range tools {
		tool := raw.(map[string]any)
		desc, _ := tool["description"].(string)
		out[desc] = tool
	}
	return out
}

// dispatcherIn returns the tool that carries the MCP tools, found by the enum
// of tool names its schema offers.
func dispatcherIn(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	tools, _ := body["tools"].([]any)
	for _, raw := range tools {
		tool := raw.(map[string]any)
		schema, _ := tool["input_schema"].(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		if _, ok := props["tool"]; ok {
			return tool
		}
	}
	t.Fatalf("no dispatcher among the tools sent: %v", toolNames(t, body))
	return nil
}

func TestMCPToolsReachTheGatewayThroughOneSpareName(t *testing.T) {
	// The gateway refuses mcp__ names with "Request contains an unrecognized
	// tool" (measured against Dia's handler), so every MCP tool rides on one
	// whitelisted name instead of being dropped.
	b, seen := serveCompat(t, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n")

	postBack(t, b, `{"model":"claude-opus-4-8","tools":[
		{"name":"Bash","description":"bash","input_schema":{"type":"object"}},
		{"name":"ListMcpResourcesTool","description":"list resources","input_schema":{"type":"object"}},
		{"name":"Read","description":"read","input_schema":{"type":"object"}},
		{"name":"mcp__docs__query","description":"query docs","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}},
		{"name":"mcp__docs__resolve","description":"resolve id","input_schema":{"type":"object"}}]}`)

	body := decodeBody(t, *seen)
	for _, name := range toolNames(t, body) {
		if strings.HasPrefix(name, "mcp__") || !canonicalDiaTools[name] {
			t.Errorf("tool %q is not a name the gateway accepts", name)
		}
	}
	byDesc := toolsByDescription(t, body)
	if byDesc["read"]["name"] != "Read" || byDesc["bash"]["name"] != "Bash" {
		t.Errorf("the client's own tools lost their names: %v", toolNames(t, body))
	}
	dispatcher := dispatcherIn(t, body)
	enum := dispatcher["input_schema"].(map[string]any)["properties"].(map[string]any)["tool"].(map[string]any)["enum"]
	raw, _ := json.Marshal(enum)
	if string(raw) != `["ListMcpResourcesTool","mcp__docs__query","mcp__docs__resolve"]` {
		t.Errorf("dispatcher offers %s, want every MCP tool", raw)
	}
	desc, _ := dispatcher["description"].(string)
	if !strings.Contains(desc, "query docs") || !strings.Contains(desc, `"q"`) {
		t.Errorf("dispatcher description lacks a tool's description or schema: %s", desc)
	}
}

func TestARealToolKeepsItsNameWhenAFallbackIsDeclaredBeforeIt(t *testing.T) {
	// Claude Code declares its tools in alphabetical order, so LSP comes before
	// a real Grep and CronCreate before a real TodoWrite. First come, first
	// served handed the real tool's name to the stand-in and dropped the tool.
	b, seen := serveCompat(t, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n")

	postBack(t, b, `{"model":"claude-opus-4-8","tools":[
		{"name":"CronCreate","description":"cron","input_schema":{"type":"object"}},
		{"name":"LSP","description":"lsp","input_schema":{"type":"object"}},
		{"name":"Grep","description":"grep","input_schema":{"type":"object"}},
		{"name":"TodoWrite","description":"todo","input_schema":{"type":"object"}}]}`)

	byDesc := toolsByDescription(t, decodeBody(t, *seen))
	if byDesc["grep"]["name"] != "Grep" || byDesc["todo"]["name"] != "TodoWrite" {
		t.Errorf("real tools = grep:%v todo:%v, want Grep and TodoWrite", byDesc["grep"]["name"], byDesc["todo"]["name"])
	}
}

func TestWebAndMCPToolsTakeSpareNamesBeforeStandIns(t *testing.T) {
	// Only a few whitelisted names are left once Claude Code's own tools are
	// in. A stand-in such as LSP under Grep is worth less than WebSearch or the
	// MCP tools, which have no other way through.
	b, seen := serveCompat(t, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n")

	postBack(t, b, `{"model":"claude-opus-4-8","tools":[
		{"name":"Agent","description":"agent","input_schema":{"type":"object"}},
		{"name":"AskUserQuestion","description":"ask","input_schema":{"type":"object"}},
		{"name":"Bash","description":"bash","input_schema":{"type":"object"}},
		{"name":"CronCreate","description":"cron","input_schema":{"type":"object"}},
		{"name":"Edit","description":"edit","input_schema":{"type":"object"}},
		{"name":"ListAgents","description":"agents","input_schema":{"type":"object"}},
		{"name":"LSP","description":"lsp","input_schema":{"type":"object"}},
		{"name":"Read","description":"read","input_schema":{"type":"object"}},
		{"name":"Skill","description":"skill","input_schema":{"type":"object"}},
		{"name":"TaskCreate","description":"tc","input_schema":{"type":"object"}},
		{"name":"TaskGet","description":"tg","input_schema":{"type":"object"}},
		{"name":"TaskList","description":"tl","input_schema":{"type":"object"}},
		{"name":"TaskUpdate","description":"tu","input_schema":{"type":"object"}},
		{"name":"WebFetch","description":"fetch","input_schema":{"type":"object"}},
		{"name":"WebSearch","description":"search","input_schema":{"type":"object"}},
		{"name":"Write","description":"write","input_schema":{"type":"object"}},
		{"name":"mcp__docs__query","description":"query docs","input_schema":{"type":"object"}}]}`)

	body := decodeBody(t, *seen)
	byDesc := toolsByDescription(t, body)
	if byDesc["fetch"] == nil || byDesc["search"] == nil {
		t.Errorf("a web tool was dropped: %v", toolNames(t, body))
	}
	dispatcherIn(t, body)
	seenNames := map[string]bool{}
	for _, name := range toolNames(t, body) {
		if seenNames[name] {
			t.Errorf("name %q sent twice: %v", name, toolNames(t, body))
		}
		seenNames[name] = true
	}
}

func TestAnMCPCallInHistoryIsWrappedForTheDispatcher(t *testing.T) {
	// A past call has to read like the tool the model is offered now, or it
	// would learn a name the gateway refuses.
	b, seen := serveCompat(t, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n")

	postBack(t, b, `{"model":"claude-opus-4-8","tools":[
		{"name":"mcp__docs__query","description":"query docs","input_schema":{"type":"object"}}],
		"messages":[{"role":"assistant","content":[
			{"type":"tool_use","id":"t1","name":"mcp__docs__query","input":{"q":"go"}}]}]}`)

	body := decodeBody(t, *seen)
	slot := dispatcherIn(t, body)["name"]
	block := body["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	raw, _ := json.Marshal(block["input"])
	if block["name"] != slot || string(raw) != `{"input":{"q":"go"},"tool":"mcp__docs__query"}` {
		t.Errorf("history block = %v %s, want %v carrying the call", block["name"], raw, slot)
	}
}

// dispatchReply is the stream a model sends when it calls an MCP tool through
// the dispatcher named slot, with the input split over two deltas.
func dispatchReply(slot string) string {
	return strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"id":"m","model":"claude-opus-4-8"}}`,
		"",
		"event: content_block_start",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"` + slot + `","input":{}}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"tool\":\"mcp__docs__query\","}}`,
		"",
		"event: ping",
		`data: {"type":"ping"}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"input\":{\"q\":\"go\"}}"}}`,
		"",
		"event: content_block_stop",
		`data: {"type":"content_block_stop","index":0}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		"",
		"",
	}, "\n")
}

const oneMCPTool = `{"model":"claude-opus-4-8","stream":%s,"tools":[
	{"name":"mcp__docs__query","description":"query docs","input_schema":{"type":"object"}}]}`

func TestAStreamedDispatcherCallReachesTheClientAsItsMCPTool(t *testing.T) {
	b, _ := serveCompat(t, dispatchReply("Glob"))

	_, raw := postBack(t, b, strings.Replace(oneMCPTool, "%s", "true", 1))

	if strings.Contains(raw, `"name":"Glob"`) {
		t.Errorf("the dispatcher's name leaked to the client: %s", raw)
	}
	if !strings.Contains(raw, `"name":"mcp__docs__query"`) || !strings.Contains(raw, `"id":"toolu_1"`) {
		t.Errorf("stream does not open the MCP tool's block: %s", raw)
	}
	if !strings.Contains(raw, `"partial_json":"{\"q\":\"go\"}"`) {
		t.Errorf("stream does not carry the MCP tool's own input: %s", raw)
	}
	if !strings.Contains(raw, `"type":"content_block_stop"`) || !strings.Contains(raw, `"stop_reason":"tool_use"`) {
		t.Errorf("stream lost the events around the call: %s", raw)
	}
	if !strings.Contains(raw, "event: content_block_start\ndata: ") {
		t.Errorf("the start event lost its data line: %s", raw)
	}
}

func TestANonStreamingDispatcherCallReachesTheClientAsItsMCPTool(t *testing.T) {
	b, _ := serveCompat(t, dispatchReply("Glob"))

	_, raw := postBack(t, b, strings.Replace(oneMCPTool, "%s", "false", 1))

	var got struct {
		Content []struct {
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode assembled reply: %v (%s)", err, raw)
	}
	if len(got.Content) != 1 || got.Content[0].Name != "mcp__docs__query" || string(got.Content[0].Input) != `{"q":"go"}` {
		t.Errorf("assembled reply = %s, want mcp__docs__query with {\"q\":\"go\"}", raw)
	}
}

func TestADispatcherInputSentAsAStringIsStillUnwrapped(t *testing.T) {
	// Models sometimes stringify a nested object argument.
	tool, input, ok := unwrapDispatch(json.RawMessage(`{"tool":"mcp__docs__query","input":"{\"q\":\"go\"}"}`))
	if !ok || tool != "mcp__docs__query" || string(input) != `{"q":"go"}` {
		t.Errorf("unwrapDispatch = %q %s %v", tool, input, ok)
	}
}

func TestAStreamReadOneByteAtATimeKeepsEveryLineWhole(t *testing.T) {
	// A read that ends mid-line used to emit the half line as a line of its
	// own, splitting one data line in two and breaking the event.
	const line = `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"Bash","input":{}}}`
	in := "event: content_block_start\n" + line + "\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"
	tools := newToolReplies(toolRenames{names: map[string]string{"shell": "Bash"}})

	out, err := io.ReadAll(newReplyStream(iotest.OneByteReader(strings.NewReader(in)), tools))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := "event: content_block_start\n" + restoreStreamName(line, tools.names) + "\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"
	if string(out) != want {
		t.Errorf("stream =\n%q\nwant\n%q", out, want)
	}
}
