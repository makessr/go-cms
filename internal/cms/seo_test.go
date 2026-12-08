package cms

import "testing"

func TestValidPrefix(t *testing.T) {
	cases := map[string]bool{
		"archives": true,
		"post-2":   true,
		"":         false,
		"Writing":  false,
		"a/b":      false,
		"文章":       false,
	}
	for in, want := range cases {
		if got := validPrefix(in); got != want {
			t.Fatalf("validPrefix(%q)=%v, want %v", in, got, want)
		}
	}
}

func TestPostURLUsesPrefix(t *testing.T) {
	p := Post{Slug: "hello", Type: TypePost}
	if got := p.URL(); got != "/archives/hello" {
		t.Fatalf("默认前缀地址错误: %s", got)
	}
	SetPostPrefix("writing")
	defer SetPostPrefix("archives")
	if got := p.URL(); got != "/writing/hello" {
		t.Fatalf("自定义前缀地址错误: %s", got)
	}
	SetPostPrefix("Bad Prefix/../x")
	if got := p.URL(); got != "/archives/hello" {
		t.Fatalf("非法前缀应回落: %s", got)
	}
}
