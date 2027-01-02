package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tallyfy/cli/internal/config"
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

The path is relative to the API base URL (no leading slash needed). It can have a
query of its own, and --query adds to it. The response body is written to stdout, JSON with an indent and with an escape for a
control character. Non-2xx responses still print the body and map to the usual
exit codes (5 not-found, 7 validation, ...).

The permission rules and hook matchers for this command are Api(request), and
Api(request)@org covers the organization that the path names. A delete runs the
PreDelete and PostDelete hooks. A hook matcher, a deny rule or an ask rule
*(delete) covers it too.

When your organization's managed settings set auth.forceOrg, a request that names
another organization is refused. That covers the path, and the fields tenant, org
and organization_id of the query and of the JSON body, at every level of them.

With auth.forceOrg, a deny rule, an ask rule or a delete hook, a request is refused
too when its query or its body cannot be read in full.`,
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

				target, err := url.Parse("/" + strings.TrimLeft(reqPath, "/"))
				if err != nil {
					return &UsageError{Msg: "invalid path: " + err.Error()}
				}
				if strings.Contains(reqPath, "#") {
					return &UsageError{Msg: "invalid path: write # as %23"} // nothing after a # is sent
				}
				orgs := orgsInPath(target.Path)
				fields, err := sentFields(target.RawQuery, query, body)
				if err != nil && limitsRequests(ctx.Cfg) {
					return requestDenied("a setting limits requests, and this request cannot be read in full: " + err.Error())
				}
				for _, org := range slices.Concat(orgs, orgsInFields(fields)) {
					if ctx.Cfg.ForceOrg != "" && org != ctx.Cfg.ForceOrg {
						return requestDenied(fmt.Sprintf("the managed setting auth.forceOrg allows only org %s, and the request names %s", ctx.Cfg.ForceOrg, org))
					}
				}
				if len(orgs) > 0 {
					ctx.Org = orgs[len(orgs)-1] // the rules and the hooks are for the org that gets the request
				}

				pre, payload := "", hooks.Payload{Resource: "api", ID: method + " " + reqPath}
				if deletes(method, fields) {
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
func orgsInPath(sentPath string) []string {
	var orgs []string
	segments := strings.Split(strings.Trim(path.Clean(sentPath), "/"), "/")
	for i, s := range segments {
		step := orgSteps[strings.ToLower(s)]
		if strings.EqualFold(s, "support") && i+2 < len(segments) && strings.EqualFold(segments[i+2], "users") {
			step = 1 // support/<org>/users, and no other path after this word
		}
		if at := i + step; step != 0 && at >= 0 && at < len(segments) {
			orgs = append(orgs, segments[at])
		}
	}
	return orgs
}

// sentFields returns every field of a raw request: of the query, which comes from the
// path and from --query, and of each object in the JSON body. The names are in lower
// case. The error says what cannot be read.
func sentFields(rawQuery string, query url.Values, body []byte) (url.Values, error) {
	fields := url.Values{}
	sent, unread := url.ParseQuery(rawQuery)
	for _, params := range []url.Values{sent, query} {
		for name, values := range params {
			for _, key := range queryKeys(name) {
				fields[key] = append(fields[key], values...)
			}
		}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return fields, unread
	}
	var data any
	if err := json.Unmarshal(body, &data); err != nil {
		return fields, fmt.Errorf("the body is not JSON: %w", err)
	}
	objects(data, func(object map[string]any) {
		names := map[string]string{}
		for name, value := range object {
			key := strings.ToLower(name)
			if other, twice := names[key]; twice {
				unread = fmt.Errorf("the body has the keys %q and %q in one object", min(name, other), max(name, other))
			}
			names[key] = name
			if value != nil {
				fields.Add(key, fmt.Sprint(value))
			}
		}
	})
	return fields, unread
}

// queryKeys returns the keys in the name of a query parameter, the way the API reads
// one: a[b] is the key b in a, spaces around a name do not count, a dot or a space
// inside it is an underscore, and so is a bracket that nothing closes.
func queryKeys(name string) []string {
	name, _, _ = strings.Cut(name, "\x00") // the API reads no further
	keys := append(strings.FieldsFunc(name, func(r rune) bool { return r == '[' || r == ']' }), name)
	for i, key := range keys {
		keys[i] = strings.ToLower(strings.NewReplacer(".", "_", " ", "_", "[", "_").Replace(strings.TrimSpace(key)))
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// orgFields are the fields of a query or a body that the API can read an org from.
var orgFields = []string{"tenant", "org", "organization_id"}

// orgsInFields returns the orgs that the sentFields name in one of the orgFields.
func orgsInFields(fields url.Values) []string {
	var orgs []string
	for _, name := range orgFields {
		orgs = append(orgs, fields[name]...)
	}
	return slices.DeleteFunc(orgs, func(org string) bool { return org == "" })
}

// deletes reports whether the API takes the request with these sentFields as a
// delete. It reads a POST with _method=DELETE as one.
func deletes(method string, fields url.Values) bool {
	return method == http.MethodDelete || method == http.MethodPost && slices.ContainsFunc(fields["_method"], func(m string) bool {
		return strings.EqualFold(strings.TrimSpace(m), http.MethodDelete)
	})
}

// limitsRequests reports whether a setting depends on what is in a raw request.
func limitsRequests(cfg *config.Resolved) bool {
	return cfg.ForceOrg != "" || len(cfg.Deny)+len(cfg.Ask)+len(cfg.Hooks[hooks.PreDelete])+len(cfg.Hooks[hooks.PostDelete]) > 0
}

// requestDenied is the refusal of a raw request, with the reason.
func requestDenied(reason string) error {
	return &PermissionDeniedError{
		Token:  permissions.Token{Resource: "Api", Verb: "request"},
		Result: permissions.Result{Decision: permissions.Deny, Reason: output.Printable(reason)},
	}
}
