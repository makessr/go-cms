package cms

import (
	"fmt"
	"strings"
	"time"
)

// mdTopic 是示例教程的一节素材。
type mdTopic struct {
	Title    string
	Lead     string
	Points   []string
	Code     string
	Pitfalls []string
}

// mdTopics 组成「Markdown 教程」系列，示例数据会循环使用它们。
var mdTopics = []mdTopic{
	{
		Title: "标题与文档结构",
		Lead:  "标题是文章的骨架。读者扫一眼标题层级，就知道这篇内容值不值得读下去；搜索引擎也靠它判断段落之间的关系。",
		Points: []string{
			"`#` 到 `######` 一共六级，正文里通常只用到三级",
			"一篇文档只保留一个一级标题，其余按层级递进，不要跳级",
			"标题前后留空行，兼容性最好",
		},
		Code: "# 一级标题\n\n## 二级标题\n\n### 三级标题\n\n正文从这里开始。",
		Pitfalls: []string{
			"用标题代替加粗：标题会进入大纲，滥用会让目录变得难以阅读",
			"在标题里写超长句子，侧边目录会被撑开",
		},
	},
	{
		Title: "段落、换行与空白",
		Lead:  "Markdown 对空白敏感：一个空行代表新段落，行尾两个空格代表换行。理解这两条，排版就不会忽紧忽松。",
		Points: []string{
			"段落之间空一行，阅读节奏最舒服",
			"行尾加两个空格或反斜杠可以强制换行",
			"不要用连续空行硬撑间距，交给样式处理",
		},
		Code: "第一段。\n\n第二段。\n\n这一行结尾有两个空格，  \n所以会换行。",
		Pitfalls: []string{
			"从别的编辑器粘贴时带入大量不可见空格，导致渲染错位",
			"把列表前后的空行省掉，某些解析器会把列表吞进段落",
		},
	},
	{
		Title: "强调、加粗与删除线",
		Lead:  "强调是为了让关键信息跳出来，不是给整段文字描边。克制使用，重点才有重量。",
		Points: []string{
			"`*斜体*` 表示强调，`**加粗**` 表示更强的重要性",
			"`~~删除线~~` 适合标注已废弃的结论",
			"中英文混排时，标记符号紧贴文字即可，不必加空格",
		},
		Code: "这是 *斜体*，这是 **加粗**，这是 ~~删除线~~。\n\n也可以组合：***又粗又斜***。",
		Pitfalls: []string{
			"整段加粗等于没有重点",
			"下划线语法在多数解析器里不生效，别依赖它",
		},
	},
	{
		Title: "有序列表与无序列表",
		Lead:  "列表适合步骤和并列项。有序列表强调顺序，无序列表强调同类，混用会让结构变模糊。",
		Points: []string{
			"无序列表用 `-`、`*`、`+`，同一篇里保持一致",
			"有序列表的数字只是占位，渲染时会自动重排",
			"嵌套列表要缩进两到四个空格",
		},
		Code: "- 准备环境\n- 初始化项目\n  - 安装依赖\n  - 配置数据库\n- 启动服务",
		Pitfalls: []string{
			"缩进不一致导致嵌套层级错乱",
			"列表项里放多个段落时忘记空行，第二段被并进第一项",
		},
	},
	{
		Title: "引用块的使用场景",
		Lead:  "引用块天生带有「这段不是我的话」的语义，适合摘录、提示和旁注。",
		Points: []string{
			"`>` 开头即可，支持多行与嵌套",
			"引用里可以放列表、代码和标题",
			"提示类内容常用「注意」「提示」开头，形成稳定的视觉标记",
		},
		Code: "> **注意**\n> 这是一段提示，读者会把它当成补充信息。\n>\n> - 引用里的列表同样生效\n> - 缩进保持一致即可",
		Pitfalls: []string{
			"用引用块代替正文，大段文字缩进后阅读体验很差",
			"空行没加 `>`，引用被提前截断",
		},
	},
	{
		Title: "行内代码与代码块",
		Lead:  "技术文章里，代码是最容易出错的部分。行内代码用于标识符，代码块用于可运行的片段。",
		Points: []string{
			"行内代码用反引号包裹，适合变量名、命令、文件名",
			"代码块用三个反引号，并在开头标注语言以获得高亮",
			"长代码只保留关键片段，其余用注释省略",
		},
		Code: "运行 `go run .` 启动服务。\n\n```go\nfunc main() {\n    fmt.Println(\"hello\")\n}\n```",
		Pitfalls: []string{
			"代码块语言标注写错，高亮失效但不报错",
			"代码里含反引号时，外层围栏要加长到四个反引号",
		},
	},
	{
		Title: "链接与参考式写法",
		Lead:  "链接是内容的出口。行内链接直观，参考式链接让正文更干净，适合脚注密集的文章。",
		Points: []string{
			"行内写法：`[文字](https://example.com)`",
			"参考式写法把地址集中到文末，正文只留标记",
			"给链接加 title 可以在悬停时显示补充说明",
		},
		Code: "行内链接：[Go 官网](https://go.dev \"Go 官方网站\")。\n\n参考式链接：[文档][1]\n\n[1]: https://go.dev/doc",
		Pitfalls: []string{
			"地址里带空格没有用尖括号包住，链接会被截断",
			"中文括号与英文括号混用，标记无法识别",
		},
	},
	{
		Title: "图片与替代文本",
		Lead:  "图片替代文本不只是无障碍要求，也是图片加载失败时的兜底说明。",
		Points: []string{
			"写法：`![替代文本](图片地址)`",
			"替代文本描述图片内容，而不是重复标题",
			"图片过多时考虑压缩成 WebP，减小首屏体积",
		},
		Code: "![站点首页截图](/uploads/2026/12/screenshot.webp)\n\n带说明的写法可以配合 figure 使用。",
		Pitfalls: []string{
			"替代文本留空，图片失效后读者完全不知道内容",
			"直接引用外站图片，对方防盗链后整页破图",
		},
	},
	{
		Title: "表格的组织方式",
		Lead:  "表格适合结构化的对照信息。列数控制在五列以内，超出的部分拆成两张表更易读。",
		Points: []string{
			"第二行是分隔行，用 `---` 控制对齐",
			"冒号在左侧左对齐，两侧都有则居中",
			"单元格里不能直接换行，需要换行时改用列表",
		},
		Code: "| 语法 | 说明 | 常用度 |\n| --- | --- | :---: |\n| `#` | 标题 | 高 |\n| `>` | 引用 | 中 |\n| `---` | 分隔线 | 低 |",
		Pitfalls: []string{
			"列数不一致，部分解析器会整表降级为文本",
			"单元格里写竖线没有转义，表格被切开",
		},
	},
	{
		Title: "分隔线与版面节奏",
		Lead:  "分隔线用来切分主题，不是装饰。长文里适度使用，能让读者有明确的停顿。",
		Points: []string{
			"三个或更多的 `-`、`*`、`_` 都能生成分隔线",
			"前后留空行，避免被误判为标题下划线",
			"主题之间用一次即可，频繁使用反而割裂内容",
		},
		Code: "第一部分内容。\n\n---\n\n第二部分内容。",
		Pitfalls: []string{
			"紧跟在文字下面写 `---`，会被当成二级标题的另一种写法",
			"一屏里出现三条分隔线，版面显得零碎",
		},
	},
	{
		Title: "任务清单",
		Lead:  "任务清单把待办直接写进文档，适合发布清单、验收步骤和项目复盘。",
		Points: []string{
			"`- [ ]` 表示未完成，`- [x]` 表示已完成",
			"多数平台支持点击勾选，但状态不一定回写到源文件",
			"清单项尽量写成可验证的动作",
		},
		Code: "- [x] 确认数据库可连接\n- [x] 跑通迁移\n- [ ] 配置对象存储\n- [ ] 压测首页",
		Pitfalls: []string{
			"方括号里多打空格，复选框不渲染",
			"把长段落塞进清单项，勾选框和文字对不齐",
		},
	},
	{
		Title: "代码高亮与语言标注",
		Lead:  "语言标注决定高亮的规则。写错语言名不会报错，但颜色会变得莫名其妙。",
		Points: []string{
			"常见标注：go、js、ts、python、sql、bash、json",
			"展示目录结构可以用 text 或 sh",
			"同一段代码只保留一种语言，混排会降低可读性",
		},
		Code: "```bash\ngo build ./...\n./gocms\n```",
		Pitfalls: []string{
			"把 JSON 标成 js，注释和字符串颜色错乱",
			"代码块里混入全角空格，复制后无法运行",
		},
	},
	{
		Title: "转义字符与特殊符号",
		Lead:  "正文里出现 `*`、`_`、`#` 这类符号时，需要决定它是语法还是文字。",
		Points: []string{
			"反斜杠转义：`\\*` 输出星号本身",
			"行内代码是最稳的转义方式，适合展示语法符号",
			"HTML 实体在部分渲染器里可用，但可移植性差",
		},
		Code: "这里的 \\* 不会被当成斜体。\n\n也可以写成 `*`，用行内代码包住。",
		Pitfalls: []string{
			"下划线出现在单词中间被当成斜体，链接地址最常踩",
			"转义过度，正文里出现一堆反斜杠",
		},
	},
	{
		Title: "嵌套结构与缩进",
		Lead:  "列表里放代码块、引用里放列表，是长文常见的结构。缩进规则决定了它们能否正确嵌套。",
		Points: []string{
			"列表项内的代码块要缩进四个空格或一个制表符",
			"引用内的列表保持 `>` 前缀即可",
			"嵌套超过三层时，考虑拆成小标题",
		},
		Code: "1. 启动服务\n\n   ```bash\n   go run .\n   ```\n\n2. 打开后台",
		Pitfalls: []string{
			"代码块缩进少一格，被当成普通段落",
			"混用制表符和空格，层级判断不稳定",
		},
	},
	{
		Title: "锚点与目录",
		Lead:  "长文需要目录。多数平台会根据标题自动生成锚点，理解命名规则才能写出稳定的链接。",
		Points: []string{
			"锚点通常由标题转成小写、空格替换为连字符",
			"中文标题的锚点在不同平台规则不同，跨平台引用要谨慎",
			"目录可以手写，也可以依赖平台的自动生成",
		},
		Code: "- [安装](#安装)\n- [配置](#配置)\n- [常见问题](#常见问题)",
		Pitfalls: []string{
			"标题改了但目录没改，锚点全部失效",
			"重复标题导致锚点带序号，手写链接对不上",
		},
	},
	{
		Title: "脚注与补充说明",
		Lead:  "脚注把次要信息放到文末，正文保持干净。适合引用来源、术语解释和版本说明。",
		Points: []string{
			"正文写 `[^1]`，文末定义 `[^1]: 说明`",
			"脚注编号会自动排序，不必手动维护",
			"不是所有平台都支持，发布前确认渲染结果",
		},
		Code: "这个结论有出处[^1]。\n\n[^1]: 出处见官方文档，2026 年版。",
		Pitfalls: []string{
			"脚注定义和引用之间有空行，部分解析器会断开",
			"脚注内容过长，读者需要反复跳转",
		},
	},
	{
		Title: "Front Matter 与元数据",
		Lead:  "许多静态站点生成器用文件头部的元数据描述标题、日期和标签，这部分通常叫 Front Matter。",
		Points: []string{
			"用三条 `---` 包住 YAML 或 TOML",
			"常见字段：title、date、tags、draft",
			"元数据不参与正文渲染，但决定文章的去向",
		},
		Code: "---\ntitle: 一篇文章\ndate: 2026-12-05\ntags: [Go, Markdown]\n---\n\n正文。",
		Pitfalls: []string{
			"日期格式不统一，排序结果和预期不符",
			"缩进用了制表符，YAML 解析失败",
		},
	},
	{
		Title: "Markdown 与 HTML 混排",
		Lead:  "Markdown 允许内嵌 HTML，用来实现 Markdown 表达不了的结构，比如折叠面板和自定义容器。",
		Points: []string{
			"块级 HTML 需要前后空行",
			"行内 HTML 直接写即可，但会破坏纯文本可读性",
			"内嵌 HTML 会被安全策略清洗，脚本类标签通常会被移除",
		},
		Code: "<details>\n<summary>展开查看</summary>\n\n这里是隐藏内容。\n\n</details>",
		Pitfalls: []string{
			"依赖内嵌脚本，发布后被安全策略过滤",
			"HTML 标签没有闭合，后续内容全部被吞进容器",
		},
	},
	{
		Title: "写作节奏与可读性",
		Lead:  "排版解决的是「能不能读」，节奏解决的是「愿不愿意读完」。段落长度、例子密度、小标题间隔都会影响完成率。",
		Points: []string{
			"一段控制在三到五句，手机屏幕上不超过六行",
			"每两三个段落给一个小标题或列表，形成停顿",
			"例子优先于形容词，具体数字优先于「很多」",
		},
		Code: "短段落。\n\n再短一点。\n\n然后给一个列表：\n\n- 一个观点\n- 一个例子\n- 一句结论",
		Pitfalls: []string{
			"整篇没有一个列表或小标题，读者容易迷失",
			"为了凑长度反复重复同一个结论",
		},
	},
	{
		Title: "技术文章的常见结构",
		Lead:  "问题、方案、验证、结论，是技术文章最稳的结构。读者可以只读结论，也可以跟着步骤复现。",
		Points: []string{
			"开头交代背景和失败现象，让读者确认「这说的就是我」",
			"中间给出最小可复现步骤和关键代码",
			"结尾写清适用范围和副作用",
		},
		Code: "## 现象\n\n## 排查\n\n## 原因\n\n## 修复\n\n## 验证",
		Pitfalls: []string{
			"只贴结论不贴验证过程，读者无法判断可信度",
			"省略版本信息，同样的操作在别的版本上不成立",
		},
	},
	{
		Title: "版本差异与兼容性",
		Lead:  "同一段语法在不同解析器里表现可能不同。写教程时标注版本，能省掉一半的追问。",
		Points: []string{
			"记录工具名称与版本号，例如 GORM v1.31",
			"区分「标准语法」和「某平台扩展」",
			"破坏性变更单独用引用块提示",
		},
		Code: "> **兼容性**\n> 表格对齐语法在 CommonMark 中属于扩展，部分老解析器不支持。",
		Pitfalls: []string{
			"把平台特性当成通用语法，迁移后全部失效",
			"升级后没有回归旧文章，历史内容渲染错乱",
		},
	},
	{
		Title: "图片与图床策略",
		Lead:  "图片决定文章的打开速度。原图直传是最常见的性能问题，尤其是在移动网络下。",
		Points: []string{
			"上传前压缩，宽度控制在 1600px 以内",
			"统一转成 WebP，体积通常能降一半以上",
			"图片地址用相对路径或 CDN，避免写死临时域名",
		},
		Code: "![对比图](/uploads/2026/12/compare.webp)",
		Pitfalls: []string{
			"直接粘贴截图原图，单张几 MB",
			"图片放在临时目录，清理后整篇破图",
		},
	},
	{
		Title: "SEO 与摘要",
		Lead:  "搜索引擎和社交平台读取的是元数据与摘要，不是你的正文结构。标题、描述、首图缺一不可。",
		Points: []string{
			"标题控制在 30 字以内，把关键词放前面",
			"描述 80 到 160 字，写清读者能得到什么",
			"分享图比例 1.91:1，避免文字被裁掉",
		},
		Code: "标题：Go CMS 安装指南\n\n描述：从零开始安装 Go CMS，支持 SQLite、MySQL 与 PostgreSQL。",
		Pitfalls: []string{
			"描述直接截断正文，出现半句话",
			"分享图用竖图，社交卡片两侧被裁",
		},
	},
	{
		Title: "校对清单",
		Lead:  "发布前过一遍清单，能挡掉大部分低级错误。清单要短，长了就没人看。",
		Points: []string{
			"检查链接是否可点、图片是否加载",
			"确认代码块能复制、缩进没被破坏",
			"读一遍标题，确认层级没有跳级",
		},
		Code: "- [ ] 链接可点\n- [ ] 图片可加载\n- [ ] 代码可复制\n- [ ] 标题层级正确",
		Pitfalls: []string{
			"只看预览不点链接，外链早已失效",
			"忽略移动端，宽表格在手机上溢出",
		},
	},
	{
		Title: "从草稿到发布的工作流",
		Lead:  "写作不是一次性动作。草稿、修订、发布、回顾，每一步都有对应的工具和状态。",
		Points: []string{
			"草稿阶段只求写出来，不纠结措辞",
			"修订阶段删掉三分之一，再补例子",
			"发布后记录数据，为下一篇提供依据",
		},
		Code: "草稿 → 自读 → 修订 → 预览 → 发布 → 复盘",
		Pitfalls: []string{
			"边写边改，半天写不出一段",
			"发布后不再维护，半年后链接大面积失效",
		},
	},
}

