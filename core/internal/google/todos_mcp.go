package google

import (
	"cmp"
	"fmt"
	"strings"

	"echo-assistant/internal/tools"
)

// The to-do lists over Google's Tasks MCP server (workspace.go). Its task ids are not those of the
// Tasks REST API, so a to-do's id for the model and the affairs is "mcp:<list id>/<task id>"; an
// id without the prefix is from the REST time and still goes over REST (the REST client) while
// that is allowed. Missing on the MCP server (/mcp/v1self): making a task list and delete_task
// (v1 only, an approval by form elicitation): both stay on REST; a delete finds the REST task by
// list and title. A task's date is its scheduledDate (what the Tasks app shows as the date, the
// REST API's "due"); deadlineDate is read when there is no scheduled date.

const mcpTodoPrefix = "mcp:"

func mcpTodoID(list, task string) string { return mcpTodoPrefix + list + "/" + task }

// viaMCP: the id is one of the MCP server's.
func viaMCP(id string) bool { return strings.HasPrefix(id, mcpTodoPrefix) }

// TodoRefCurrent: the to-do id is of the backend in use now (MCP or REST), so a list of open
// to-dos can tell whether it is still open. Ids from before the switch are not judged.
func (a *Account) TodoRefCurrent(id string) bool {
	ws, _ := a.workspace()
	return viaMCP(id) == (ws != nil)
}

func mcpTaskLists(ws *Workspace) ([]taskList, error) {
	answer, err := ws.mcpCall("tasks", "list_task_lists", map[string]any{"pageSize": 100})
	if err != nil {
		return nil, err
	}
	var found []taskList
	for _, l := range listOf(answer, "taskLists", "items") {
		found = append(found, taskList{digS(l, "id"), digS(l, "title")})
	}
	return found, nil
}

// mcpFindList: findList over MCP; a missing list is made over REST, then found again by title.
func (a *Account) mcpFindList(ws *Workspace, name string, make bool) (taskList, error) {
	all, err := mcpTaskLists(ws)
	if err != nil {
		return taskList{}, err
	}
	for _, candidate := range all {
		if name == "" || strings.EqualFold(candidate.Title, name) {
			return candidate, nil
		}
	}
	if name == "" || !make {
		var names []string
		for _, candidate := range all {
			names = append(names, "\""+candidate.Title+"\"")
		}
		return taskList{}, fmt.Errorf("Error: no list \"%s\" (lists: %s)", name, strings.Join(names, ", "))
	}
	if err := a.tasks("POST", "/users/@me/lists", map[string]any{"title": name}, nil); err != nil {
		return taskList{}, err
	}
	if all, err = mcpTaskLists(ws); err != nil {
		return taskList{}, err
	}
	for _, candidate := range all {
		if strings.EqualFold(candidate.Title, name) {
			return candidate, nil
		}
	}
	return taskList{}, fmt.Errorf("Error: the list \"%s\" was made but is not listed yet; try again", name)
}

// restShape: an MCP task in the REST API's shape (describeTask, the agenda).
func restShape(task map[string]any) map[string]any {
	out := map[string]any{"id": digS(task, "id"), "title": digS(task, "title"), "notes": digS(task, "description"),
		"deleted": digB(task, "deleted")}
	day := digS(task, "scheduledDate")
	if day == "" {
		day = digS(task, "deadlineDate")
	}
	if day != "" {
		out["due"] = day + "T00:00:00.000Z"
	}
	if digB(task, "completed") {
		out["status"] = "completed"
	} else {
		out["status"] = "needsAction"
	}
	return out
}

// mcpTasks: list_tasks with filter, up to 5 pages of 100.
func mcpTasks(ws *Workspace, filter map[string]any) ([]map[string]any, error) {
	var out []map[string]any
	token := ""
	for page := 0; page < 5; page++ {
		args := map[string]any{"filter": filter, "pageSize": maxTasks}
		if token != "" {
			args["pageToken"] = token
		}
		answer, err := ws.mcpCall("tasks", "list_tasks", args)
		if err != nil {
			return nil, err
		}
		for _, t := range listOf(answer, "tasks", "items") {
			if m, ok := t.(map[string]any); ok && !digB(m, "deleted") {
				out = append(out, m)
			}
		}
		if token = digS(answer, "nextPageToken"); token == "" {
			break
		}
	}
	return out, nil
}

