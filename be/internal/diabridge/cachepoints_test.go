package diabridge

import (
	"encoding/json"
	"reflect"
	"testing"
)

// jsonBody reads a JSON request into the generic form applyCompat works on.
func jsonBody(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("bad test body %q: %v", raw, err)
	}
	return m
}

// markedBlocks lists "message index/block index" for every cache_control marker
// in the messages, in order, so a test names exactly where the bridge put them.
func markedBlocks(body map[string]any) []string {
	var out []string
	messages, _ := body["messages"].([]any)
	for i, raw := range messages {
		msg, _ := raw.(map[string]any)
		blocks, _ := msg["content"].([]any)
		for j, b := range blocks {
			if bm, ok := b.(map[string]any); ok && bm["cache_control"] != nil {
				out = append(out, string(rune('0'+i))+"/"+string(rune('0'+j)))
			}
		}
	}
	return out
}

// conversation is user, assistant, user, assistant, user: the shape Claude Code
// sends mid-session, with no cache_control anywhere.
const conversation = `{"model":"claude-opus-5-5","messages":[
 {"role":"user","content":[{"type":"text","text":"q1"}]},
 {"role":"assistant","content":[{"type":"text","text":"a1"},{"type":"tool_use","id":"t1","name":"Bash","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},
 {"role":"assistant","content":[{"type":"text","text":"a2"}]},
 {"role":"user","content":[{"type":"text","text":"q2"},{"type":"text","text":"reminder"}]}]}`

func TestAnUnmarkedConversationGetsTwoMarkersAtItsTail(t *testing.T) {
	body := jsonBody(t, conversation)
	addCacheBreakpoints(body)
	// The last block of the last user turn, and of the user turn before it.
	if got, want := markedBlocks(body), []string{"2/0", "4/1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("markers at %v, want %v", got, want)
	}
	messages := body["messages"].([]any)
	last := messages[4].(map[string]any)["content"].([]any)[1].(map[string]any)
	if cc, _ := last["cache_control"].(map[string]any); cc["type"] != "ephemeral" || len(cc) != 1 {
		t.Errorf("marker = %v, want exactly {type: ephemeral}", last["cache_control"])
	}
}

func TestAMarkerTheClientPlacedIsLeftAlone(t *testing.T) {
	raw := `{"messages":[{"role":"user","content":[{"type":"text","text":"q1","cache_control":{"type":"ephemeral","ttl":"1h"}}]},
 {"role":"assistant","content":[{"type":"text","text":"a1"}]},
 {"role":"user","content":[{"type":"text","text":"q2"}]}]}`
	body := jsonBody(t, raw)
	addCacheBreakpoints(body)
	if got, want := markedBlocks(body), []string{"0/0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("markers at %v, want only the client's %v", got, want)
	}
	first := body["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if first["cache_control"].(map[string]any)["ttl"] != "1h" {
		t.Errorf("the client's marker was rewritten: %v", first["cache_control"])
	}
}

func TestMarkersAreAddedWithinTheBudgetOfThree(t *testing.T) {
	cases := []struct {
		name   string
		system string
		tools  string
		want   []string
	}{
		{"nothing else marked", `[{"type":"text","text":"s"}]`, `[]`, []string{"2/0", "4/1"}},
		{"one system marker leaves room for two", `[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}}]`, `[]`, []string{"2/0", "4/1"}},
		{"two system markers leave room for one", `[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}},{"type":"text","text":"s2","cache_control":{"type":"ephemeral"}}]`, `[]`, []string{"4/1"}},
		{"three markers already: add none", `[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}},{"type":"text","text":"s2","cache_control":{"type":"ephemeral"}}]`, `[{"name":"Bash","cache_control":{"type":"ephemeral"}}]`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := jsonBody(t, conversation)
			body["system"] = jsonBody(t, `{"s":`+tc.system+`}`)["s"]
			body["tools"] = jsonBody(t, `{"t":`+tc.tools+`}`)["t"]
			addCacheBreakpoints(body)
			if got := markedBlocks(body); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("markers at %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTheMarkerGoesOnABlockThatCanCarryIt(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"a string turn becomes a text block", `{"messages":[{"role":"user","content":"hello"}]}`, []string{"0/0"}},
		{"an empty trailing text block is skipped", `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"ok"},{"type":"text","text":""}]}]}`, []string{"0/0"}},
		{"an empty string turn gets no marker", `{"messages":[{"role":"user","content":""}]}`, nil},
		{"no messages at all", `{"model":"m"}`, nil},
		{"an assistant tail is not marked", `{"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"text","text":"a"}]}]}`, []string{"0/0"}},
		{"a single user turn takes a single marker", `{"messages":[{"role":"user","content":[{"type":"text","text":"q"}]}]}`, []string{"0/0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := jsonBody(t, tc.raw)
			addCacheBreakpoints(body)
			if got := markedBlocks(body); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("markers at %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAddingMarkersTwiceChangesNothingTheSecondTime(t *testing.T) {
	first := jsonBody(t, conversation)
	addCacheBreakpoints(first)
	once, _ := json.Marshal(first)
	addCacheBreakpoints(first)
	twice, _ := json.Marshal(first)
	if string(once) != string(twice) {
		t.Errorf("a second pass changed the request:\n%s\n%s", once, twice)
	}
}

func TestACompatPassKeepsTheMarkersOnTheTailAcrossTurns(t *testing.T) {
	// Request N and N+1 of one conversation: N+1 only appends. The markers move
	// to the new tail, and every block before the older marker is byte-identical,
	// which is what lets the cache entry written at N be read at N+1.
	turn := func(extra string) map[string]any {
		body := jsonBody(t, conversation)
		if extra != "" {
			msgs := body["messages"].([]any)
			msgs = append(msgs, jsonBody(t, `{"m":`+extra+`}`)["m"].([]any)...)
			body["messages"] = msgs
		}
		applyCompat(body)
		return body
	}
	n := turn("")
	next := turn(`[{"role":"assistant","content":[{"type":"text","text":"a3"}]},{"role":"user","content":[{"type":"text","text":"q3"}]}]`)
	if got, want := markedBlocks(n), []string{"2/0", "4/1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("request N markers at %v, want %v", got, want)
	}
	if got, want := markedBlocks(next), []string{"4/1", "6/0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("request N+1 markers at %v, want %v", got, want)
	}
}
