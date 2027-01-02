package permissions

import (
	"strings"
	"testing"

	"github.com/tallyfy/cli/internal/config"
)

func mustRule(t *testing.T, raw string, scope config.Scope) Rule {
	t.Helper()
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse(%q): %v", raw, err)
	}
	r.Scope = scope
	return r
}

func TestEvaluateMatrix(t *testing.T) {
	bpDelete := Token{Resource: "Blueprint", Verb: "delete"}
	bpArchive := Token{Resource: "Blueprint", Verb: "archive"}
	taskComplete := Token{Resource: "Task", Verb: "complete"}

	type tc struct {
		name            string
		in              Input
		want            Decision
		wantFromDefault bool
		wantMatchedRaw  string   // "" means MatchedRule must be nil
		wantReason      []string // substrings that must appear in Reason
	}

	cases := []tc{
		{
			name: "allow only",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Blueprint(delete)", config.ScopeUser)},
				DefaultMode: "ask",
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{`allowed by rule "Blueprint(delete)"`, "(user scope)"},
		},
		{
			name: "deny beats allow",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Blueprint(delete)", config.ScopeUser)},
				Deny:        []Rule{mustRule(t, "Blueprint(delete)", config.ScopeLocal)},
				DefaultMode: "allow",
			},
			want:           Deny,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{`denied by rule "Blueprint(delete)"`, "(local scope)"},
		},
		{
			name: "managed deny beats local allow",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Blueprint(delete)", config.ScopeLocal)},
				Deny:        []Rule{mustRule(t, "Blueprint(delete)", config.ScopeManaged)},
				DefaultMode: "allow",
			},
			want:           Deny,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{"managed policy", `"Blueprint(delete)"`, "(managed scope)"},
		},
		{
			name: "managed deny beats managed allow",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow: []Rule{mustRule(t, "Blueprint(delete)", config.ScopeManaged)},
				Deny:  []Rule{mustRule(t, "Blueprint(delete)", config.ScopeManaged)},
			},
			want:           Deny,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{"managed policy"},
		},
		{
			name: "ask triggers",
			in: Input{
				Token: bpDelete, Org: "org_a",
				AskRules:    []Rule{mustRule(t, "Blueprint(delete)", config.ScopeUser)},
				DefaultMode: "allow",
			},
			want:           Ask,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{`rule "Blueprint(delete)"`, "(user scope)"},
		},
		{
			name: "wildcard resource *(delete)",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Deny:        []Rule{mustRule(t, "*(delete)", config.ScopeUser)},
				DefaultMode: "allow",
			},
			want:           Deny,
			wantMatchedRaw: "*(delete)",
			wantReason:     []string{`denied by rule "*(delete)"`},
		},
		{
			name: "wildcard verb Blueprint(*)",
			in: Input{
				Token: bpArchive, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Blueprint(*)", config.ScopeProject)},
				DefaultMode: "deny",
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(*)",
			wantReason:     []string{"(project scope)"},
		},
		{
			name: "org-scoped rule does not match another org",
			in: Input{
				Token: taskComplete, Org: "org_b",
				Allow:       []Rule{mustRule(t, "Task(complete)@org_a", config.ScopeUser)},
				DefaultMode: "deny",
			},
			want:            Deny,
			wantFromDefault: true,
			wantReason:      []string{"no matching rule", "defaultMode=deny"},
		},
		{
			name: "org-scoped rule matches its org",
			in: Input{
				Token: taskComplete, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Task(complete)@org_a", config.ScopeUser)},
				DefaultMode: "deny",
			},
			want:           Allow,
			wantMatchedRaw: "Task(complete)@org_a",
		},
		{
			name: "rule without org matches any org",
			in: Input{
				Token: taskComplete, Org: "org_zzz",
				Allow:       []Rule{mustRule(t, "Task(complete)", config.ScopeUser)},
				DefaultMode: "deny",
			},
			want:           Allow,
			wantMatchedRaw: "Task(complete)",
		},
		{
			name: "org-scoped rule never matches empty org",
			in: Input{
				Token: taskComplete, Org: "",
				Allow:       []Rule{mustRule(t, "Task(complete)@org_a", config.ScopeUser)},
				DefaultMode: "deny",
			},
			want:            Deny,
			wantFromDefault: true,
			wantReason:      []string{"defaultMode=deny"},
		},
		{
			name: "case-insensitive resource+verb matching",
			in: Input{
				Token: Token{Resource: "blueprint", Verb: "delete"}, Org: "org_a",
				Allow:       []Rule{mustRule(t, "Blueprint(DELETE)", config.ScopeUser)},
				DefaultMode: "deny",
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(DELETE)",
		},
		{
			name: "allowManagedRulesOnly with matching managed allow",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:                 []Rule{mustRule(t, "Blueprint(delete)", config.ScopeManaged)},
				DefaultMode:           "deny",
				AllowManagedRulesOnly: true,
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{"(managed scope)"},
		},
		{
			name: "allowManagedRulesOnly without managed allow denies despite local allow",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:                 []Rule{mustRule(t, "Blueprint(delete)", config.ScopeLocal)},
				DefaultMode:           "allow",
				AllowManagedRulesOnly: true,
			},
			want:       Deny,
			wantReason: []string{"allowManagedRulesOnly", "Blueprint(delete)"},
		},
		{
			name: "allowManagedRulesOnly ignores non-managed allow when attributing",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow: []Rule{
					mustRule(t, "*(*)", config.ScopeUser), // would match first, but is not managed
					mustRule(t, "Blueprint(delete)", config.ScopeManaged),
				},
				AllowManagedRulesOnly: true,
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{"(managed scope)"},
		},
		{
			name: "allowManagedRulesOnly satisfied but deny still wins",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow:                 []Rule{mustRule(t, "Blueprint(delete)", config.ScopeManaged)},
				Deny:                  []Rule{mustRule(t, "Blueprint(delete)", config.ScopeLocal)},
				AllowManagedRulesOnly: true,
			},
			want:           Deny,
			wantMatchedRaw: "Blueprint(delete)",
			wantReason:     []string{"(local scope)"},
		},
		{
			name:            "defaultMode allow",
			in:              Input{Token: bpDelete, Org: "org_a", DefaultMode: "allow"},
			want:            Allow,
			wantFromDefault: true,
			wantReason:      []string{"no matching rule", "defaultMode=allow"},
		},
		{
			name:            "defaultMode deny",
			in:              Input{Token: bpDelete, Org: "org_a", DefaultMode: "deny"},
			want:            Deny,
			wantFromDefault: true,
			wantReason:      []string{"no matching rule", "defaultMode=deny"},
		},
		{
			name:            "defaultMode ask",
			in:              Input{Token: bpDelete, Org: "org_a", DefaultMode: "ask"},
			want:            Ask,
			wantFromDefault: true,
			wantReason:      []string{"no matching rule", "defaultMode=ask"},
		},
		{
			name:            "defaultMode empty resolves to ask",
			in:              Input{Token: bpDelete, Org: "org_a", DefaultMode: ""},
			want:            Ask,
			wantFromDefault: true,
			wantReason:      []string{"defaultMode=ask"},
		},
		{
			name:            "defaultMode unknown resolves to ask",
			in:              Input{Token: bpDelete, Org: "org_a", DefaultMode: "bogus"},
			want:            Ask,
			wantFromDefault: true,
			wantReason:      []string{"defaultMode=ask"},
		},
		{
			name:            "read verb list allowed under ask default",
			in:              Input{Token: Token{Resource: "Blueprint", Verb: "list"}, Org: "org_a", DefaultMode: "ask"},
			want:            Allow,
			wantFromDefault: true,
			wantReason:      []string{"read-only verb", "list"},
		},
		{
			name:            "read verb get allowed under empty default",
			in:              Input{Token: Token{Resource: "Task", Verb: "get"}, Org: "org_a", DefaultMode: ""},
			want:            Allow,
			wantFromDefault: true,
			wantReason:      []string{"read-only verb"},
		},
		{
			name: "explicit deny beats read-verb auto-allow",
			in: Input{
				Token: Token{Resource: "Blueprint", Verb: "list"}, Org: "org_a",
				Deny:        []Rule{mustRule(t, "Blueprint(list)", config.ScopeManaged)},
				DefaultMode: "ask",
			},
			want:           Deny,
			wantMatchedRaw: "Blueprint(list)",
		},
		{
			name: "explicit ask beats read-verb auto-allow",
			in: Input{
				Token: Token{Resource: "Blueprint", Verb: "export"}, Org: "org_a",
				AskRules:    []Rule{mustRule(t, "Blueprint(export)", config.ScopeUser)},
				DefaultMode: "ask",
			},
			want:           Ask,
			wantMatchedRaw: "Blueprint(export)",
		},
		{
			name:            "defaultMode deny lockdown denies read verbs too",
			in:              Input{Token: Token{Resource: "Blueprint", Verb: "list"}, Org: "org_a", DefaultMode: "deny"},
			want:            Deny,
			wantFromDefault: true,
			wantReason:      []string{"defaultMode=deny"},
		},
		{
			name: "first matching rule wins provenance",
			in: Input{
				Token: bpDelete, Org: "org_a",
				Allow: []Rule{
					mustRule(t, "Process(*)", config.ScopeUser), // no match
					mustRule(t, "Blueprint(*)", config.ScopeProject),
					mustRule(t, "Blueprint(delete)", config.ScopeUser),
				},
			},
			want:           Allow,
			wantMatchedRaw: "Blueprint(*)",
			wantReason:     []string{"(project scope)"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(tc.in)
			if res.Decision != tc.want {
				t.Errorf("Decision = %s, want %s (reason: %s)", res.Decision, tc.want, res.Reason)
			}
			if res.FromDefault != tc.wantFromDefault {
				t.Errorf("FromDefault = %v, want %v", res.FromDefault, tc.wantFromDefault)
			}
			if tc.wantMatchedRaw == "" {
				if res.MatchedRule != nil {
					t.Errorf("MatchedRule = %+v, want nil", res.MatchedRule)
				}
			} else if res.MatchedRule == nil {
				t.Errorf("MatchedRule = nil, want rule %q", tc.wantMatchedRaw)
			} else if res.MatchedRule.Raw != tc.wantMatchedRaw {
				t.Errorf("MatchedRule.Raw = %q, want %q", res.MatchedRule.Raw, tc.wantMatchedRaw)
			}
			for _, sub := range tc.wantReason {
				if !strings.Contains(res.Reason, sub) {
					t.Errorf("Reason %q does not contain %q", res.Reason, sub)
				}
			}
			if res.Reason == "" {
				t.Error("Reason is empty; every Result must carry a reason")
			}
		})
	}
}

