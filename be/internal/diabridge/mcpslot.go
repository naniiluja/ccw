package diabridge

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MCP tools cannot reach Dia's gateway under their own names: it answers
// mcp__<server>__<tool> with "Request contains an unrecognized tool" like any
// name outside its whitelist, and there are far more MCP tools than spare
// whitelisted names. So every MCP tool rides on one spare name, a dispatcher
// whose input names the tool to call and carries that tool's own input. The
// dispatcher's description lists each tool with its description and schema, so
// the model still knows what it can call; the reply is unwrapped back into a
// call to the MCP tool itself (toolReplies.restore), so the client runs it as
// usual.

// dispatcherIntro opens the dispatcher's description.
const dispatcherIntro = "Calls one of the MCP tools listed below. The connection this " +
	"conversation goes through accepts only a fixed set of tool names, so every MCP " +
	"tool is reached through this one. Set `tool` to the tool's name and `input` to " +
	"its arguments, following that tool's input schema."

// isMCPTool reports whether a tool comes from an MCP server the client runs.
// Claude Code names those mcp__<server>__<tool>, and adds two tools of its own
// for MCP resources, which the gateway refuses as well.
func isMCPTool(name string) bool {
	if strings.HasPrefix(name, "mcp__") {
		return true
	}
	n := normalizedToolName(name)
	return n == "listmcpresourcestool" || n == "readmcpresourcetool"
}

// dispatcherTool builds the tool that carries the given MCP tools under slot.
// The output depends only on the tools, in their order, so the prefix the
// gateway caches stays the same from one request to the next.
func dispatcherTool(slot string, tools []map[string]any) map[string]any {
	names := make([]any, 0, len(tools))
	var desc strings.Builder
	desc.WriteString(dispatcherIntro)
	for _, t := range tools {
		name := t["name"].(string)
		names = append(names, name)
		about, _ := t["description"].(string)
		schema, err := json.Marshal(t["input_schema"])
		if err != nil {
			schema = []byte("{}")
		}
		fmt.Fprintf(&desc, "\n\n## %s\n%s\nInput schema: %s", name, strings.TrimSpace(about), schema)
	}
	return map[string]any{
		"name":        slot,
		"description": desc.String(),
		"input_schema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tool": map[string]any{
					"type":        "string",
					"enum":        names,
					"description": "Name of the MCP tool to call.",
				},
				"input": map[string]any{
					"type":        "object",
					"description": "Arguments for that tool, matching its input schema.",
				},
			},
			"required": []any{"tool", "input"},
		},
	}
}

// wrapMCPHistory rewrites past MCP calls in the message history into calls of
// the dispatcher, so the history reads like the tools the model is offered now.
func wrapMCPHistory(body map[string]any, slot string) {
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
			name, _ := block["name"].(string)
			if !isMCPTool(name) {
				continue
			}
			input := block["input"]
			if input == nil {
				input = map[string]any{}
			}
			block["name"] = slot
			block["input"] = map[string]any{"tool": name, "input": input}
		}
	}
}

// unwrapDispatch reads the MCP tool and its input out of a dispatcher call. It
// reports false when the input names no tool, which leaves the call as it came.
// A model sometimes sends the nested input as a JSON string, so a string that
// holds an object is read as that object.
func unwrapDispatch(input json.RawMessage) (string, json.RawMessage, bool) {
	var call struct {
		Tool  string          `json:"tool"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(input, &call) != nil || call.Tool == "" {
		return "", nil, false
	}
	inner := call.Input
	var text string
	if json.Unmarshal(inner, &text) == nil && json.Valid([]byte(text)) {
		inner = json.RawMessage(text)
	}
	if len(inner) == 0 || string(inner) == "null" || !json.Valid(inner) {
		inner = json.RawMessage("{}")
	}
	return call.Tool, inner, true
}