// generateDemoPosts 补齐「Markdown 教程」示例文章到 target 篇。
// 已存在的 slug 会跳过，重复执行是安全的。
func (a *App) generateDemoPosts(target int) (int, error) {
	var admin User
	if err := a.db.Where("role = ?", RoleAdmin).Order("id asc").First(&admin).Error; err != nil {
		return 0, fmt.Errorf("找不到管理员账号: %w", err)
	}

	var cats []Category
	a.db.Order("id asc").Find(&cats)
	if len(cats) == 0 {
		cat := Category{Name: "未分类", Slug: "uncategorized", Description: "默认分类"}
		if err := a.db.Create(&cat).Error; err != nil {
			return 0, err
		}
		cats = []Category{cat}
	}

	tagIDs := ensureTagIDs(a, []string{"Markdown", "写作", "教程"})

	existing := map[string]bool{}
	var slugs []string
	a.db.Model(&Post{}).Where("slug LIKE ?", "md-tutorial-%").Pluck("slug", &slugs)
	for _, s := range slugs {
		existing[s] = true
	}

	created := 0
	base := time.Now().Add(-time.Duration(target) * 6 * time.Hour)
	for i := 1; i <= target; i++ {
		slug := fmt.Sprintf("md-tutorial-%03d", i)
		if existing[slug] {
			continue
		}
		topic := mdTopics[(i-1)%len(mdTopics)]
		part := (i-1)/len(mdTopics) + 1
		title := fmt.Sprintf("Markdown 教程（%d）：%s", i, topic.Title)
		if part > 1 {
			title = fmt.Sprintf("Markdown 教程（%d·进阶 %d）：%s", i, part, topic.Title)
		}

		catID := cats[(i-1)%len(cats)].ID
		published := base.Add(time.Duration(i) * 6 * time.Hour)
		p := Post{
			Title:         title,
			Slug:          slug,
			Type:          TypePost,
			Status:        StatusPublish,
			AuthorID:      admin.ID,
			CategoryID:    &catID,
			Content:       buildTutorialMarkdown(i, target, part, topic),
			Excerpt:       tutorialExcerpt(topic),
			Format:        FormatMarkdown,
			CommentStatus: "open",
			Views:         int64(20 + (i*37)%380),
			PublishedAt:   &published,
		}
		if err := a.db.Create(&p).Error; err != nil {
			return created, fmt.Errorf("创建示例文章 %d 失败: %w", i, err)
		}
		if len(tagIDs) > 0 {
			var tags []Tag
			a.db.Where("id = ?", tagIDs[i%len(tagIDs)]).Find(&tags)
			if len(tags) > 0 {
				a.db.Model(&p).Association("Tags").Append(tags[0])
			}
		}
		created++
	}
	return created, nil
}