// An ask rule of the managed settings asks, whatever the other settings allow. A
// managed allow rule answers it, and a deny rule of any settings comes first.
func TestEvaluateManagedAskRule(t *testing.T) {
	tok := Token{Resource: "Blueprint", Verb: "delete"}
	rule := func(scope config.Scope) []Rule { return []Rule{mustRule(t, "Blueprint(delete)", scope)} }
	managed := rule(config.ScopeManaged)
	for _, scope := range []config.Scope{config.ScopeUser, config.ScopeProject, config.ScopeLocal, config.ScopeFlags} {
		if got := Evaluate(Input{Token: tok, Allow: rule(scope), AskRules: managed}); got.Decision != Ask || got.MatchedRule == nil {
			t.Errorf("managed ask with an allow rule of the %s settings: %+v, want ask", scope, got)
		}
		if got := Evaluate(Input{Token: tok, Allow: rule(scope)}); got.Decision != Allow {
			t.Errorf("an allow rule of the %s settings alone: %+v, want allow", scope, got)
		}
		if got := Evaluate(Input{Token: tok, Allow: rule(scope), AskRules: rule(scope)}); got.Decision != Allow {
			t.Errorf("an allow and an ask rule of the %s settings: %+v, want allow", scope, got)
		}
	}
	if got := Evaluate(Input{Token: tok, Allow: managed, AskRules: managed}); got.Decision != Allow {
		t.Errorf("managed ask with a managed allow: %+v, want allow", got)
	}
	for _, scope := range []config.Scope{config.ScopeManaged, config.ScopeUser, config.ScopeProject} {
		if got := Evaluate(Input{Token: tok, Allow: managed, AskRules: managed, Deny: rule(scope)}); got.Decision != Deny {
			t.Errorf("managed ask with a deny rule of the %s settings: %+v, want deny", scope, got)
		}
	}
}