func (a *Account) mcpListTodos(ws *Workspace, name string, done bool) string {
	var selected []taskList
	if name != "" {
		list, err := a.mcpFindList(ws, name, false)
		if err != nil {
			return err.Error()
		}
		selected = []taskList{list}
	} else {
		var err error
		if selected, err = mcpTaskLists(ws); err != nil {
			return err.Error()
		}
	}
	state := "UNCOMPLETED"
	if done {
		state = "ALL"
	}
	text := ""
	for _, list := range selected {
		items, err := mcpTasks(ws, map[string]any{"taskListId": list.ID, "state": state})
		if err != nil {
			return err.Error()
		}
		text += "List \"" + list.Title + "\""
		if len(items) > 0 {
			text += ":\n"
		} else {
			text += ": empty\n"
		}
		for _, task := range items {
			text += describeTask(restShape(task), mcpTodoPrefix+list.ID)
		}
	}
	if text == "" {
		return "No to-do lists."
	}
	return text
}

func (a *Account) mcpAddTodo(ws *Workspace, listName, title, notes, due string) string {
	list, err := a.mcpFindList(ws, listName, true)
	if err != nil {
		return err.Error()
	}
	answer, err := mcpCreateTask(ws, list.ID, title, notes, due)
	if err != nil {
		return err.Error()
	}
	return "Added to \"" + list.Title + "\":\n" + describeTask(restShape(answer), mcpTodoPrefix+list.ID)
}

// mcpCreateTask: create_task; due "YYYY-MM-DD" or "".
func mcpCreateTask(ws *Workspace, listID, title, notes, due string) (map[string]any, error) {
	args := map[string]any{"taskListId": listID, "title": title}
	if notes != "" {
		args["description"] = notes
	}
	if due != "" {
		args["scheduledDate"] = due
	}
	return ws.mcpCall("tasks", "create_task", args)
}

// mcpChangeTodo: change_todo for an MCP id.
func (a *Account) mcpChangeTodo(ws *Workspace, id string, args map[string]any) string {
	listID, taskID, ok := splitTaskID(strings.TrimPrefix(id, mcpTodoPrefix))
	if !ok {
		return "Error: id as in list_todos"
	}
	action, _ := argString(args, "action")
	var answer map[string]any
	var err error
	prefix := "Changed:\n"
	switch action {
	case "delete":
		return a.mcpDeleteTodo(ws, listID, taskID)
	case "complete":
		answer, err = ws.mcpCall("tasks", "complete_task", map[string]any{"taskId": taskID})
		prefix = "Done:\n"
	case "reopen":
		answer, err = ws.mcpCall("tasks", "uncomplete_task", map[string]any{"taskId": taskID})
		prefix = "Open again:\n"
	case "edit":
		change := map[string]any{"taskId": taskID}
		if s, ok := argString(args, "title"); ok {
			change["title"] = s
		}
		if s, ok := argString(args, "notes"); ok {
			change["description"] = s
		}
		if due, ok := argString(args, "due"); ok {
			if due != "" && dueValue(due) == "" {
				return "Error: due as YYYY-MM-DD, '' removes it"
			}
			change["scheduledDate"] = due // "" clears it
		}
		if len(change) == 1 {
			return "Error: nothing to change given"
		}
		answer, err = ws.mcpCall("tasks", "update_task", change)
	default:
		return "Error: action is complete, reopen, edit or delete"
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return "Error: no such task (call list_todos first)"
		}
		return err.Error()
	}
	if digB(answer, "deleted") {
		return "Error: this task was deleted"
	}
	return prefix + describeTask(restShape(answer), mcpTodoPrefix+listID)
}

