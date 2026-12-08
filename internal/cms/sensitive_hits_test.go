package cms

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"
)

func seedHits(t *testing.T, a *App) (User, User) {
	t.Helper()
	alice := User{Username: "alice", DisplayName: "Alice", Email: "alice@example.com", Role: RoleAuthor}
	bob := User{Username: "bob", DisplayName: "Bob", Email: "bob@example.com", Role: RoleAuthor}
	if err := a.db.Create(&alice).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&bob).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	hits := []SensitiveHit{
		{UserID: alice.ID, Kind: "question", TargetID: 11, Word: "fuck", Action: "block", CreatedAt: now},
		{UserID: alice.ID, Kind: "answer", TargetID: 12, Word: "fuck", Action: "mask", CreatedAt: now.Add(time.Second)},
		{UserID: bob.ID, Kind: "comment", TargetID: 13, Word: "傻逼", Action: "mask", CreatedAt: now.Add(2 * time.Second)},
		{UserID: bob.ID, Kind: "question", TargetID: 14, Word: "spam", Action: "mask", CreatedAt: now.Add(3 * time.Second)},
	}
	if err := a.db.Create(&hits).Error; err != nil {
		t.Fatal(err)
	}
	return alice, bob
}

func TestHitAggregation(t *testing.T) {
	a := newTestApp(t)
	seedHits(t, a)

	top := a.hitWordStats("all", 10)
	if len(top) != 3 {
		t.Fatalf("高频词数量 = %d, want 3: %+v", len(top), top)
	}
	if top[0].Word != "fuck" || top[0].Count != 2 {
		t.Fatalf("第一名应为 fuck(2)，实际 %+v", top[0])
	}

	blocked := a.hitWordStats("block", 10)
	if len(blocked) != 1 || blocked[0].Word != "fuck" || blocked[0].Count != 1 {
		t.Fatalf("拒绝筛选统计不对: %+v", blocked)
	}

	kinds := a.hitKindStats("all")
	if len(kinds) != 3 {
		t.Fatalf("来源种类 = %d, want 3: %+v", len(kinds), kinds)
	}
	labels := map[string]string{}
	for _, k := range kinds {
		labels[k.Kind] = k.Label
	}
	if labels["question"] != "问题" || labels["comment"] != "评论" {
		t.Fatalf("来源标签没有翻译: %+v", labels)
	}

	if got := a.hitUserCount("all"); got != 2 {
		t.Fatalf("涉及成员 = %d, want 2", got)
	}
	if got := a.hitUserCount("block"); got != 1 {
		t.Fatalf("拒绝筛选涉及成员 = %d, want 1", got)
	}
}

func TestHitsCSVExport(t *testing.T) {
	a := newTestApp(t)
	seedHits(t, a)

	var buf bytes.Buffer
	n, err := a.writeHitsCSV(&buf, "all")
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if n != 4 {
		t.Fatalf("导出 %d 条，want 4", n)
	}
	raw := buf.String()
	if !strings.HasPrefix(raw, "\ufeff") {
		t.Fatal("CSV 应以 UTF-8 BOM 开头，方便 Excel 打开中文")
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(raw, "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatalf("CSV 解析失败: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("行数 = %d，应为表头 + 4 行", len(rows))
	}
	if rows[0][0] != "时间" || rows[0][4] != "命中词" {
		t.Fatalf("表头不对: %+v", rows[0])
	}
	found := false
	for _, row := range rows[1:] {
		if row[4] == "fuck" && row[5] == "拒绝" && row[1] == "Alice" && row[2] == "问题" {
			found = true
		}
	}
	if !found {
		t.Fatalf("CSV 缺少 alice 的拒绝记录: %+v", rows)
	}

	buf.Reset()
	if n, err := a.writeHitsCSV(&buf, "block"); err != nil || n != 1 {
		t.Fatalf("按拒绝导出: n=%d err=%v", n, err)
	}
}

func TestHitsCSVEscapesFormula(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "eve", Email: "eve@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&SensitiveHit{UserID: u.ID, Kind: "comment", TargetID: 1, Word: "=cmd|' /C calc'!A0", Action: "mask", CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := a.writeHitsCSV(&buf, "all"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "'=cmd") {
		t.Fatalf("导出内容没有对公式做转义: %s", buf.String())
	}
}

func TestCsvCell(t *testing.T) {
	cases := map[string]string{
		"":        "",
		"正常":      "正常",
		"=1+1":    "'=1+1",
		"+86":     "'+86",
		"-5":      "'-5",
		"@user":   "'@user",
		"plain-x": "plain-x",
		"fuck":    "fuck",
		"a=b":     "a=b",
	}
	for in, want := range cases {
		if got := csvCell(in); got != want {
			t.Fatalf("csvCell(%q) = %q, want %q", in, got, want)
		}
	}
}
