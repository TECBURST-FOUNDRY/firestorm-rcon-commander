// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"slices"
	"testing"
)

func TestChatReviewNeedsLogViewEverywhere(t *testing.T) {
	s, _ := newSvc(t)
	if Requires(ChatReview) != LogView || Requires(ConsoleRun) != PlayersViewIdentifiers || Requires(LogView) != "" {
		t.Fatal("the dependencies of the catalogue changed")
	}
	// chat.review everywhere, log.view only on eu1: the review works on eu1 only
	s.PutRole(Role{ID: "r_rev", Name: "Reviewer", Perms: []Perm{ServersView, ChatReview}})
	s.PutRole(Role{ID: "r_log", Name: "Reader", Perms: []Perm{LogView}})
	s.AddBinding("r_rev", UserSubject("u"), AllScope)
	s.AddBinding("r_log", UserSubject("u"), Scope{Kind: ScopeServers, Servers: []string{"eu1"}})
	p := s.Principal("u", "u")
	if !s.Can(p, ChatReview, "eu1") || s.Can(p, ChatReview, "eu2") || s.Can(p, ChatReview, "us1") {
		t.Fatal("chat.review is effective only where log.view is held")
	}
	if got := s.ServersWith(p, ChatReview); !slices.Equal(got, []string{"eu1"}) {
		t.Fatalf("servers with chat.review: %v", got)
	}
	if !s.Any(p, ChatReview) {
		t.Fatal("any")
	}
	if s.All(p, ChatReview) {
		t.Fatal("all: log.view is not held everywhere")
	}
	if d := s.Explain(p, ChatReview, "eu2"); d.Allowed || d.Reason != ReasonNeedsLogView {
		t.Fatalf("explain eu2: %+v", d)
	}
	if d := s.Explain(p, ChatReview, "eu1"); !d.Allowed {
		t.Fatalf("explain eu1: %+v", d)
	}
	// without log.view anywhere it is nothing at all
	s.AddBinding("r_rev", UserSubject("lonely"), AllScope)
	if s.Any(s.Principal("lonely", "lonely"), ChatReview) {
		t.Fatal("chat.review without log.view")
	}
	// a tag scope the same way: the grant that covers the tag itself needs log.view on that tag too
	s.AddBinding("r_rev", UserSubject("tagged"), Scope{Kind: ScopeTags, Tags: []string{"eu"}})
	tg := s.Principal("tagged", "tagged")
	if tg.holdsForTag(ChatReview, "eu") {
		t.Fatal("holdsForTag ignores the dependency")
	}
	s.AddBinding("r_log", UserSubject("tagged"), Scope{Kind: ScopeTags, Tags: []string{"eu"}})
	if !s.Principal("tagged", "tagged").holdsForTag(ChatReview, "eu") {
		t.Fatal("holdsForTag with both")
	}
}

func TestChatReviewInRolesAndTemplates(t *testing.T) {
	svc, rt, _ := rootSvc(t)
	if _, err := svc.CreateRole(rt, "Only review", []Perm{ChatReview}); !errors.Is(err, ErrDependency) {
		t.Fatalf("chat.review without log.view: %v", err)
	}
	if _, err := svc.CreateRole(rt, "Review ok", []Perm{ChatReview, LogView}); err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, r := range Templates() {
		has[r.ID] = slices.Contains(r.Perms, ChatReview)
		if has[r.ID] && !slices.Contains(r.Perms, LogView) {
			t.Fatalf("%s holds chat.review without log.view", r.ID)
		}
	}
	if has[RoleViewer] || !has[RoleModerator] || !has[RoleAdmin] || !has[RoleSuperAdmin] {
		t.Fatalf("templates: %v", has)
	}
	if IsGlobal(ChatReview) || TokenForbidden(Role{ID: "x", Perms: []Perm{LogView, ChatReview}}) {
		t.Fatal("chat.review is scopable and a token may hold it")
	}
}