// mcpDeleteTodo: delete_task is not on /mcp/v1self: the REST client deletes the task with the
// same title in the list with the same title, if there is exactly one.
func (a *Account) mcpDeleteTodo(ws *Workspace, listID, taskID string) string {
	task, err := ws.mcpCall("tasks", "get_task", map[string]any{"taskId": taskID})
	if err != nil {
		return err.Error()
	}
	lists, err := mcpTaskLists(ws)
	if err != nil {
		return err.Error()
	}
	listTitle := ""
	for _, l := range lists {
		if l.ID == listID {
			listTitle = l.Title
		}
	}
	title := digS(task, "title")
	if listTitle == "" || title == "" {
		return "Error: no such task (call list_todos first)"
	}
	rest, err := a.findList(listTitle, false) // REST
	if err != nil {
		return err.Error()
	}
	var answer map[string]any
	if err := a.tasks("GET", "/lists/"+enc(rest.ID)+"/tasks?maxResults=100&showCompleted=true&showHidden=true", nil, &answer); err != nil {
		return err.Error()
	}
	var matches []string
	for _, t := range digL(answer, "items") {
		if digS(t, "title") == title {
			matches = append(matches, digS(t, "id"))
		}
	}
	if len(matches) != 1 {
		return fmt.Sprintf("Error: %d tasks named \"%s\" in \"%s\": delete it in the Tasks app, or complete it instead",
			len(matches), title, listTitle)
	}
	if err := a.tasks("DELETE", "/lists/"+enc(rest.ID)+"/tasks/"+enc(matches[0]), nil, nil); err != nil {
		return err.Error()
	}
	return "Deleted."
}

// mcpDueTodos: DueTodos over MCP (one call over all lists).
func (a *Account) mcpDueTodos(ws *Workspace, lastDay string) ([]Todo, error) {
	lists, err := mcpTaskLists(ws)
	if err != nil {
		return nil, err
	}
	items, err := mcpTasks(ws, map[string]any{"state": "UNCOMPLETED",
		"timeFilter": map[string]any{"property": "SCHEDULED_TIME", "endDate": lastDay}})
	if err != nil {
		return nil, err
	}
	var out []Todo
	for _, task := range items {
		shaped := restShape(task)
		date := sub(digS(shaped, "due"), 0, 10)
		if len(date) < 10 || date > lastDay {
			continue
		}
		t := Todo{ID: mcpTodoID(digS(task, "taskListId"), digS(task, "id")), Title: cmp.Or(digS(task, "title"), "(no title)"), Due: date}
		if len(lists) > 1 {
			t.List = listTitle(lists, digS(task, "taskListId"))
		}
		out = append(out, t)
	}
	return out, nil
}

func listTitle(lists []taskList, id string) string {
	for _, l := range lists {
		if l.ID == id {
			return l.Title
		}
	}
	return ""
}

// mcpAllOpenTodos: AllOpenTodos over MCP.
func (a *Account) mcpAllOpenTodos(ws *Workspace, skip string) ([]Todo, error) {
	lists, err := mcpTaskLists(ws)
	if err != nil {
		return nil, err
	}
	items, err := mcpTasks(ws, map[string]any{"state": "UNCOMPLETED"})
	if err != nil {
		return nil, err
	}
	var out []Todo
	for _, task := range items {
		list := listTitle(lists, digS(task, "taskListId"))
		if strings.EqualFold(list, skip) {
			continue
		}
		if title := digS(task, "title"); title != "" {
			out = append(out, Todo{ID: mcpTodoID(digS(task, "taskListId"), digS(task, "id")), Title: title,
				Due: sub(digS(restShape(task), "due"), 0, 10), List: list})
		}
	}
	return out, nil
}

// mcpOpenTodos: OpenTodos over MCP.
func (a *Account) mcpOpenTodos(ws *Workspace, list string) (map[string]bool, error) {
	l, err := a.mcpFindList(ws, list, false)
	if err != nil {
		if strings.HasPrefix(err.Error(), "Error: no list") {
			return nil, nil
		}
		return nil, err
	}
	items, err := mcpTasks(ws, map[string]any{"taskListId": l.ID, "state": "UNCOMPLETED"})
	if err != nil {
		return nil, err
	}
	open := map[string]bool{}
	for _, task := range items {
		open[mcpTodoID(l.ID, digS(task, "id"))] = true
	}
	return open, nil
}

// todoArgs: what add_todo was given.
func todoArgs(args map[string]any) (list, title, notes, due string) {
	title = tools.String(args, "title")
	list, _ = argString(args, "list")
	notes, _ = argString(args, "notes")
	due, _ = argString(args, "due")
	return
}
