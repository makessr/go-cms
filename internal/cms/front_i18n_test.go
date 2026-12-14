package cms

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// frontTplT 匹配前台模板里的 {{T $.lang `字面量`}} / {{T .lang "字面量"}} 调用。
// 动态参数（如 {{T $.lang .Label}}）不是字面量文案，这里不匹配。
var frontTplT = regexp.MustCompile("T\\s+\\$?\\.lang\\s+(?:`([^`]*)`|\"((?:[^\"\\\\]|\\\\.)*)\")")

// TestFrontENMatchesTemplates 保证模板里 {{T ...}} 用到的每个字面量键，在 frontEN 里都有非空英文。
// 新增前台文案时如果只改模板、漏补英文，前台会在中文页面里混出原中文键，这里直接报错。
func TestFrontENMatchesTemplates(t *testing.T) {
	chdirModuleRoot(t)

	used := map[string]string{} // 键 -> 首次出现位置
	err := filepath.WalkDir("templates", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(body)
		for _, m := range frontTplT.FindAllStringSubmatchIndex(text, -1) {
			var key string
			if m[2] >= 0 {
				key = text[m[2]:m[3]]
			} else {
				key = text[m[4]:m[5]]
			}
			if _, ok := used[key]; !ok {
				line := 1 + strings.Count(text[:m[0]], "\n")
				used[key] = path + ":" + strconv.Itoa(line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描模板失败: %v", err)
	}

	var missing []string
	for key, where := range used {
		if strings.TrimSpace(frontEN[key]) == "" {
			missing = append(missing, where+" 缺少 frontEN["+key+"]")
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("有 %d 个模板文案键缺少英文翻译:\n%s", len(missing), strings.Join(missing, "\n"))
	}

	for key, val := range frontEN {
		if strings.TrimSpace(val) == "" {
			t.Fatalf("frontEN[%s] 的英文是空串", key)
		}
	}
}
