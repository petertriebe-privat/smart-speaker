package mcpservers

import "strings"

// A server with many tools is split into topics, so the search loads a few and not all of them
// (OpenAI advises fewer than ten in a namespace): by what a tool is about, the word after the verb
// ("search_workflows", "get_workflow_details": workflow), and a large topic into reading and changing.

const (
	topicMin = 3  // a smaller one goes to "other"
	topicMax = 10 // a larger one is split
)

// freeChanges run without a yes although their server marks them as changing: starting a flow the
// user has released to the assistant is what it is there for.
var freeChanges = []string{"execute_workflow"}

func topicOf(tool string) string {
	words := strings.Split(strings.ToLower(tool), "_")
	if len(words) < 2 {
		return "other"
	}
	word := strings.TrimSuffix(words[1], "s")
	if word == "" {
		return "other"
	}
	return word
}

func setTopics(list []offeredTool) {
	count := map[string]int{}
	for i := range list {
		list[i].Topic = topicOf(list[i].Tool)
		count[list[i].Topic]++
	}
	for i := range list {
		if count[list[i].Topic] < topicMin {
			list[i].Topic = "other"
		}
	}
	clear(count)
	for _, t := range list {
		count[t.Topic]++
	}
	for i, t := range list {
		if count[t.Topic] > topicMax {
			if t.Changes {
				list[i].Topic += "_change"
			} else {
				list[i].Topic += "_read"
			}
		}
	}
}

func (s *Service) topic(name string) string {
	t, _ := s.tool(name)
	return t.Topic
}

// changes: the tool waits for the user's yes (tools.Provider.Confirm).
func (s *Service) changes(name string) bool {
	t, _ := s.tool(name)
	return t.Changes
}

func (s *Service) tool(name string) (offeredTool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sv := range s.servers {
		for _, t := range sv.tools {
			if t.Name == name {
				return t, true
			}
		}
	}
	return offeredTool{}, false
}
