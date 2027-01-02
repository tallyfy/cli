package cli

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

// The path of a raw request names an org in more than one way, and the API reads a
// path with dots, double slashes or escapes as the plain one.
func TestOrgsInPath(t *testing.T) {
	for path, want := range map[string][]string{
		"me":                                   nil,
		"me/organizations":                     nil,
		"organizations":                        nil,
		"organizations/org_a":                  {"org_a"},
		"/organizations/org_a/checklists":      {"org_a"},
		"organizations/org_a/runs?with=steps":  {"org_a"},
		"organization/org_a/thing":             {"org_a"},
		"applications/org_a":                   {"org_a"},
		"some/orgs/org_a":                      {"org_a"},
		"me/invitations/org_a/accept":          {"org_a"},
		"Organizations/org_a":                  {"org_a"},
		"organizations//org_a/tags":            {"org_a"},
		"organizations/org_a/../org_b/tags":    {"org_b"},
		"organizations/org_a/%2e%2e/org_b":     {"org_b"},
		"organizations%2Forg_b/tags":           {"org_b"},
		"organizations/org_a/organizations/b":  {"org_a", "b"},
		"organizations/org_a/tags/organize/me": {"org_a"},
		"watch/token_1/org_a":                  {"org_a"},
		"watch/token_1":                        nil,
		"org_a/organization-assets/groups/a_1": {"org_a"},
		"organization-assets":                  nil,
		"support/org_a/users":                  {"org_a"},
		"support/org_a/Users?q=x":              {"org_a"},
		"support/users/5":                      nil,
		"support/org_a":                        nil,
	} {
		target, err := url.Parse("/" + strings.TrimLeft(path, "/"))
		if err != nil {
			t.Fatal(err)
		}
		if got := orgsInPath(target.Path); !slices.Equal(got, want) {
			t.Errorf("%s names %q, want %q", path, got, want)
		}
	}
}

// The fields of a request are those of the query and of every object in a JSON body,
// by the names that the API reads.
func TestSentFields(t *testing.T) {
	for _, tc := range []struct {
		inPath, query, body string
		orgs                []string
		deletes, unread     bool
	}{
		{"", "", "", nil, false, false},
		{"tenant=org_a", "tenant=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"", "org=org_a&organization_id=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"", "title=org_a&tenant=", " \n", nil, false, false},
		// Names of the query.
		{"Tenant=org_a", "", "", []string{"org_a"}, false, false},
		{"+tenant=org_a", "%20tenant%20=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"organization.id=org_a", "organization%20id=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"tenant[]=org_a", "a[0][organization_id]=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"organization[id=org_a", "org%00x=org_b", "", []string{"org_a", "org_b"}, false, false},
		{"_method=delete", "", "", nil, true, false},
		{"", "_Method=DELETE", "", nil, true, false},
		{"", ".method=DELETE", "", nil, true, false},
		{"_method=PUT", "method=DELETE", "", nil, false, false},
		{"title=a;tenant=org_a", "", "", nil, false, true},
		{"tenant=%zz", "", "", nil, false, true},
		// Objects of the body.
		{"", "", `{"tenant":"org_a","title":"org_b"}`, []string{"org_a"}, false, false},
		{"", "", `{"Tenant":"org_a"}`, []string{"org_a"}, false, false},
		{"", "", `{"tenant":"org_a","TENANT":"org_b"}`, []string{"org_a", "org_b"}, false, true},
		{"", "", `{"list":[{"organization_id":"org_a"},{"more":{"org":"org_b"}}]}`, []string{"org_a", "org_b"}, false, false},
		{"", "", `{"organization_id":7,"org":null}`, []string{"7"}, false, false},
		{"", "", `{"_method":"DELETE"}`, nil, true, false},
		{"", "", `{"_METHOD":"Delete"}`, nil, true, false},
		{"", "", `{"title":"DELETE"}`, nil, false, false},
		{"", "", `["tenant"]`, nil, false, false},
		{"", "", `tenant=org_a`, nil, false, true},
		{"", "", `{"tenant":"org_a"`, nil, false, true},
	} {
		query, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		fields, unread := sentFields(tc.inPath, query, []byte(tc.body))
		orgs := orgsInFields(fields)
		slices.Sort(orgs)
		if !slices.Equal(orgs, tc.orgs) || deletes("POST", fields) != tc.deletes || (unread != nil) != tc.unread {
			t.Errorf("%+v: orgs = %q, deletes = %t, error = %v", tc, orgs, deletes("POST", fields), unread)
		}
	}
	// Only a POST can be a delete by a field, and a DELETE needs none.
	fields := url.Values{"_method": {"DELETE"}}
	if !deletes("DELETE", nil) || deletes("GET", fields) || deletes("PUT", fields) {
		t.Error("the method of a request is read in another way")
	}
}
