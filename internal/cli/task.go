package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/hooks"
	"github.com/tallyfy/cli/pkg/tallyfy"
)

func init() {
	register(func(root *cobra.Command) {
		root.AddCommand(newTaskCmd())
	})
}

// taskListColumns is the column set for task lists and the single-task views.
var taskListColumns = []string{"ID", "TITLE", "STATUS", "DEADLINE", "TYPE", "ANSWER"}

func newTaskCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "task",
		Short: "Work with tasks: list, complete, reopen, reassign, comment, and wait",
		Long: `Work with Tallyfy tasks.

Tasks live inside a process (run) or stand alone as one-off tasks. The
` + "`task wait`" + ` subcommand blocks until a named task completes and is the
building block for CI/CD approval gates.

Once an approval task is completed, the ANSWER column says approved or
rejected, or none when no answer is stored. The STATUS column says completed
for all three.`,
	}
	cmd.AddCommand(
		newTaskListCmd(),
		newTaskGetCmd(),
		newTaskCompleteCmd(),
		newTaskReopenCmd(),
		newTaskReassignCmd(),
		newTaskCommentCmd(),
		newTaskWaitCmd(),
	)
	return cmd
}

func newTaskListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks (org-wide, in a process, yours, or a user's)",
		Long: `List tasks, the first page of them unless you pass --all.

With --open the command reads every page and lists only the tasks that somebody
still has to do. It leaves out each task that is completed, was skipped or was
deleted, and the tasks of a cancelled or archived process.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			if err := ctx.Guard("Task", "list", "", hooks.Payload{}); err != nil {
				return err
			}

			process, _ := cmd.Flags().GetString("process")
			mine, _ := cmd.Flags().GetBool("mine")
			user, _ := cmd.Flags().GetString("user")
			all, _ := cmd.Flags().GetBool("all")
			limit, _ := cmd.Flags().GetInt("limit")
			open, _ := cmd.Flags().GetBool("open")

			sources := 0
			for _, on := range []bool{process != "", mine, user != ""} {
				if on {
					sources++
				}
			}
			if sources > 1 {
				return &UsageError{Msg: "--process, --mine, and --user are mutually exclusive"}
			}

			opts := tallyfy.ListOptions{All: all, Limit: limit}
			if open {
				opts = tallyfy.ListOptions{All: true} // --limit counts the open ones, below
			}
			var tasks []tallyfy.Task
			switch {
			case process != "":
				tasks, _, err = ctx.API.ListRunTasks(cmd.Context(), org, process, opts)
			case mine:
				tasks, _, err = ctx.API.ListMyTasks(cmd.Context(), org, opts)
			case user != "":
				opts.Extra = map[string]string{"owners": user}
				tasks, _, err = ctx.API.ListOrgTasks(cmd.Context(), org, opts)
			default:
				tasks, _, err = ctx.API.ListOrgTasks(cmd.Context(), org, opts)
			}
			if err != nil {
				return err
			}
			if open {
				tasks = slices.DeleteFunc(tasks, func(t tallyfy.Task) bool { return !taskIsOpen(t) })
				if limit > 0 && len(tasks) > limit {
					tasks = tasks[:limit]
				}
			}
			return ctx.RenderList(taskListColumns, taskRows(tasks), taskItems(tasks))
		},
	}
	cmd.Flags().String("process", "", "list tasks in this process (run) ID")
	cmd.Flags().Bool("mine", false, "list only tasks assigned to you")
	cmd.Flags().String("user", "", "list tasks owned by this user ID")
	cmd.Flags().Bool("open", false, "list only tasks that are not completed, skipped, deleted, cancelled or in an archived process, from every page")
	cmd.Flags().Bool("all", false, "fetch every page (not just the first)")
	cmd.Flags().Int("limit", 0, "maximum number of tasks to return (0 = no limit)")
	return cmd
}

func newTaskGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <taskID>",
		Short: "Show one task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			taskID := args[0]
			if err := ctx.Guard("Task", "get", "", hooks.Payload{Resource: "task", ID: taskID}); err != nil {
				return err
			}
			process, _ := cmd.Flags().GetString("process")

			task, raw, err := getTask(cmd, ctx, org, process, taskID)
			if err != nil {
				return err
			}
			return ctx.RenderItem(taskListColumns, taskRow(*task), rawItem(raw))
		},
	}
	cmd.Flags().String("process", "", "process (run) ID; uses the in-run task endpoint")
	return cmd
}

// getTask reads one task, from its process when the user named one.
func getTask(cmd *cobra.Command, ctx *Context, org, process, taskID string) (*tallyfy.Task, json.RawMessage, error) {
	if process != "" {
		return ctx.API.GetRunTask(cmd.Context(), org, process, taskID)
	}
	return ctx.API.GetOrgTask(cmd.Context(), org, taskID)
}

func newTaskCompleteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "complete <taskID>",
		Short: "Mark a task complete",
		Long: `Mark a task complete.

An approval task needs your answer: pass --approve or --reject. For any other
task these flags are refused.

Permission rules check an answer as Task(approve) or Task(reject). Deny rules,
ask rules and hook matchers for Task(complete) apply to an answer too, and allow
rules for Task(complete) do not.

PreComplete and PostComplete hooks get your answer in their JSON input, as
args.caller_answer, "approved" or "rejected". PostComplete also gets
args.task_complete, which is false while other people still have to complete the
task, and args.is_approved, the answer of the whole task once it has one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			taskID := args[0]
			process, _ := cmd.Flags().GetString("process")
			isApproved, err := answerFlags(cmd)
			if err != nil {
				return err
			}

			verb := "complete"
			payload := hooks.Payload{Resource: "task", ID: taskID, Args: map[string]any{}}
			if isApproved != nil {
				answer := answerRejected
				verb = "reject"
				if *isApproved {
					answer = answerApproved
					verb = "approve"
				}
				payload.Args["caller_answer"] = answer
			}
			if err := ctx.CheckPermission("Task", verb); err != nil {
				return err
			}
			if isApproved != nil {
				// The API completes a task of another type whatever the answer is,
				// so a rejection would let it through.
				if err := requireApprovalTask(cmd, ctx, org, process, taskID); err != nil {
					return err
				}
			}
			if err := ctx.FirePre(hooks.PreComplete, payload, "Task", verb); err != nil {
				return err
			}
			if ctx.DryRun {
				body := "task_id:" + taskID
				if isApproved != nil {
					body += fmt.Sprintf(", is_approved:%t", *isApproved)
				}
				if process != "" {
					ctx.DryRunf("POST /organizations/%s/runs/%s/completed-tasks {%s}", org, process, body)
				} else {
					ctx.DryRunf("POST /organizations/%s/completed-tasks {%s}", org, body)
				}
				return nil
			}

			var task *tallyfy.Task
			if process != "" {
				task, err = ctx.API.CompleteTask(cmd.Context(), org, process, taskID, isApproved)
			} else {
				task, err = ctx.API.CompleteOrgTask(cmd.Context(), org, taskID, isApproved)
			}
			var apiErr *tallyfy.APIError
			if isApproved == nil && errors.As(err, &apiErr) && apiErr.RefusedField("is_approved") {
				return fmt.Errorf("task %s is an approval task: pass --approve or --reject (%w)", taskID, err)
			}
			if err != nil {
				return err
			}
			// When everyone assigned has to complete the task, it can still be open
			// now, and its answer can differ from the caller's.
			payload.Args["task_complete"] = taskIsComplete(*task)
			if answer := taskAnswer(*task); answer == answerApproved || answer == answerRejected {
				payload.Args["is_approved"] = answer == answerApproved
			}
			ctx.FirePost(hooks.PostComplete, payload, "Task", verb)
			return ctx.RenderItem(taskListColumns, taskRow(*task), task)
		},
	}
	cmd.Flags().String("process", "", "process (run) ID; completes an in-run task")
	cmd.Flags().Bool("approve", false, "answer an approval task with Approve")
	cmd.Flags().Bool("reject", false, "answer an approval task with Reject")
	return cmd
}