// A command that deletes can have another verb in its token. A deny or ask rule for
// the delete holds it back too, and an allow rule for the delete does not allow it.
func TestEvaluateDeleteByItsOtherName(t *testing.T) {
	in := Input{Token: Token{Resource: "Blueprint", Verb: "automation"}, Deletes: Token{Resource: "automation", Verb: "delete"}, DefaultMode: "allow"}
	every := []Rule{mustRule(t, "*(delete)", config.ScopeManaged)}
	deny, ask, allow := in, in, in
	deny.Deny, ask.AskRules, allow.Allow, allow.DefaultMode = every, every, every, "deny"
	for want, in := range map[Decision]Input{Deny: deny, Ask: ask} {
		if got := Evaluate(in); got.Decision != want || got.MatchedRule == nil {
			t.Errorf("*(delete) = %+v, want %s", got, want)
		}
		in.Deletes = Token{}
		if got := Evaluate(in); got.Decision != Allow {
			t.Errorf("*(delete) for a command that does not delete = %+v, want allow", got)
		}
	}
	if got := Evaluate(allow); got.Decision != Deny || !got.FromDefault {
		t.Errorf("an allow rule *(delete) = %+v, want the default mode", got)
	}
}

// Answering an approval task completes it. So deny and ask rules for
// Task(complete) apply to an answer, and an allow rule does not.
func TestEvaluateAnswerCompletesTheTask(t *testing.T) {
	complete := func(scope config.Scope) []Rule { return []Rule{mustRule(t, "task(Complete)@org_a", scope)} }
	for _, tc := range []struct {
		name string
		in   Input // Token and Org are set below
		want Decision
	}{
		{"managed deny", Input{Deny: complete(config.ScopeManaged), Allow: []Rule{mustRule(t, "Task(*)", config.ScopeUser)}}, Deny},
		{"deny", Input{Deny: complete(config.ScopeUser), DefaultMode: "allow"}, Deny},
		{"ask", Input{AskRules: complete(config.ScopeUser), DefaultMode: "allow"}, Ask},
		{"allow", Input{Allow: complete(config.ScopeUser), DefaultMode: "deny"}, Deny},
		{"managed allow only", Input{Allow: complete(config.ScopeManaged), AllowManagedRulesOnly: true, DefaultMode: "allow"}, Deny},
		{"deny for reopening", Input{Deny: []Rule{mustRule(t, "Task(reopen)", config.ScopeUser)}, DefaultMode: "allow"}, Allow},
	} {
		for _, verb := range []string{"approve", "reject"} {
			tc.in.Token, tc.in.Org = Token{Resource: "Task", Verb: verb}, "org_a"
			if res := Evaluate(tc.in); res.Decision != tc.want {
				t.Errorf("%s, Task(%s): Decision = %s, want %s (reason: %s)", tc.name, verb, res.Decision, tc.want, res.Reason)
			}
		}
	}

	// It works in one direction only: a rule for an answer leaves completing alone.
	in := Input{Token: Token{Resource: "Task", Verb: "complete"}, Deny: []Rule{mustRule(t, "Task(approve)", config.ScopeUser)}, DefaultMode: "allow"}
	if res := Evaluate(in); res.Decision != Allow {
		t.Errorf("deny Task(approve), Task(complete): Decision = %s, want allow", res.Decision)
	}
}

// TestEvaluateSkipsInvalidRulesNever documents that Evaluate trusts its
// inputs: rules arrive pre-parsed via Parse (invalid raw strings never
// become Rule values), so a zero Rule matches nothing but wildcard-free
// tokens only by accident. The CLI layer (toRules) drops unparseable rules.
func TestEvaluateEmptyInputs(t *testing.T) {
	res := Evaluate(Input{Token: Token{Resource: "Blueprint", Verb: "delete"}})
	if res.Decision != Ask || !res.FromDefault {
		t.Errorf("empty input = %s (FromDefault=%v), want ask from default", res.Decision, res.FromDefault)
	}
}
