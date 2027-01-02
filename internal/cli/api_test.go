package cli

import (
	"net/url"
	"slices"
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
	} {
		got, err := orgsInPath(path)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s names %q (%v), want %q", path, got, err, want)
		}
	}
	if _, err := orgsInPath("organizations/%zz"); err == nil {
		t.Error("a path that cannot be read has no error")
	}
}

// A few fields of the query and of a JSON body name an org too.
func TestOrgsInFields(t *testing.T) {
	for _, tc := range []struct {
		path, query, body string
		want              []string
	}{
		{"me", "", "", nil},
		{"me", "tenant=org_a", "", []string{"org_a"}},
		{"me?tenant=org_a", "tenant=org_b", "", []string{"org_a", "org_b"}},
		{"me", "org=org_a&organization_id=org_b", "", []string{"org_a", "org_b"}},
		{"me", "title=org_a&tenant=", "", nil},
		{"me", "", `{"tenant":"org_a","title":"org_b"}`, []string{"org_a"}},
		{"me", "", `{"tenant":"org_a","TENANT":"org_b"}`, []string{"org_a"}},
		{"me", "", `{"organization_id":7,"org":null}`, []string{"7"}},
		{"me", "", `["tenant"]`, nil},
		{"me", "", `tenant=org_a`, nil},
	} {
		query, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := orgsInFields(sentQuery(tc.path, query), []byte(tc.body)); !slices.Equal(got, tc.want) {
			t.Errorf("%+v: names %q, want %q", tc, got, tc.want)
		}
	}
}

// The API takes a POST as a delete when it has _method=DELETE.
func TestDeletes(t *testing.T) {
	for _, tc := range []struct {
		method, path, query, body string
		want                      bool
	}{
		{"DELETE", "organizations/o/tags/t", "", "", true},
		{"POST", "organizations/o/tags/t", "_method=delete", "", true},
		{"POST", "organizations/o/tags/t?_method=DELETE", "", "", true},
		{"POST", "organizations/o/tags/t", "", `{"_method":"DELETE"}`, true},
		{"POST", "organizations/o/tags", "", `{"title":"DELETE"}`, false},
		{"POST", "organizations/o/tags", "", "not JSON", false},
		{"PUT", "organizations/o/tags/t", "", "", false},
		{"GET", "organizations/o/tags", "", "", false},
	} {
		query, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := deletes(tc.method, sentQuery(tc.path, query), []byte(tc.body)); got != tc.want {
			t.Errorf("%+v: deletes = %t, want %t", tc, got, tc.want)
		}
	}
}
