// Package authz is a small policy engine that combines role-based and
// attribute-based access control — the question every request must
// answer after authentication: may this subject do this action to this
// resource, now?
//
// Design decisions made explicit here:
//
//   - Default deny. A request is allowed only when something explicitly
//     allows it; an unknown role, action or resource type gets nothing.
//   - Deny overrides allow. A matching deny rule wins however many
//     roles or rules would permit the request, so a restriction cannot
//     be undone by adding a role.
//   - Tenant isolation is structural. It is checked before any role or
//     rule, so no policy can grant access across tenants by mistake.
//   - RBAC grants the coarse capability ("editors may update
//     documents"); ABAC conditions narrow it ("only their own, and only
//     while unlocked") or restrict it for everyone.
//   - Decisions carry a reason, because an authorization system that
//     cannot explain itself cannot be audited or debugged.
//
// The engine is a teaching model: policy lives in memory, it is built
// once and then only read, and loading, versioning and distributing
// policy are left out.
package authz

import (
	"fmt"
	"slices"
)

// Subject is the authenticated caller. Build it from verified
// credentials and server-side data, never from request fields the
// caller controls.
type Subject struct {
	ID     string
	Tenant string
	Roles  []string
	MFA    bool // the session used multi-factor authentication
}

// Resource is the object being acted on, loaded from the server's own
// store so its attributes can be trusted.
type Resource struct {
	Type   string
	ID     string
	Tenant string
	Owner  string
	Locked bool
}

// Request is one authorization question.
type Request struct {
	Subject  Subject
	Action   string
	Resource Resource
}

// Condition is an attribute predicate over a request.
type Condition func(Request) bool

// IsOwner holds when the subject owns the resource.
func IsOwner(r Request) bool {
	return r.Subject.ID != "" && r.Subject.ID == r.Resource.Owner
}

// Permission allows one action on one resource type, optionally only
// When a condition holds.
type Permission struct {
	Action string
	Type   string
	When   Condition // nil means always
}

// Role is a named set of permissions that may inherit other roles.
type Role struct {
	Name        string
	Inherits    []string
	Permissions []Permission
}

// DenyRule forbids any request for which Applies returns true.
type DenyRule struct {
	Name    string
	Applies Condition
}

// Decision is the answer and why.
type Decision struct {
	Allowed bool
	Reason  string
}

// Engine evaluates requests. It is safe for concurrent use because it
// is never modified after New returns.
type Engine struct {
	roles  map[string]Role
	denies []DenyRule
}

// New builds an engine. It rejects duplicate roles, references to
// unknown parents and inheritance cycles, so a broken policy fails at
// start-up rather than at decision time.
func New(roles []Role, denies []DenyRule) (*Engine, error) {
	e := &Engine{roles: make(map[string]Role, len(roles)), denies: slices.Clone(denies)}
	for _, r := range roles {
		if _, dup := e.roles[r.Name]; dup {
			return nil, fmt.Errorf("authz: role %q defined twice", r.Name)
		}
		r.Inherits = slices.Clone(r.Inherits)
		r.Permissions = slices.Clone(r.Permissions)
		e.roles[r.Name] = r
	}
	const visiting, done = 1, 2
	state := map[string]int{}
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case visiting:
			return fmt.Errorf("authz: role inheritance cycle at %q", name)
		case done:
			return nil
		}
		role, ok := e.roles[name]
		if !ok {
			return fmt.Errorf("authz: unknown role %q", name)
		}
		state[name] = visiting
		for _, parent := range role.Inherits {
			if err := visit(parent); err != nil {
				return err
			}
		}
		state[name] = done
		return nil
	}
	for name := range e.roles {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	for _, d := range denies {
		if d.Applies == nil {
			return nil, fmt.Errorf("authz: deny rule %q has no condition", d.Name)
		}
	}
	return e, nil
}

// Decide answers one request.
func (e *Engine) Decide(req Request) Decision {
	if req.Subject.ID == "" {
		return Decision{Reason: "no authenticated subject"}
	}
	if req.Subject.Tenant == "" || req.Subject.Tenant != req.Resource.Tenant {
		return Decision{Reason: "tenant mismatch"}
	}
	for _, d := range e.denies {
		if d.Applies(req) {
			return Decision{Reason: "denied by rule " + d.Name}
		}
	}
	seen := map[string]bool{}
	pending := slices.Clone(req.Subject.Roles)
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		role, ok := e.roles[name]
		if !ok {
			continue // an unknown role grants nothing
		}
		for _, p := range role.Permissions {
			if p.Action == req.Action && p.Type == req.Resource.Type && (p.When == nil || p.When(req)) {
				return Decision{Allowed: true, Reason: "allowed by role " + name}
			}
		}
		pending = append(pending, role.Inherits...)
	}
	return Decision{Reason: "no permission grants this request"}
}
