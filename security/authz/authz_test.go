package authz

import "testing"

func policy(t *testing.T) *Engine {
	t.Helper()
	e, err := New(
		[]Role{
			{Name: "viewer", Permissions: []Permission{{Action: "read", Type: "doc"}}},
			{Name: "author", Inherits: []string{"viewer"}, Permissions: []Permission{
				{Action: "update", Type: "doc", When: IsOwner},
				{Action: "delete", Type: "doc", When: IsOwner},
			}},
			{Name: "admin", Inherits: []string{"author"}, Permissions: []Permission{
				{Action: "update", Type: "doc"},
				{Action: "delete", Type: "doc"},
			}},
		},
		[]DenyRule{
			{Name: "locked-is-read-only", Applies: func(r Request) bool {
				return r.Resource.Locked && r.Action != "read"
			}},
			{Name: "delete-needs-mfa", Applies: func(r Request) bool {
				return r.Action == "delete" && !r.Subject.MFA
			}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func request(role, action string) Request {
	return Request{
		Subject:  Subject{ID: "u1", Tenant: "acme", Roles: []string{role}, MFA: true},
		Action:   action,
		Resource: Resource{Type: "doc", ID: "d1", Tenant: "acme", Owner: "u2"},
	}
}

func TestRolesInheritAndConditionsNarrow(t *testing.T) {
	e := policy(t)
	for _, tc := range []struct {
		role, action, owner string
		want                bool
	}{
		{"viewer", "read", "u2", true},
		{"viewer", "update", "u1", false},
		{"author", "read", "u2", true}, // inherited
		{"author", "update", "u1", true},
		{"author", "update", "u2", false}, // not the owner
		{"admin", "update", "u2", true},
		{"stranger", "read", "u2", false},
		{"admin", "publish", "u2", false}, // unknown action
	} {
		req := request(tc.role, tc.action)
		req.Resource.Owner = tc.owner
		if got := e.Decide(req); got.Allowed != tc.want {
			t.Errorf("%s %s (owner %s) = %+v, want %v", tc.role, tc.action, tc.owner, got, tc.want)
		}
	}
}

func TestNoRoleCrossesATenantBoundary(t *testing.T) {
	e := policy(t)
	req := request("admin", "read")
	req.Resource.Tenant = "globex"
	if e.Decide(req).Allowed {
		t.Error("admin of one tenant read another tenant's document")
	}
	req.Subject.Tenant, req.Resource.Tenant = "", ""
	if e.Decide(req).Allowed {
		t.Error("two empty tenants must not match")
	}
}

func TestDenyOverridesEveryAllow(t *testing.T) {
	e := policy(t)
	locked := request("admin", "update")
	locked.Resource.Locked = true
	if d := e.Decide(locked); d.Allowed || d.Reason != "denied by rule locked-is-read-only" {
		t.Errorf("locked update = %+v", d)
	}
	noMFA := request("admin", "delete")
	noMFA.Subject.MFA = false
	if e.Decide(noMFA).Allowed {
		t.Error("delete without MFA was allowed")
	}
}

func TestAnonymousSubjectsGetNothing(t *testing.T) {
	req := request("admin", "read")
	req.Subject.ID = ""
	if policy(t).Decide(req).Allowed {
		t.Error("anonymous request allowed")
	}
}

func TestBrokenPoliciesFailAtConstruction(t *testing.T) {
	for name, roles := range map[string][]Role{
		"cycle":     {{Name: "a", Inherits: []string{"b"}}, {Name: "b", Inherits: []string{"a"}}},
		"unknown":   {{Name: "a", Inherits: []string{"missing"}}},
		"duplicate": {{Name: "a"}, {Name: "a"}},
	} {
		if _, err := New(roles, nil); err == nil {
			t.Errorf("%s policy was accepted", name)
		}
	}
	if _, err := New(nil, []DenyRule{{Name: "empty"}}); err == nil {
		t.Error("deny rule without a condition was accepted")
	}
}
