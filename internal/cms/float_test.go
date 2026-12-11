package cms

import "testing"

func TestFloatIcon(t *testing.T) {
	cases := map[string]string{
		"/feed.xml":       "rss",
		"/rss.xml":        "rss",
		"/community":      "community",
		"/community/tags": "community",
		"/admin":          "admin",
		"/shop":           "cart",
		"/cart":           "cart",
		"mailto:a@b.c":    "mail",
		"/page/about":     "link",
		"https://x.io":    "link",
	}
	for url, want := range cases {
		if got := floatIcon(url); got != want {
			t.Errorf("floatIcon(%q) = %q, want %q", url, got, want)
		}
	}
}
