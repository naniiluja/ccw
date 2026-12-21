package diabridge

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// toolReplies puts the tool calls in a Dia reply back into the caller's names.
type toolReplies struct {
	// names maps a Dia tool name to the caller's name for it.
	names map[string]string
	// dispatcher is the name the MCP tools were sent under, or "".
	dispatcher string
}

// newToolReplies returns the reply side of the renames applyCompat made.
func newToolReplies(r toolRenames) *toolReplies {
	return &toolReplies{names: reverseMapping(r.names), dispatcher: r.dispatcher}
}

// active reports whether any reply needs rewriting at all, so a request whose
// names all went through untouched streams back byte for byte.
func (t *toolReplies) active() bool {
	return t != nil && (len(t.names) > 0 || t.dispatcher != "")
}

// restore returns the caller's name and input for a tool call the model made
// under name. A dispatcher call becomes a call of the MCP tool it names.
func (t *toolReplies) restore(name string, input json.RawMessage) (string, json.RawMessage) {
	if t == nil {
		return name, input
	}
	if t.dispatcher != "" && name == t.dispatcher {
		if tool, inner, ok := unwrapDispatch(input); ok {
			return tool, inner
		}
		return name, input
	}
	if original, ok := t.names[name]; ok {
		return original, input
	}
	return name, input
}

// replyStream rewrites a Dia SSE reply into the caller's tool names while
// passing every other byte through in order. It works on whole lines only, so
// a line that arrives over several reads is never split.
//
// A dispatcher call cannot be renamed at its content_block_start, because the
// MCP tool it calls is only named inside the input that streams after it. Its
// block is therefore held until content_block_stop and then sent as one start,
// one delta carrying the MCP tool's input, and one stop. Events that arrive
// while it is held, such as a ping, are dropped: they carry nothing the reply
// needs.
type replyStream struct {
	src   *bufio.Reader
	tools *toolReplies
	out   []byte
	call  *heldCall
	err   error
}

// heldCall is a dispatcher block collected until it closes.
type heldCall struct {
	index int
	start map[string]any
	input strings.Builder
	raw   []byte
	done  bool
}

// newReplyStream wraps a Dia reply body.
func newReplyStream(body io.Reader, tools *toolReplies) *replyStream {
	return &replyStream{src: bufio.NewReaderSize(body, 32<<10), tools: tools}
}

// Read returns the next rewritten bytes of the reply.
func (r *replyStream) Read(p []byte) (int, error) {
	for len(r.out) == 0 && r.err == nil {
		line, err := r.src.ReadString('\n')
		if line != "" {
			r.feed(line)
		}
		if err != nil {
			r.flushHeld()
			r.err = err
		}
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	if len(r.out) == 0 {
		return n, r.err
	}
	return n, nil
}

// feed handles one line, which ends in a newline unless the stream ended
// without one.
func (r *replyStream) feed(line string) {
	if r.call != nil {
		r.hold(line)
		return
	}
	text, newline := strings.CutSuffix(line, "\n")
	if r.opensDispatch(text) {
		r.call.raw = append(r.call.raw, line...)
		return
	}
	r.out = append(r.out, restoreStreamName(text, r.tools.names)...)
	if newline {
		r.out = append(r.out, '\n')
	}
}

// opensDispatch starts holding a block when text is the content_block_start of
// a dispatcher call.
func (r *replyStream) opensDispatch(text string) bool {
	if r.tools.dispatcher == "" || !strings.Contains(text, `"content_block_start"`) {
		return false
	}
	payload, ok := strings.CutPrefix(text, "data: ")
	if !ok {
		return false
	}
	var event sseEvent
	if json.Unmarshal([]byte(payload), &event) != nil || event.Type != "content_block_start" ||
		event.ContentBlock.Type != "tool_use" || event.ContentBlock.Name != r.tools.dispatcher {
		return false
	}
	var start map[string]any
	if json.Unmarshal([]byte(payload), &start) != nil {
		return false
	}
	r.call = &heldCall{index: event.Index, start: start}
	return true
}

// hold collects one line of a held dispatcher block. The blank line that ends
// its content_block_stop event releases it.
func (r *replyStream) hold(line string) {
	c := r.call
	text := strings.TrimSuffix(line, "\n")
	if c.done {
		r.release()
		if strings.TrimSpace(text) != "" {
			r.feed(line)
		}
		return
	}
	c.raw = append(c.raw, line...)
	payload, ok := strings.CutPrefix(text, "data: ")
	if !ok {
		return
	}
	var event sseEvent
	if json.Unmarshal([]byte(payload), &event) != nil || event.Index != c.index {
		return
	}
	switch event.Type {
	case "content_block_delta":
		c.input.WriteString(event.Delta.PartialJSON)
	case "content_block_stop":
		c.done = true
	}
}

// release sends the held block as a call of the MCP tool it names. A call that
// names no tool is sent as it came, so nothing the model said is lost.
func (r *replyStream) release() {
	c := r.call
	r.call = nil
	tool, input, ok := unwrapDispatch(json.RawMessage(c.input.String()))
	block, isBlock := c.start["content_block"].(map[string]any)
	if !ok || !isBlock {
		r.out = append(r.out, c.raw...)
		return
	}
	block["name"] = tool
	block["input"] = map[string]any{}
	start, _ := json.Marshal(c.start)
	delta, _ := json.Marshal(map[string]any{
		"type": "content_block_delta", "index": c.index,
		"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)},
	})
	stop, _ := json.Marshal(map[string]any{"type": "content_block_stop", "index": c.index})
	// The event line of the start went out before the block was held, so the
	// start resumes at its data line.
	r.out = fmt.Appendf(r.out, "data: %s\n\nevent: content_block_delta\ndata: %s\n\nevent: content_block_stop\ndata: %s\n\n",
		start, delta, stop)
}

// flushHeld sends a block still held when the stream ends: released when it
// closed, as it came when the stream was cut inside it.
func (r *replyStream) flushHeld() {
	if r.call == nil {
		return
	}
	if r.call.done {
		r.release()
		return
	}
	r.out = append(r.out, r.call.raw...)
	r.call = nil
}