// answerFlags reads --approve and --reject. It returns nil when the user gave
// neither.
func answerFlags(cmd *cobra.Command) (*bool, error) {
	approve, _ := cmd.Flags().GetBool("approve")
	reject, _ := cmd.Flags().GetBool("reject")
	approveGiven, rejectGiven := cmd.Flags().Changed("approve"), cmd.Flags().Changed("reject")
	switch {
	case approveGiven && rejectGiven:
		return nil, &UsageError{Msg: "task complete takes one of --approve and --reject"}
	case approveGiven && !approve:
		return nil, &UsageError{Msg: "--approve=false is not an answer. To reject the task, pass --reject"}
	case rejectGiven && !reject:
		return nil, &UsageError{Msg: "--reject=false is not an answer. To approve the task, pass --approve"}
	case approveGiven || rejectGiven:
		return &approve, nil
	}
	return nil, nil
}

// requireApprovalTask refuses an answer for a task that is not an approval task.
func requireApprovalTask(cmd *cobra.Command, ctx *Context, org, process, taskID string) error {
	task, _, err := getTask(cmd, ctx, org, process, taskID)
	if err != nil {
		return err
	}
	if task.TaskType != typeApproval {
		return &UsageError{Msg: fmt.Sprintf("task %s is not an approval task: --approve and --reject are only for approval tasks", taskID)}
	}
	return nil
}

func newTaskReopenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reopen <taskID>",
		Short: "Reopen (un-complete) a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			taskID := args[0]
			process, _ := cmd.Flags().GetString("process")

			if err := ctx.Guard("Task", "reopen", "", hooks.Payload{Resource: "task", ID: taskID}); err != nil {
				return err
			}
			if ctx.DryRun {
				if process != "" {
					ctx.DryRunf("DELETE /organizations/%s/runs/%s/completed-tasks/%s", org, process, taskID)
				} else {
					ctx.DryRunf("DELETE /organizations/%s/completed-tasks/%s", org, taskID)
				}
				return nil
			}

			if process != "" {
				err = ctx.API.ReopenTask(cmd.Context(), org, process, taskID)
			} else {
				err = ctx.API.ReopenOrgTask(cmd.Context(), org, taskID)
			}
			if err != nil {
				return err
			}
			return ctx.RenderItem([]string{"RESULT", "ID"}, []string{"reopened", taskID},
				map[string]string{"result": "reopened", "id": taskID})
		},
	}
	cmd.Flags().String("process", "", "process (run) ID; reopens an in-run task")
	return cmd
}

// taskOwners is the assignment shape sent to the run-task update endpoint.
// Verified against the Swagger stepOwner definition: users are integer IDs,
// guests are email strings, groups are group ID strings.
type taskOwners struct {
	Users  []int    `json:"users"`
	Guests []string `json:"guests"`
	Groups []string `json:"groups"`
}

// taskOwnersBody wraps taskOwners under the "owners" key expected by
// PUT /organizations/{org}/runs/{run}/tasks/{task}.
type taskOwnersBody struct {
	Owners taskOwners `json:"owners"`
}

func newTaskReassignCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reassign <taskID> --to <userIDOrEmail>",
		Short: "Reassign a task to a user (numeric ID) or a guest (email)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			taskID := args[0]
			process, _ := cmd.Flags().GetString("process")
			to, _ := cmd.Flags().GetString("to")

			to = strings.TrimSpace(to)
			if to == "" {
				return &UsageError{Msg: "task reassign requires --to <userIDOrEmail>"}
			}
			// The only run-task-owners write endpoint is the in-run task update,
			// so reassign requires a process context.
			if process == "" {
				return &UsageError{Msg: "task reassign requires --process <runID>"}
			}

			owners := taskOwners{Users: []int{}, Guests: []string{}, Groups: []string{}}
			if strings.Contains(to, "@") {
				owners.Guests = append(owners.Guests, to)
			} else {
				uid, convErr := strconv.Atoi(to)
				if convErr != nil {
					return &UsageError{Msg: fmt.Sprintf("--to must be a numeric user ID or an email address (got %q)", to)}
				}
				owners.Users = append(owners.Users, uid)
			}
			payload, err := json.Marshal(taskOwnersBody{Owners: owners})
			if err != nil {
				return err
			}

			if err := ctx.Guard("Task", "reassign", "", hooks.Payload{Resource: "task", ID: taskID}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("PUT /organizations/%s/runs/%s/tasks/%s %s", org, process, taskID, string(payload))
				return nil
			}

			task, err := ctx.API.UpdateRunTask(cmd.Context(), org, process, taskID, payload)
			if err != nil {
				return err
			}
			return ctx.RenderItem(taskListColumns, taskRow(*task), task)
		},
	}
	cmd.Flags().String("process", "", "process (run) ID (required)")
	cmd.Flags().String("to", "", "user ID (numeric) or guest email to assign the task to")
	return cmd
}

func newTaskCommentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "comment <taskID> --text <body>",
		Short: "Post a comment on a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}
			taskID := args[0]
			text, _ := cmd.Flags().GetString("text")
			if strings.TrimSpace(text) == "" {
				return &UsageError{Msg: "task comment requires --text <body>"}
			}

			if err := ctx.Guard("Task", "comment", "", hooks.Payload{Resource: "task", ID: taskID}); err != nil {
				return err
			}
			if ctx.DryRun {
				ctx.DryRunf("POST /organizations/%s/tasks/%s/comment {content:%q}", org, taskID, text)
				return nil
			}

			raw, err := ctx.API.CommentTask(cmd.Context(), org, taskID, text)
			if err != nil {
				return err
			}
			var cm tallyfy.Comment
			_ = json.Unmarshal(raw, &cm)
			return ctx.RenderItem([]string{"ID", "CONTENT", "CREATED"},
				[]string{cm.ID, truncate(cm.Content, 60), cm.CreatedAt}, rawItem(raw))
		},
	}
	cmd.Flags().String("text", "", "comment body (required)")
	return cmd
}

func newTaskWaitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait --process <runID> --task <titleOrID>",
		Short: "Block until a task completes (the CI/CD approval gate)",
		Long: `Poll a process until the named task completes.

Exits 0 the moment the task is complete, or 1 when --timeout elapses first.
An approval task passes only when it was approved. If it ended without an
approval, the command exits 10. For a rejection it says who rejected the task,
unless the task has to be completed by everyone assigned to it, or the API does
not say who. A completed task with no stored answer also exits 10, and the
message says that.

Designed for headless pipelines: it never prompts, writes progress to stderr,
and writes the final task to stdout, also with exit code 10. --task matches an
exact task ID or an exact task title (case-insensitive). When several tasks have
the title, the command exits 2 and lists their IDs.

A deleted task does not count. The tasks of an archived process do, and the API
does not say which of those were deleted earlier. So when several of them have
the title, the command exits 2 unless their answers are the same.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := NewContext(cmd, true)
			if err != nil {
				return err
			}
			org, err := ctx.RequireOrg()
			if err != nil {
				return err
			}

			process, _ := cmd.Flags().GetString("process")
			sel, _ := cmd.Flags().GetString("task")
			timeoutStr, _ := cmd.Flags().GetString("timeout")
			intervalStr, _ := cmd.Flags().GetString("interval")

			if process == "" {
				return &UsageError{Msg: "task wait requires --process <runID>"}
			}
			if strings.TrimSpace(sel) == "" {
				return &UsageError{Msg: "task wait requires --task <titleOrID>"}
			}
			timeout, err := time.ParseDuration(timeoutStr)
			if err != nil {
				return &UsageError{Msg: fmt.Sprintf("invalid --timeout %q: %v", timeoutStr, err)}
			}
			interval, err := time.ParseDuration(intervalStr)
			if err != nil {
				return &UsageError{Msg: fmt.Sprintf("invalid --interval %q: %v", intervalStr, err)}
			}
			if interval <= 0 {
				return &UsageError{Msg: "--interval must be a positive duration"}
			}

			// Permission-gate the wait (fires no lifecycle hook).
			if err := ctx.Guard("Task", "wait", "", hooks.Payload{Resource: "task", ID: sel}); err != nil {
				return err
			}

			goctx := cmd.Context()
			deadline := time.Now().Add(timeout)
			for {
				task, status, err := taskToWaitFor(goctx, ctx, org, process, sel)
				if err != nil {
					return err
				}
				if task != nil && taskIsComplete(*task) {
					if err := ctx.RenderItem(taskListColumns, taskRow(*task), *task); err != nil {
						return err
					}
					if answer := taskAnswer(*task); answer == answerRejected || answer == answerNone {
						return &NotApprovedError{Task: sel, Answer: answer, By: taskCompleter(*task)}
					}
					ctx.Infof("task %q is complete\n", sel)
					return nil
				}

				remaining := time.Until(deadline)
				if remaining <= 0 {
					return fmt.Errorf("timed out after %s waiting for task %q to complete (last status: %s)", timeout, sel, status)
				}
				ctx.Infof("waiting for task %q (status: %s); %s until timeout\n", sel, status, remaining.Round(time.Second))

				sleep := interval
				if remaining < sleep {
					sleep = remaining
				}
				select {
				case <-goctx.Done():
					return goctx.Err()
				case <-time.After(sleep):
				}
			}
		},
	}
	cmd.Flags().String("process", "", "process (run) ID to poll (required)")
	cmd.Flags().String("task", "", "task ID or exact task title to wait for (required)")
	cmd.Flags().String("timeout", "1h", "give up after this duration (Go duration, e.g. 30m, 2h)")
	cmd.Flags().String("interval", "15s", "poll interval (Go duration)")
	return cmd
}

// --- rendering + selection helpers (task-scoped names) ----------------------

func taskRow(t tallyfy.Task) []string {
	return []string{t.ID, t.Title, t.Status, deref(t.Deadline), t.TaskType, taskAnswer(t)}
}

func taskRows(ts []tallyfy.Task) [][]string {
	rows := make([][]string, 0, len(ts))
	for _, t := range ts {
		rows = append(rows, taskRow(t))
	}
	return rows
}

func taskItems(ts []tallyfy.Task) []any {
	items := make([]any, 0, len(ts))
	for _, t := range ts {
		items = append(items, t)
	}
	return items
}

// taskToWaitFor returns the task of a process that sel names, and its status. It
// returns nil and the reason while there is no such task.
func taskToWaitFor(goctx context.Context, ctx *Context, org, process, sel string) (*tallyfy.Task, string, error) {
	tasks, _, err := ctx.API.ListRunTasks(goctx, org, process, tallyfy.ListOptions{All: true})
	if err != nil {
		return nil, "", err
	}
	matches := findTasks(tasks, sel)
	if len(matches) == 0 {
		return nil, "not found", nil
	}
	status, choose := matches[0].Status, len(matches) > 1
	if matches[0].ArchivedAt != nil {
		// Only the process says whether the tasks were deleted or archived with it.
		run, _, err := ctx.API.GetProcess(goctx, org, process, nil)
		if err != nil {
			return nil, "", err
		}
		if run.ArchivedAt == nil {
			return nil, "deleted", nil
		}
		status += ", in an archived process"
		choose = !sameAnswer(matches)
	}
	if choose {
		ids := make([]string, 0, len(matches))
		for _, t := range matches {
			ids = append(ids, t.ID)
		}
		return nil, "", &UsageError{Msg: fmt.Sprintf("ambiguous task %q in process %s: it matches %d tasks (%s) - use --task <ID> instead",
			sel, process, len(ids), strings.Join(ids, ", "))}
	}
	return &matches[0], status, nil
}

// findTasks returns the task whose ID equals sel, or else the tasks whose title matches
// sel case-insensitively. Tasks with a time in ArchivedAt are in the result only when
// every match has one.
func findTasks(tasks []tallyfy.Task, sel string) []tallyfy.Task {
	var live, archived []tallyfy.Task
	for _, t := range tasks {
		switch {
		case t.ID == sel:
			return []tallyfy.Task{t}
		case !strings.EqualFold(t.Title, sel):
		case t.ArchivedAt == nil:
			live = append(live, t)
		default:
			archived = append(archived, t)
		}
	}
	if len(live) > 0 {
		return live
	}
	return archived
}

// sameAnswer reports whether the tasks are all open, or all complete with one answer.
func sameAnswer(tasks []tallyfy.Task) bool {
	for _, t := range tasks[1:] {
		if taskIsComplete(t) != taskIsComplete(tasks[0]) || taskAnswer(t) != taskAnswer(tasks[0]) {
			return false
		}
	}
	return true
}

// taskIsComplete reports whether a task has reached a completed state.
func taskIsComplete(t tallyfy.Task) bool {
	if t.CompletedAt != nil && strings.TrimSpace(*t.CompletedAt) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(t.Status)) {
	case "completed", "complete":
		return true
	}
	return false
}

// taskIsOpen reports whether somebody still has to do a task. A task that nobody
// completed has the status cancelled once its process is cancelled. A deleted task,
// or one of an archived process, keeps its old status and has the time in ArchivedAt.
func taskIsOpen(t tallyfy.Task) bool {
	if t.ArchivedAt != nil {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(t.Status))
	return !taskIsComplete(t) && status != "auto-skipped" && status != "cancelled"
}

// typeApproval is the task_type of an approval task.
const typeApproval = "approval"

// What a completed approval task can have for an answer.
const (
	answerApproved = "approved"
	answerRejected = "rejected"
	answerNone     = "none" // the API stored no answer
)

// taskAnswer returns the answer of a completed approval task, and "" for any
// other task.
func taskAnswer(t tallyfy.Task) string {
	if t.TaskType != typeApproval || !taskIsComplete(t) {
		return ""
	}
	switch {
	case t.IsApproved == nil:
		return answerNone
	case *t.IsApproved:
		return answerApproved
	}
	return answerRejected
}

// taskCompleter names the person who completed a task, or returns "" when the
// API does not say, or when everyone assigned to the task has to complete it.
func taskCompleter(t tallyfy.Task) string {
	switch {
	case t.EveryoneMustComplete:
		return ""
	case deref(t.CompleterGuest) != "":
		return "guest " + *t.CompleterGuest
	case t.CompleterID != nil:
		return "user " + t.CompleterID.String()
	}
	return ""
}

// rawItem returns raw for lossless -o json output, substituting an empty
// object when the API returned no body (an empty json.RawMessage is not valid
// JSON to encode).
func rawItem(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	return raw
}
