package permissions

import (
	"fmt"

	"github.com/tallyfy/cli/internal/config"
)

// Evaluate applies the deny-wins algorithm from the package doc (spec §6.5).
func Evaluate(in Input) Result {
	// Deny and ask rules hold a delete back by either of its names.
	holds := func(r Rule, tok Token, org string) bool {
		return covers(r, tok, org) || covers(r, in.Deletes, org)
	}
	// 1. Managed deny rules are non-overridable.
	if r := firstMatch(in.Deny, in.Token, in.Org, true, holds); r != nil {
		return Result{
			Decision:    Deny,
			MatchedRule: r,
			Reason:      fmt.Sprintf("denied by managed policy rule %q (%s scope)", r.Raw, r.Scope),
		}
	}
	// 2. allowManagedRulesOnly: without a matching managed allow, deny.
	if in.AllowManagedRulesOnly && firstMatch(in.Allow, in.Token, in.Org, true, matches) == nil {
		return Result{
			Decision: Deny,
			Reason:   fmt.Sprintf("denied: allowManagedRulesOnly is set and no managed allow rule matches %s", in.Token),
		}
	}
	// 3. Any deny, from any scope.
	if r := firstMatch(in.Deny, in.Token, in.Org, false, holds); r != nil {
		return Result{
			Decision:    Deny,
			MatchedRule: r,
			Reason:      fmt.Sprintf("denied by rule %q (%s scope)", r.Raw, r.Scope),
		}
	}
	// 4. A managed ask rule, unless a managed allow rule answers it. An allow rule
	// of any other scope does not.
	if r := firstMatch(in.AskRules, in.Token, in.Org, true, holds); r != nil && firstMatch(in.Allow, in.Token, in.Org, true, matches) == nil {
		return askResult(r)
	}
	// 5. Any allow. When allowManagedRulesOnly is set, non-managed allow
	// rules are ignored (types.go contract).
	if r := firstMatch(in.Allow, in.Token, in.Org, in.AllowManagedRulesOnly, matches); r != nil {
		return Result{
			Decision:    Allow,
			MatchedRule: r,
			Reason:      fmt.Sprintf("allowed by rule %q (%s scope)", r.Raw, r.Scope),
		}
	}
	// 6. Any ask.
	if r := firstMatch(in.AskRules, in.Token, in.Org, false, holds); r != nil {
		return askResult(r)
	}
	// 7. No rule matched: defaultMode decides ("allow"/"deny"; anything
	// else, including "ask" and "", resolves to Ask).
	d := Ask
	switch in.DefaultMode {
	case "allow":
		d = Allow
	case "deny":
		d = Deny
	}
	// Read-only verbs are allowed by default even under the "ask" default,
	// mirroring the read=allowed / write=ask model: a script or CI job must be
	// able to list, get, export, and wait without --yes. An explicit deny or
	// ask rule (evaluated above) still wins, and an explicit defaultMode="deny"
	// lockdown still denies reads.
	if d == Ask && isReadVerb(in.Token.Verb) {
		return Result{
			Decision:    Allow,
			FromDefault: true,
			Reason:      fmt.Sprintf("read-only verb %q allowed by default (ask mode)", in.Token.Verb),
		}
	}
	return Result{
		Decision:    d,
		FromDefault: true,
		Reason:      fmt.Sprintf("no matching rule; defaultMode=%s", d),
	}
}

func askResult(r *Rule) Result {
	return Result{
		Decision:    Ask,
		MatchedRule: r,
		Reason:      fmt.Sprintf("confirmation required by rule %q (%s scope)", r.Raw, r.Scope),
	}
}

// readVerbs are non-mutating actions that default to Allow: they cannot change
// data, so requiring --yes for them would break scripting and CI. An explicit
// deny/ask rule or defaultMode="deny" still governs them.
var readVerbs = map[string]bool{
	"list":   true,
	"get":    true,
	"export": true,
	"steps":  true,
	"wait":   true,
}

func isReadVerb(verb string) bool { return readVerbs[verb] }

// firstMatch returns a copy of the first rule that applies to tok+org,
// optionally considering only managed-scope rules. applies is matches for allow
// rules and holds for the others. Nil when nothing applies.
func firstMatch(rules []Rule, tok Token, org string, managedOnly bool, applies func(Rule, Token, string) bool) *Rule {
	for i := range rules {
		if managedOnly && rules[i].Scope != config.ScopeManaged {
			continue
		}
		if applies(rules[i], tok, org) {
			r := rules[i]
			return &r
		}
	}
	return nil
}
