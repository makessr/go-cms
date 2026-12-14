package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// langCookie 保存后台界面语言。
const langCookie = "cms_lang"

// language 是可选语言。
type language struct {
	Code  string
	Label string
}

// languages 列出后台支持的语言，第一个是默认语言。
var languages = []language{
	{Code: "zh", Label: "中文"},
	{Code: "en", Label: "English"},
}

// adminStrings 是后台界面的文案表；缺失的键回落到中文，再回落到键名。
var adminStrings = map[string]map[string]string{
	"en": {
		"groupContent":      "Content",
		"groupCommunity":    "Community",
		"groupShop":         "Shop",
		"groupAppearance":   "Site management",
		"groupStructure":    "Structure",
		"groupUsers":        "Users",
		"groupSettings":     "Settings",
		"groupSystem":       "System",
		"navDashboard":      "Dashboard",
		"navPosts":          "Posts",
		"navPages":          "Pages",
		"navMedia":          "Media",
		"navComments":       "Comments",
		"navAnnouncements":  "Announcements",
		"navQuestions":      "Questions",
		"navModeration":     "Moderation",
		"navForumTags":      "Forum tags",
		"navWords":          "Banned words",
		"navMenus":          "Menus",
		"navThemes":         "Themes",
		"navCategories":     "Categories",
		"navTags":           "Tags",
		"navUsers":          "Users",
		"navSettings":       "Settings",
		"navBackup":         "Backup",
		"navMetrics":        "Metrics",
		"navProfile":        "Profile",
		"navShop":           "Shop",
		"navProducts":       "Products",
		"navOrders":         "Orders",
		"navCoupons":        "Coupons",
		"navShippingZones":  "Shipping zones",
		"navHits":           "Hits",
		"navReports":        "Reports",
		"navNotifications":  "Notifications",
		"viewSite":          "View site",
		"logout":            "Sign out",
		"frontend":          "Frontend",
		"loginTitle":        "Sign in",
		"loginUser":         "Username or email",
		"loginPassword":     "Password",
		"loginRemember":     "Keep me signed in",
		"loginSubmit":       "Sign in",
		"loginHint":         "The admin console is for staff only.",
		"loginTwofaTitle":   "Two-factor verification",
		"loginTwofaStep":    "Step 2 of 2 · password verified",
		"loginTwofaHint":    "Enter the 6-digit code from your authenticator app, or one of your recovery codes.",
		"loginTwofaCode":    "Verification or recovery code",
		"loginTwofaSubmit":  "Verify and sign in",
		"loginTwofaBack":    "Back to sign in",
		"loginRecoveryHint": "Lost your authenticator? Email a sign-in code to your verified backup address.",
		"loginRecoverySend": "Email a code to my backup address",
		"loginRecoverySent": "Code sent. Enter it in the field above.",
		"navLoginLogs":      "Login logs",
		"newPost":           "New post",
		"newPage":           "New page",
	},
	"zh": {
		"groupContent":      "内容管理",
		"groupCommunity":    "社区运营",
		"groupShop":         "商城订单",
		"groupAppearance":   "站点管理",
		"groupStructure":    "结构",
		"groupUsers":        "用户与安全",
		"groupSettings":     "设置",
		"groupSystem":       "系统维护",
		"navDashboard":      "仪表盘",
		"navPosts":          "文章",
		"navPages":          "页面",
		"navMedia":          "媒体库",
		"navComments":       "评论",
		"navAnnouncements":  "公告",
		"navQuestions":      "问题",
		"navModeration":     "内容审核",
		"navForumTags":      "社区标签",
		"navWords":          "敏感词",
		"navMenus":          "菜单",
		"navThemes":         "主题",
		"navCategories":     "分类",
		"navTags":           "标签",
		"navUsers":          "用户",
		"navSettings":       "设置",
		"navBackup":         "备份",
		"navMetrics":        "运行指标",
		"navProfile":        "个人资料",
		"navShop":           "商城",
		"navProducts":       "商品",
		"navOrders":         "订单",
		"navCoupons":        "优惠券",
		"navShippingZones":  "运费模板",
		"navHits":           "命中记录",
		"navReports":        "举报",
		"navNotifications":  "通知",
		"viewSite":          "查看站点",
		"logout":            "退出登录",
		"frontend":          "前台",
		"loginTitle":        "登录",
		"loginUser":         "用户名或邮箱",
		"loginPassword":     "密码",
		"loginRemember":     "记住我",
		"loginSubmit":       "登录",
		"loginHint":         "管理后台仅对站点工作人员开放。",
		"loginTwofaTitle":   "两步验证",
		"loginTwofaStep":    "第 2 步 / 共 2 步 · 密码已验证",
		"loginTwofaHint":    "请输入验证器 App 里的 6 位验证码，或任意一个恢复码。",
		"loginTwofaCode":    "验证码或恢复码",
		"loginTwofaSubmit":  "验证并登录",
		"loginTwofaBack":    "返回重新登录",
		"loginRecoveryHint": "验证器丢失？可以向已验证的备用邮箱发送登录验证码。",
		"loginRecoverySend": "发送验证码到备用邮箱",
		"loginRecoverySent": "验证码已发送，请查收后在下方输入。",
		"navLoginLogs":      "登录审计",
		"newPost":           "写文章",
		"newPage":           "新建页面",
	},
}

// tr 返回指定语言的文案。
func tr(lang, key string) string {
	if table, ok := adminStrings[lang]; ok {
		if v, ok := table[key]; ok && v != "" {
			return v
		}
	}
	if v, ok := adminStrings["zh"][key]; ok && v != "" {
		return v
	}
	return key
}

// uiDict 返回某语言的全部文案，供模板通过 .t.key 读取。
func uiDict(lang string) map[string]string {
	dict := make(map[string]string, len(adminStrings["en"]))
	for key := range adminStrings["en"] {
		dict[key] = tr(lang, key)
	}
	return dict
}

// langOf 读取当前请求的语言，默认中文。
func langOf(c *gin.Context) string {
	raw, err := c.Cookie(langCookie)
	if err != nil {
		return "zh"
	}
	for _, l := range languages {
		if strings.EqualFold(raw, l.Code) {
			return l.Code
		}
	}
	return "zh"
}

// adminLang 切换后台界面语言并回到来源页。
func (a *App) adminLang(c *gin.Context) {
	lang := strings.TrimSpace(c.PostForm("lang"))
	if lang != "en" {
		lang = "zh"
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     langCookie,
		Value:    lang,
		Path:     "/",
		MaxAge:   365 * 24 * 60 * 60,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	back := backURL(c, "/admin")
	c.Redirect(http.StatusFound, back)
}
