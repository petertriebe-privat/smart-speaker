package tools

import (
	"fmt"
	"strings"

	"echo-assistant/internal/prompts"
)

// Tool search (https://developers.openai.com/api/docs/guides/tools-tool-search): a request carries
// only the name and description of a namespace, and the model loads the tools in it when it needs
// one. So many more tools can be connected than fit into every request (206 tools were ~34000 input
// tokens, 30.12.2026). A call names the tool as before, so nothing changes in Call. What is used
// daily stays outside: a search costs a step.

// namespace: the tools of one group, in their order.
type namespace struct {
	name, about string
	names       []string
	functions   []any
}

type spaces struct {
	list []*namespace
}

// add takes the function into its provider's group; false if it belongs into every request.
func (s *spaces) add(p *Provider, function map[string]any) bool {
	if p.Group == nil || !prompts.Bool("TOOL_SEARCH", true) {
		return false
	}
	name := fmt.Sprint(function["name"])
	space, about := p.Group(name)
	if space == "" {
		return false
	}
	var to *namespace
	for _, n := range s.list {
		if n.name == space {
			to = n
		}
	}
	if to == nil {
		to = &namespace{name: space, about: about}
		s.list = append(s.list, to)
	}
	function["defer_loading"] = true
	to.names = append(to.names, name)
	to.functions = append(to.functions, function)
	return true
}

// tools: the namespaces and the search itself; none without a group.
func (s *spaces) tools() []any {
	if len(s.list) == 0 {
		return nil
	}
	var out []any
	for _, n := range s.list {
		out = append(out, map[string]any{"type": "namespace", "name": n.name,
			"description": n.about + " Tools: " + strings.Join(n.names, ", "), "tools": n.functions})
	}
	return append(out, map[string]any{"type": "tool_search"})
}

// Count: the tools of a list from Describe, those in namespaces included.
func Count(list []any) int {
	n := 0
	for _, t := range list {
		m, _ := t.(map[string]any)
		if inner, ok := m["tools"].([]any); ok {
			n += len(inner)
		} else if m["type"] != "tool_search" {
			n++
		}
	}
	return n
}
