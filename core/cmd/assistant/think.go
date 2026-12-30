package main

import (
	"log"
	"strings"
	"time"

	"echo-assistant/internal/agent"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
)

// think_harder: the backend in a conversation reasons little so it answers in seconds
// (live.delegationEffort). A task that needs careful thought goes from there to a second run
// with high reasoning and all tools (the user's wish, 16.10.2026: "Kann the assistant den Denkaufwand
// bei Bedarf hochsetzen?"). Slow: 30-90 s.
// thinkInstructions: THINK_HARDER_INSTRUCTIONS with the tool hints of TASK_INSTRUCTIONS (also for
// the background tasks, background.go).
func thinkInstructions() string {
	instructions := prompts.Text("THINK_HARDER_INSTRUCTIONS")
	const hintsHeading = "# Working with the tools" // TOOL_HINTS in prompts.h
	if hints := prompts.Text("TASK_INSTRUCTIONS"); strings.Contains(hints, hintsHeading) {
		instructions += hints[strings.Index(hints, hintsHeading):]
	} else {
		log.Printf("[Think] %q not in TASK_INSTRUCTIONS: the run goes without the tool hints", hintsHeading)
	}
	return instructions
}

func thinkHarderTool(a *agent.Agent) tools.Tool {
	return tools.Tool{
		Name: "think_harder",
		Description: "Two uses. (1) Careful thought while the user waits (30-90 s, say so): comparisons, plans, exact " +
			"calculations, or when they ask you to think it through („denk gründlich nach“). (2) quick true " +
			"(seconds): what none of your tools covers, above all the administration: people of the household, " +
			"welcome mails, sorting mail, connected services, pausing or running tasks, whole websites. Not for " +
			"what your own tools do (music, lights, the TV, the weather), and not when the user does not want to " +
			"wait (start_background_task). The run has all tools but does not know this conversation; its result " +
			"comes back to you as text.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"task": {"type": "string", "description": "the complete task in German"},
                           "quick": {"type": "boolean", "description": "true: no careful thought, only the further tools"}},
            "required": ["task"]}`,
		Channels: tools.Voice | tools.Console, // a conversation (and tests); the run itself does not hand on again
		Run: func(args map[string]any, ctx tools.Context) string {
			task := strings.TrimSpace(tools.String(args, "task"))
			if task == "" {
				return "Error: the task is missing"
			}
			instructions := thinkInstructions()
			effort := "high"
			if quick, _ := args["quick"].(bool); quick {
				effort = "low"
			}
			started := time.Now()
			out := a.Run(task, agent.Options{Instructions: instructions, Person: ctx.Person, Origin: ctx.Origin,
				Effort: effort, Exclude: []string{"think_harder"}, Asked: ctx.Asked})
			log.Printf("[Think] %.80q: %d s", task, int(time.Since(started).Seconds()))
			return out
		},
	}
}
