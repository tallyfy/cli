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
PreDelete and PostDelete hooks. A hook matcher, a deny rule or an ask rule
*(delete) covers it too.

When your organization's managed settings set auth.forceOrg, a request that names
another organization is refused. That covers the path, and the fields tenant, org
and organization_id of the query and of a JSON body.`,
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
				sent := sentQuery(reqPath, query)
				for _, org := range slices.Concat(orgs, orgsInFields(sent, body)) {
					if ctx.Cfg.ForceOrg != "" && org != ctx.Cfg.ForceOrg {
						return &PermissionDeniedError{
							Token:  permissions.Token{Resource: "Api", Verb: "request"},
							Result: permissions.Result{Decision: permissions.Deny, Reason: fmt.Sprintf("the managed setting auth.forceOrg allows only org %s, and the request names %s", ctx.Cfg.ForceOrg, org)},
						}
					}
				}
				if len(orgs) > 0 {
					ctx.Org = orgs[len(orgs)-1] // the rules and the hooks are for the org that gets the request
				}

				pre, payload := "", hooks.Payload{Resource: "api", ID: method + " " + reqPath}
				if deletes(method, sent, body) {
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

// orgSteps holds the words that come with an org in the path of a request, and how
// many segments after the word the org is.
var orgSteps = map[string]int{
	"organizations": 1, "organization": 1, "orgs": 1, "applications": 1, "invitations": 1,
	"watch":               2,  // watch/<token>/<org>
	"organization-assets": -1, // <org>/organization-assets/groups/<asset>
}

// orgsInPath returns the orgs that the path of a raw request names, in the path that
// the API sees once dots, double slashes and escapes are gone.
func orgsInPath(rawPath string) ([]string, error) {
	u, err := url.Parse("/" + strings.TrimLeft(rawPath, "/"))
	if err != nil {
		return nil, err
	}
	var orgs []string
	segments := strings.Split(strings.Trim(path.Clean(u.Path), "/"), "/")
	for i, s := range segments {
		if step, ok := orgSteps[strings.ToLower(s)]; ok && i+step >= 0 && i+step < len(segments) {
			orgs = append(orgs, segments[i+step])
		}
	}
	return orgs, nil
}

// orgFields are the fields of a query or a body that the API can read an org from.
var orgFields = []string{"tenant", "org", "organization_id"}

// orgsInFields returns the orgs that the query and the JSON body of a raw request
// name in one of the orgFields.
func orgsInFields(query url.Values, body []byte) []string {
	var fields map[string]any
	_ = json.Unmarshal(body, &fields) // a body that is not a JSON object has no fields
	var orgs []string
	for _, name := range orgFields {
		orgs = append(orgs, query[name]...)
		if v := fields[name]; v != nil {
			orgs = append(orgs, fmt.Sprint(v))
		}
	}
	return slices.DeleteFunc(orgs, func(org string) bool { return org == "" })
}

// sentQuery returns the query parameters of a raw request, from its path and from
// --query.
func sentQuery(rawPath string, query url.Values) url.Values {
	_, inPath, _ := strings.Cut(rawPath, "?")
	sent, _ := url.ParseQuery(inPath)
	for name, values := range query {
		sent[name] = append(sent[name], values...)
	}
	return sent
}

// deletes reports whether the API takes the request as a delete. It reads a POST
// with _method=DELETE as one, in the query or in the body.
func deletes(method string, query url.Values, body []byte) bool {
	if method != http.MethodPost {
		return method == http.MethodDelete
	}
	var fields struct {
		Method string `json:"_method"`
	}
	_ = json.Unmarshal(body, &fields) // a body that is not JSON names no method
	return slices.ContainsFunc(append(query["_method"], fields.Method), func(m string) bool {
		return strings.EqualFold(m, http.MethodDelete)
	})
}
