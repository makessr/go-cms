package cms

import "testing"

func TestParseSidebarLayout(t *testing.T) {
	cases := []struct {
		name     string
		pageType string
		raw      string
		want     []string
	}{
		{"empty uses default", "home", "", []string{"announce", "stats", "hot", "replies", "subscribe", "post_tags"}},
		{"none means hidden", "home", "none", nil},
		{"ordered by number", "home", "subscribe:1,hot:2,stats:3", []string{"subscribe", "hot", "stats"}},
		{"duplicates dropped", "home", "hot:1,hot:2", []string{"hot"}},
		{"unknown ignored", "home", "hot:1,bogus:2", []string{"hot"}},
		{"bad number falls back", "home", "hot:x,stats:1", []string{"stats", "hot"}},
		{"shop keys only", "shop", "", []string{"hot_products", "cart", "announce", "subscribe"}},
		{"shop ignores generic keys", "shop", "hot:1,hot_products:2", []string{"hot_products"}},
		{"community keys", "community", "stats:1,hot_questions:2", []string{"stats", "hot_questions"}},
	}
	for _, tc := range cases {
		got := parseSidebarLayout(tc.pageType, tc.raw)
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
	for _, pageType := range []string{"home", "shop", "community"} {
		keys := sidebarModuleKeysFor(pageType)
		got := parseSidebarLayout(pageType, defaultSidebarLayout(pageType))
		if len(got) != len(keys) {
			t.Fatalf("%s: got %v want %v", pageType, got, keys)
		}
		for i := range keys {
			if got[i] != keys[i] {
				t.Fatalf("%s: got %v want %v", pageType, got, keys)
			}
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

	shopCtx := newFormContext(t, "sb_shop_hot_products=1&sb_shop_hot_products_n=2&sb_shop_cart=0&sb_shop_hot=1")
	if v := sidebarLayoutValue(shopCtx, "shop"); v != "hot_products:2" {
		t.Fatalf("shop layout: got %q", v)
	}
}
