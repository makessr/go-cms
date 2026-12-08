package cms

import (
	"regexp"
	"testing"
)

func TestWhitelistTermsSplitsAndSorts(t *testing.T) {
	terms := whitelistTerms("测试环境，短语\n另一个词")
	if len(terms) != 3 {
		t.Fatalf("want 3 terms, got %d (%v)", len(terms), terms)
	}
	if terms[0] != "测试环境" {
		t.Fatalf("longest term should come first, got %q", terms[0])
	}
}

func TestGuardWhitelistRestores(t *testing.T) {
	guarded, restore := guardWhitelist("这是测试环境里的广告", []string{"测试环境"})
	if guarded == "这是测试环境里的广告" {
		t.Fatal("whitelisted phrase should be replaced by a placeholder")
	}
	if restore(guarded) != "这是测试环境里的广告" {
		t.Fatalf("restore mismatch: %q", restore(guarded))
	}
}

func TestMaskSensitiveKeepsRuneLength(t *testing.T) {
	re := regexp.MustCompile("(?i)(" + regexp.QuoteMeta("广告") + ")")
	got := maskSensitive("这里有广告和广告牌", re)
	if got != "这里有**和**牌" {
		t.Fatalf("unexpected mask: %q", got)
	}
}

func TestApplyFilterLiteralRegexAndWhitelist(t *testing.T) {
	re := regexp.MustCompile("(?i)(" + regexp.QuoteMeta("广告") + "|(?:1[3-9]\\d{9}))")

	out, blocked := applyFilter("这里没有敏感词", re, "", "mask")
	if blocked || out != "这里没有敏感词" {
		t.Fatalf("clean text should stay: %q blocked=%v", out, blocked)
	}

	out, _ = applyFilter("这是广告，电话 13800138000", re, "", "mask")
	if out != "这是**，电话 ***********" {
		t.Fatalf("literal+regex mask mismatch: %q", out)
	}

	out, _ = applyFilter("这是广告", re, "广告", "mask")
	if out != "这是广告" {
		t.Fatalf("whitelist should protect the phrase: %q", out)
	}

	_, blocked = applyFilter("这里有广告", re, "", "block")
	if !blocked {
		t.Fatal("block action should reject the text")
	}

	_, blocked = applyFilter("这里有广告", re, "广告", "block")
	if blocked {
		t.Fatal("whitelisted phrase should pass even in block mode")
	}
}