func ensureTagIDs(a *App, names []string) []uint {
	ids := make([]uint, 0, len(names))
	for _, name := range names {
		var t Tag
		err := a.db.Where("name = ?", name).First(&t).Error
		if err != nil {
			base := slugBase(name)
			if base == "" {
				base = "tag"
			}
			t = Tag{Name: name, Slug: a.uniqueTermSlug(0, base, false)}
			if err := a.db.Create(&t).Error; err != nil {
				continue
			}
		}
		ids = append(ids, t.ID)
	}
	return ids
}

func tutorialExcerpt(t mdTopic) string {
	s := t.Lead
	if r := []rune(s); len(r) > 110 {
		s = string(r[:110]) + "…"
	}
	return s
}

// buildTutorialMarkdown 生成长文风格的教程正文。
func buildTutorialMarkdown(n, total, part int, t mdTopic) string {
	var b strings.Builder
	b.WriteString(t.Lead)
	b.WriteString("\n\n")
	fmt.Fprintf(&b, "这一篇是系列的第 %d 篇", n)
	if part > 1 {
		fmt.Fprintf(&b, "，也是「%s」这个主题的第 %d 次展开", t.Title, part)
	}
	b.WriteString("。我们会从为什么需要它讲起，再给出最小示例，最后列出容易踩的坑。\n\n")

	if n > 1 || n < total {
		b.WriteString("**系列导航**：")
		if n > 1 {
			fmt.Fprintf(&b, "[上一篇（%d）](/archives/md-tutorial-%03d) · ", n-1, n-1)
		}
		b.WriteString("[返回目录](/community) · ")
		if n < total {
			fmt.Fprintf(&b, "[下一篇（%d）](/archives/md-tutorial-%03d)", n+1, n+1)
		}
		b.WriteString("\n\n")
	}

	b.WriteString("## 为什么值得花时间\n\n")
	b.WriteString("很多排版问题不是「不会写」，而是「不知道解析器怎么理解空白和符号」。把这些规则弄清楚，改起来就快了。\n\n")
	b.WriteString("先说结论：这一节讲的做法能直接解决大多数「从别的编辑器复制过来就乱掉」的情况。\n\n")

	b.WriteString("## 核心要点\n\n")
	for _, p := range t.Points {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	b.WriteString("\n")

	b.WriteString("## 最小示例\n\n")
	b.WriteString("把下面这段直接粘到编辑器里，就能看到效果：\n\n")
	b.WriteString("```markdown\n")
	b.WriteString(t.Code)
	b.WriteString("\n```\n\n")

	b.WriteString("## 渲染之后\n\n")
	fmt.Fprintf(&b, "上面这段示例主要覆盖了「%s」的基本用法。", t.Title)
	b.WriteString("实际写作时不必一次记全，先保证结构清楚，再逐步补细节。\n\n")
	b.WriteString("如果内容较长，建议按下面的顺序组织：\n\n")
	b.WriteString("1. 先交代背景，让读者判断是否相关\n")
	b.WriteString("2. 给出可直接复现的示例\n")
	b.WriteString("3. 解释示例里的关键点\n")
	b.WriteString("4. 列出边界情况与常见错误\n")
	b.WriteString("5. 用一句话收尾\n\n")

	b.WriteString("## 常见坑\n\n")
	for _, p := range t.Pitfalls {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	b.WriteString("\n")
	b.WriteString("> **提示**\n> 发布前在手机宽度下看一遍，很多排版问题只在窄屏暴露。\n\n")

	b.WriteString("## 练习\n\n")
	fmt.Fprintf(&b, "找一篇你写过的旧文章，用今天讲的「%s」重新排版一次。", t.Title)
	b.WriteString("改完对比前后截图，通常能立刻看出差别。\n\n")

	b.WriteString("## 常见问题\n\n")
	fmt.Fprintf(&b, "**问：%s 一定要按固定顺序写吗？**\n\n", t.Title)
	b.WriteString("答：不必。先保证信息完整，再调整顺序；结构是为了让读者少走回头路，不是硬性规定。\n\n")
	b.WriteString("**问：写完之后怎么检查效果？**\n\n")
	b.WriteString("答：在手机宽度下读一遍，重点看列表、代码块和图片是否溢出；条件允许的话，用两套不同的渲染器对比一次。\n\n")
	b.WriteString("**问：有没有必要背语法？**\n\n")
	b.WriteString("答：高频的十几个写法用熟就够了，剩下的查文档即可。把时间花在内容组织上更划算。\n\n")

	b.WriteString("## 小结\n\n")
	fmt.Fprintf(&b, "- %s 的关键在于保持结构一致，而不是堆砌语法\n", t.Title)
	b.WriteString("- 示例要能直接复制运行，读者才愿意跟着做\n")
	b.WriteString("- 排版规则服务于阅读，别为了好看牺牲可读性\n")
	return b.String()
}
