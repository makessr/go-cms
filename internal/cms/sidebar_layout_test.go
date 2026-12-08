package cms

import "testing"

func TestParseSidebarLayout(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"empty uses default", "", []string{"announce", "stats", "hot", "replies", "subscribe"}},
		{"none means hidden", "none", nil},
		{"ordered by number", "subscribe:1,hot:2,stats:3", []string{"subscribe", "hot", "stats"}},
		{"duplicates dropped", "hot:1,hot:2", []string{"hot"}},
		{"unknown ignored", "hot:1,bogus:2", []string{"hot"}},
		{"bad number falls back", "hot:x,stats:1", []string{"stats", "hot"}},
	}
	for _, tc := range cases {
		got := parseSidebarLayout(tc.raw)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
			}
		}
	}
}

func TestDefaultSidebarLayoutRoundTrip(t *testing.T) {
	got := parseSidebarLayout(defaultSidebarLayout())
	want := []string{"announce", "stats", "hot", "replies", "subscribe"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("default layout: got %v want %v", got, want)
		}
	}
}

func TestSidebarLayoutValueFromForm(t *testing.T) {
	ctx := newFormContext(t, "sb_post_stats=1&sb_post_stats_n=2&sb_post_subscribe=1&sb_post_subscribe_n=1&sb_post_hot=0")
	got := sidebarLayoutValue(ctx, "post")
	if got != "subscribe:1,stats:2" {
		t.Fatalf("got %q", got)
	}

	ctx2 := newFormContext(t, "sb_home_hot=0")
	ctx3 := newFormContext(t, "sb_home_hot=0&sb_home_hot=1&sb_home_hot_n=1")
	if v := sidebarLayoutValue(ctx3, "home"); v != "hot:1" {
		t.Fatalf("hidden+checkbox: got %q", v)
	}
	if v := sidebarLayoutValue(ctx2, "home"); v != "none" {
		t.Fatalf("expected none, got %q", v)
	}
}
