package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/config"
	"starline/internal/store"
)

func TestWebsiteRefreshMissingGroupPreservesProfile(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(filepath.Join(t.TempDir(), "profile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p := store.ProfileRecord{ID: "remote", Kind: store.ProfileKindRemote, Name: "Remote", Active: true}
	if err := st.UpsertProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWebsiteRule(ctx, p.ID, store.WebsiteRule{Host: "lab.example", Group: "Work"}); err != nil {
		t.Fatal(err)
	}
	coord := NewRuntimeCoordinator(RuntimeCoordinatorOptions{Ctx: ctx})
	defer coord.EventBus().Close()
	committed := false
	err = validateAndApplyActiveProfileWithCommit(ctx, st, coord, config.DefaultConfig(), t.TempDir(), p.ID, []byte("proxy-groups: []\nrules: [\"MATCH,DIRECT\"]\n"), func(context.Context) error { committed = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "website") || committed {
		t.Fatalf("missing group: committed=%v err=%v", committed, err)
	}
}
