package aiproxy

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

type Message struct {
	Role string `json:"role"`
	Text string `json:"text,omitempty"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type timeline struct {
	instructions string
	messages     []Message
}

type object = map[string]any

func str(v any) string { s, _ := v.(string); return s }
func obj(v any) object { m, _ := v.(object); return m }
func list(v any) []any { a, _ := v.([]any); return a }

func content(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func messages(v any, role string) []Message {
	if s, ok := v.(string); ok {
		return []Message{{Role: role, Text: s}}
	}
	var result []Message
	for _, item := range list(v) {
		b := obj(item)
		r := str(b["role"])
		if r == "" {
			r = role
		}
		switch str(b["type"]) {
		case "input_text", "output_text", "text":
			result = append(result, Message{Role: r, Text: str(b["text"])})
		case "function_call", "tool_use":
			args := b["arguments"]
			if args == nil {
				args = b["input"]
			}
			result = append(result, Message{Role: "tool_call", Name: str(b["name"]), ID: cmp.Or(str(b["call_id"]), str(b["id"])), Text: content(args)})
		case "function_call_output", "tool_result":
			out := b["output"]
			if out == nil {
				out = b["content"]
			}
			result = append(result, Message{Role: "tool", ID: cmp.Or(str(b["call_id"]), str(b["tool_use_id"])), Text: content(out)})
		case "", "message":
			if r == "tool" {
				result = append(result, Message{Role: r, ID: str(b["tool_call_id"]), Text: content(b["content"])})
			} else {
				result = append(result, messages(b["content"], r)...)
			}
			for _, tool := range list(b["tool_calls"]) {
				f := obj(obj(tool)["function"])
				result = append(result, Message{Role: "tool_call", ID: str(obj(tool)["id"]), Name: str(f["name"]), Text: str(f["arguments"])})
			}
		}
	}
	return result
}

func (h *timeline) normalize(c *Call) {
	req, resp := c.Request, c.Response
	c.Request, c.Response = nil, nil
	if !c.Bodies {
		*h = timeline{}
		return
	}
	var input object
	if json.Unmarshal(req, &input) != nil || input == nil {
		c.Diagnostic = "unparsed request"
	}
	all := messages(input["system"], "system")
	all = append(all, messages(input["instructions"], "system")...)
	all = append(all, messages(input["input"], "user")...)
	all = append(all, messages(input["messages"], "user")...)
	var instructions []string
	var context []Message
	for _, m := range all {
		if m.Role == "system" || m.Role == "developer" {
			instructions = append(instructions, m.Text)
		} else {
			context = append(context, m)
		}
	}
	text := strings.Join(instructions, "\n")
	if text != h.instructions {
		c.InstructionsChanged = true
		c.Instructions = text
	}
	if len(context) >= len(h.messages) && slices.Equal(context[:len(h.messages)], h.messages) {
		c.Messages = context[len(h.messages):]
	} else {
		c.Messages = context
		c.Replaced = true
	}
	h.instructions, h.messages = text, context
	if len(resp) == 0 {
		return
	}
	var answer strings.Builder
	if c.Stream {
		c.streamAnswer(resp, &answer)
	} else {
		c.answer(resp, &answer, nil)
	}
	c.Answer = answer.String()
	if c.Answer == "" && len(c.Tools) == 0 && c.Status == "ok" && c.Route != "/v1/messages/count_tokens" && c.Diagnostic == "" {
		c.Diagnostic = "unrecognized response"
	}
}

func (c *Call) streamAnswer(resp []byte, answer *strings.Builder) {
	tools := make(toolDeltas)
	scan := bufio.NewScanner(bytes.NewReader(resp))
	scan.Buffer(nil, maxResponse)
	var event []byte
	for scan.Scan() {
		line := scan.Bytes()
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			event = append(event, data...)
			event = append(event, '\n')
		}
		if len(line) == 0 && len(event) > 0 {
			data := bytes.TrimSpace(event)
			if !bytes.Equal(data, []byte("[DONE]")) {
				c.answer(data, answer, tools)
			}
			event = event[:0]
		}
	}
	for _, tool := range tools {
		if tool.args.Len() > 0 {
			c.Tools[tool.pos].Text = tool.args.String()
		}
	}
	if len(event) > 0 || scan.Err() != nil {
		c.Diagnostic = "incomplete stream"
	}
}

type toolDelta struct {
	pos  int
	args strings.Builder
}

// Chat uses choice and tool indices. Anthropic uses only the block index.
type toolDeltas map[[2]float64]*toolDelta

func (c *Call) toolDelta(tools toolDeltas, choice, part object) {
	i, _ := choice["index"].(float64)
	j, _ := part["index"].(float64)
	key := [2]float64{i, j}
	tool, ok := tools[key]
	if !ok {
		tool = &toolDelta{pos: len(c.Tools)}
		tools[key] = tool
		c.Tools = append(c.Tools, Message{Role: "tool_call"})
	}
	m := &c.Tools[tool.pos]
	f := obj(part["function"])
	m.ID += str(part["id"])
	m.Name += str(f["name"])
	tool.args.WriteString(str(f["arguments"]))
}

func (c *Call) answer(data []byte, text *strings.Builder, tools toolDeltas) {
	var e object
	if json.Unmarshal(data, &e) != nil {
		c.Diagnostic = "unparsed response"
		return
	}
	block, _ := e["index"].(float64)
	blockKey := [2]float64{-1, block}
	switch str(e["type"]) {
	case "response.output_text.delta":
		text.WriteString(str(e["delta"]))
	case "content_block_delta":
		delta := obj(e["delta"])
		text.WriteString(str(delta["text"]))
		if tool := tools[blockKey]; tool != nil {
			tool.args.WriteString(str(delta["partial_json"]))
		}
	case "content_block_start":
		if tools != nil && str(obj(e["content_block"])["type"]) == "tool_use" {
			tools[blockKey] = &toolDelta{pos: len(c.Tools)}
		}
		c.parts(messages([]any{e["content_block"]}, "assistant"), text)
	case "response.completed":
		if text.Len() == 0 && len(c.Tools) == 0 {
			c.parts(messages(obj(e["response"])["output"], "assistant"), text)
		}
	case "response.output_item.done":
		if str(obj(e["item"])["type"]) == "function_call" {
			c.parts(messages([]any{e["item"]}, "assistant"), text)
		}
	default:
		c.parts(messages(e["output"], "assistant"), text)
		c.parts(messages(e["content"], "assistant"), text)
		for _, choice := range list(e["choices"]) {
			part := obj(choice)["message"]
			if part == nil {
				delta := obj(obj(choice)["delta"])
				if tools != nil {
					for _, tool := range list(delta["tool_calls"]) {
						c.toolDelta(tools, obj(choice), obj(tool))
					}
					delete(delta, "tool_calls")
				}
				part = delta
			}
			c.parts(messages([]any{part}, "assistant"), text)
		}
	}
}

func (c *Call) parts(parts []Message, text *strings.Builder) {
	for _, m := range parts {
		if m.Role == "tool_call" {
			c.Tools = append(c.Tools, m)
		} else {
			text.WriteString(m.Text)
		}
	}
}
