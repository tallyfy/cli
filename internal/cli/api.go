package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/hooks"
	"github.com/tallyfy/cli/internal/output"
	"github.com/tallyfy/cli/internal/permissions"
)

func init() {
	register(func(root *cobra.Command) {
		cmd := &cobra.Command{
			Use:   "api <METHOD> <path>",
			Short: "Make an authenticated raw API request",
			Long: `Call any Tallyfy API endpoint directly, with the standard headers,
authentication, and retry policy applied.

  tallyfy api GET  organizations/{org}/checklists
  tallyfy api GET  me
  tallyfy api POST organizations/{org}/tags --input tag.json
  tallyfy api GET  organizations/{org}/runs --query status=active --query per_page=100

The path is relative to the API base URL (no leading slash needed). The
response body is written to stdout, JSON with an indent and with an escape for a
control character. Non-2xx responses still print the body and map to the usual
exit codes (5 not-found, 7 validation, ...).

The permission rules and hook matchers for this command are Api(request), and
Api(request)@org covers the organization that the path names. A delete runs the
PreDelete and PostDelete hooks. When your organization's managed settings set
auth.forceOrg, a path that names another organization is refused.`,
			Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx, err := NewContext(cmd, true)
				if err != nil {
					return err
				}
				// Permission rules can name an org, so they need the right one too.
				if err := ctx.StopIfOrgHeld(); err != nil {
					return err
				}
				method := strings.ToUpper(args[0])
				reqPath := strings.TrimPrefix(args[1], "/")

				queryPairs, _ := cmd.Flags().GetStringArray("query")
				query := url.Values{}
				for _, p := range queryPairs {
					k, v, ok := strings.Cut(p, "=")
					if !ok || k == "" {
						return &UsageError{Msg: "invalid --query " + p + " (want key=value)"}
					}
					query.Add(k, v)
				}

				var body []byte
				if input, _ := cmd.Flags().GetString("input"); input != "" {
					body, err = readInput(input)
					if err != nil {
						return &UsageError{Msg: err.Error()}
					}
				}

				orgs, err := orgsInPath(reqPath)
				if err != nil {
					return &UsageError{Msg: "invalid path: " + err.Error()}
				}
				for _, org := range orgs {
					if ctx.Cfg.ForceOrg != "" && org != ctx.Cfg.ForceOrg {
						return &PermissionDeniedError{
							Token:  permissions.Token{Resource: "Api", Verb: "request"},
							Result: permissions.Result{Decision: permissions.Deny, Reason: fmt.Sprintf("the managed setting auth.forceOrg allows only org %s, and the path names %s", ctx.Cfg.ForceOrg, org)},
						}
					}
					ctx.Org = org // the rules and the hooks are for the org that gets the request
				}

				pre, payload := "", hooks.Payload{Resource: "api", ID: method + " " + reqPath}
				if deletes(method, reqPath, query, body) {
					pre = hooks.PreDelete
				}
				if err := ctx.Guard("Api", "request", pre, payload); err != nil {
					return err
				}
				if ctx.DryRun && ctx.OutputMode == output.ModeTable {
					ctx.DryRunf("%s %s query=%v body=%dB", method, reqPath, query, len(body))
					return nil
				}
				if ctx.DryRun {
					return ctx.RenderItem([]string{"METHOD", "PATH", "QUERY", "BODY_BYTES"},
						[]string{method, reqPath, query.Encode(), strconv.Itoa(len(body))},
						map[string]any{"dry_run": true, "method": method, "path": reqPath, "query": query, "body_bytes": len(body)})
				}

				_, respBody, apiErr := ctx.API.Raw(cmd.Context(), method, reqPath, query, body)
				// Print the body regardless of status so scripts can inspect errors.
				if len(respBody) > 0 {
					if werr := l6WritePrettyJSON(respBody, ""); werr != nil {
						return werr
					}
				}
				if apiErr == nil && pre != "" {
					ctx.FirePost(hooks.PostDelete, payload, "Api", "request")
				}
				return apiErr
			},
		}
		cmd.Flags().StringArray("query", nil, "query parameter as key=value (repeatable)")
		cmd.Flags().String("input", "", "request body: a file path, or \"-\" for stdin")
		root.AddCommand(cmd)
	})
}

// orgsInPath returns the orgs that the path of a raw request names. Each is the
// segment after one of a few words, in the path that the API sees once dots, double
// slashes and escapes are gone.
func orgsInPath(rawPath string) ([]string, error) {
	u, err := url.Parse("/" + strings.TrimLeft(rawPath, "/"))
	if err != nil {
		return nil, err
	}
	var orgs []string
	segments := strings.Split(strings.Trim(path.Clean(u.Path), "/"), "/")
	for i, s := range segments[:len(segments)-1] {
		if slices.Contains([]string{"organizations", "organization", "orgs", "applications", "invitations"}, strings.ToLower(s)) {
			orgs = append(orgs, segments[i+1])
		}
	}
	return orgs, nil
}

// deletes reports whether the API takes the request as a delete. It reads a POST
// with _method=DELETE as one, in the address or in the body.
func deletes(method, rawPath string, query url.Values, body []byte) bool {
	if method != http.MethodPost {
		return method == http.MethodDelete
	}
	var fields struct {
		Method string `json:"_method"`
	}
	_ = json.Unmarshal(body, &fields) // a body that is not JSON names no method
	_, inPath, _ := strings.Cut(rawPath, "?")
	more, _ := url.ParseQuery(inPath)
	return slices.ContainsFunc(slices.Concat([]string{fields.Method}, query["_method"], more["_method"]), func(m string) bool {
		return strings.EqualFold(m, http.MethodDelete)
	})
}
