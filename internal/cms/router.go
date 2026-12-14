package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// buildRouter 注册前台、后台全部路由。
func (a *App) buildRouter() *gin.Engine {
	r := gin.New()
	// 可信代理必须在任何依赖 ClientIP 的中间件之前配置，否则限流键可被伪造头绕过。
	a.configureTrustedProxies(r)
	// 访问日志不记录查询串，避免退订令牌等敏感参数落盘。
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipQueryString: true}))
	// 观测中间件必须在 Recovery 之外，才能在 panic 被转成 500 后记录真实状态。
	r.Use(a.observabilityMiddleware())
	r.Use(gin.Recovery())
	// 文本响应按需 gzip；SSE、上传文件与静态资源由中间件自行跳过。
	r.Use(gzipMiddleware())
	// 顺序很重要：先取提示消息，再校验 CSRF，最后加载登录态。
	r.Use(a.flashMiddleware(), a.csrfMiddleware(), a.sessionMiddleware(), a.cacheBustMiddleware())
	r.MaxMultipartMemory = 32 << 20
	// 尚未安装时，除静态资源与安装页外的请求都导向安装向导。
	r.Use(a.installGateMiddleware())

	// 静态资源与附件：带 ETag，带版本号的地址可以长期缓存。
	r.GET("/static/*filepath", a.serveStatic)
	r.HEAD("/static/*filepath", a.serveStatic)
	r.GET("/uploads/*filepath", a.serveUploads)
	r.HEAD("/uploads/*filepath", a.serveUploads)

	// 安装向导：安装完成后这两个路由会自行重定向到后台。
	r.GET("/install", a.installPage)
	r.POST("/install/test", a.installTest)
	r.POST("/install", a.installSubmit)

	// 主题自带的额外样式（themes/<name>/static/theme.css），切主题即生效。
	r.GET("/theme.css", a.serveThemeCSS)
	r.HEAD("/theme.css", a.serveThemeCSS)

	// 前台
	r.GET("/", a.publicHome)
	r.GET("/archives/:slug", a.publicPost) // 兼容旧链接
	if prefix := PostPrefix(); prefix != "archives" {
		r.GET("/"+prefix+"/:slug", a.publicPost)
	}
	r.GET("/page/:slug", a.publicPageLegacy) // 兼容旧链接，跳转到 /:slug
	r.GET("/category/:slug", a.publicCategory)
	r.GET("/tag/:slug", a.publicTag)
	r.GET("/tags", a.publicTags)
	r.GET("/search", a.publicSearch)
	r.POST("/comments", a.publicComment)
	r.POST("/lang", a.frontLang)
	r.GET("/feed.xml", a.publicFeed)

	// 社区
	r.GET("/community", a.communityHome)
	r.GET("/community/guide", a.communityGuide)
	r.GET("/community/ask", a.communityAskGet)
	r.POST("/community/ask", a.communityAskPost)
	r.GET("/community/q/:id", a.communityQuestion)
	r.POST("/community/q/:id/answer", a.communityAnswerPost)
	r.POST("/community/q/:id/accept/:aid", a.communityAccept)
	r.POST("/community/comment", a.communityCommentPost)
	r.GET("/community/tags", a.communityTags)
	r.GET("/community/tag/:slug", a.communityTagPage)
	r.GET("/community/users", a.communityUserRank)
	r.GET("/community/mine", a.communityMine)
	r.POST("/community/appeal", a.communityAppealPost)
	r.GET("/u/:name", a.publicUserProfile)
	r.POST("/community/q/:id/follow", a.communityToggleFollow)
	r.POST("/community/report", a.communityReport)
	r.GET("/notifications", a.communityNotifications)
	r.POST("/notifications/read", a.communityNotificationsRead)
	r.GET("/settings/notifications", a.notificationSettings)
	r.POST("/settings/notifications", a.notificationSettingsSave)
	r.GET("/messages", a.communityMessages)
	r.GET("/messages/:id", a.communityMessageThread)
	r.POST("/messages/send", a.communityMessageSend)
	r.GET("/messages/blocked", a.communityBlocked)
	r.POST("/messages/block/:id", a.communityMessageBlock)
	r.POST("/messages/unblock/:id", a.communityMessageUnblock)

	// 前台账号
	r.GET("/login", a.frontLoginPage)
	r.POST("/login", a.frontLoginPost)
	r.POST("/login/email-code", a.frontLoginEmailCode)
	r.GET("/register", a.registerPage)
	r.POST("/register", a.registerPost)
	r.POST("/logout", a.frontLogout)

	// 前台安全设置：备用邮箱、两步验证与登录记录，与后台个人资料共用同一套动作。
	r.GET("/settings/security", a.frontSecurityPage)
	r.POST("/settings/security/recovery-email/send", a.frontRecoveryEmailSend)
	r.POST("/settings/security/recovery-email/verify", a.frontRecoveryEmailVerify)
	r.POST("/settings/security/recovery-email/remove", a.frontRecoveryEmailRemove)
	r.POST("/settings/security/2fa/setup", a.front2FASetup)
	r.POST("/settings/security/2fa/enable", a.front2FAEnable)
	r.POST("/settings/security/2fa/disable", a.front2FADisable)
	r.POST("/settings/security/2fa/recovery", a.front2FARecoveryGenerate)

	// 前台资料设置：注册会员上传或移除头像。
	r.GET("/settings/profile", a.frontProfileSettingsPage)
	r.POST("/settings/profile/avatar", a.frontProfileAvatarSave)

	// 邮件退订：链接里带签名令牌，不需要登录。
	r.GET("/unsubscribe", a.unsubscribePage)
	r.POST("/unsubscribe", a.unsubscribeSubmit)

	// 商城：商品浏览 + 下单，可选在线支付（易支付 / 虎皮椒），订单在后台处理。
	r.GET("/shop", a.shopList)
	r.GET("/shop/:slug", a.shopProduct)
	r.POST("/shop/:slug/order", a.shopOrderCreate)
	// 购物车：顶层路径，避免和 /shop/:slug 冲突。登录用户按 user_id，
	// 访客按 cms_cart Cookie 里的令牌，登录后自动合并。
	r.GET("/cart", a.cartView)
	r.POST("/cart/add", a.cartAdd)
	r.POST("/cart/update", a.cartUpdate)
	r.POST("/cart/remove", a.cartRemove)
	r.POST("/cart/checkout", a.cartCheckout)
	r.GET("/orders", a.myOrders)
	r.GET("/orders/:no", a.orderDetail)
	r.POST("/orders/:no/cancel", a.orderCancel)
	r.POST("/orders/:no/refund-request", a.orderRefundRequest)

	// 在线支付：发起支付、异步通知、同步回跳与二维码轮询。
	r.GET("/pay/order/:no", a.payStart)
	r.GET("/pay/order/:no/status", a.payStatus)
	r.GET("/pay/notify/:provider", a.payNotify)
	r.POST("/pay/notify/:provider", a.payNotify)
	r.GET("/pay/return/:provider", a.payReturn)

	// 运维探针：给 systemd / 容器 / 负载均衡用。
	r.GET("/healthz", a.healthz)

	// GEO / SEO
	r.GET("/llms.txt", a.llmsTXT)
	r.GET("/robots.txt", a.robotsTXT)
	r.GET("/sitemap.xml", a.sitemapXML)

	admin := r.Group("/admin")
	{
		admin.POST("/lang", a.adminLang)
		admin.GET("/login", a.loginPage)
		admin.POST("/login", a.loginPost)
		admin.POST("/login/email-code", a.adminLoginEmailCode)
		admin.POST("/logout", a.logout)

		auth := admin.Group("")
		auth.Use(a.RequireAuth(), a.RequireStaff())
		{
			auth.GET("", a.adminDashboard)
			auth.GET("/", a.adminDashboard)

			// 顶栏全局搜索：跨文章/页面/订单/商品/用户/媒体/评论。
			auth.GET("/search", a.RequireRole(RoleAdmin), a.adminGlobalSearch)

			auth.GET("/posts", a.adminPostsList)
			auth.GET("/posts/new", a.adminPostNew)
			auth.GET("/posts/edit/:id", a.adminPostEdit)
			auth.POST("/posts/save", a.adminPostSave)
			auth.POST("/posts/bulk", a.adminPostsBulk)
			auth.POST("/posts/autosave", a.adminPostAutosave)
			auth.GET("/posts/revisions/:id", a.adminPostRevisions)
			auth.POST("/posts/restore/:id", a.adminPostRestore)
			auth.POST("/posts/action/:id", a.adminPostAction)
			auth.POST("/posts/quickdraft", a.adminQuickDraft)

			auth.GET("/media", a.adminMediaList)
			auth.GET("/media/json", a.adminMediaAPI)
			auth.POST("/media/upload", a.adminMediaUpload)
			auth.POST("/media/delete/:id", a.adminMediaDelete)
			auth.POST("/media/batch-delete", a.adminMediaBatchDelete)
			auth.POST("/media/replace/:id", a.adminMediaReplace)
			auth.POST("/media/edit/:id", a.adminMediaEdit)
			auth.POST("/media/migrate", a.adminMediaMigrate)
			auth.POST("/upload", a.adminUploadAPI)

			auth.GET("/comments", a.adminCommentsList)
			auth.POST("/comments/action/:id", a.adminCommentAction)

			auth.GET("/announcements", a.adminAnnouncements)
			auth.GET("/announcements/new", a.adminAnnouncementNew)
			auth.GET("/announcements/:id/edit", a.adminAnnouncementEdit)
			auth.POST("/announcements/save", a.adminAnnouncementSave)
			auth.POST("/announcements/delete/:id", a.adminAnnouncementDelete)

			auth.GET("/categories", a.adminCategories)
			auth.GET("/tags", a.adminTags)
			auth.POST("/terms/save", a.adminTermSave)
			auth.POST("/terms/delete/:id", a.adminTermDelete)

			auth.GET("/menus", a.adminMenus)
			auth.POST("/menus/save", a.adminMenuSave)
			auth.POST("/menus/delete/:id", a.adminMenuDelete)
			auth.POST("/menus/move/:id", a.adminMenuMove)
			auth.POST("/menus/reorder", a.adminMenuReorder)

			auth.GET("/themes", a.RequireRole(RoleAdmin), a.adminThemes)
			auth.POST("/themes", a.RequireRole(RoleAdmin), a.adminThemeActivate)
			auth.POST("/themes/appearance", a.RequireRole(RoleAdmin), a.adminThemeAppearance)
			// 社区管理
			auth.GET("/forum/questions", a.adminForumQuestions)
			auth.GET("/forum/questions/:id", a.adminForumQuestion)
			auth.POST("/forum/questions/:id", a.adminQuestionAction)
			auth.POST("/forum/answers/:id", a.adminAnswerAction)
			auth.POST("/forum/comments/:id", a.adminForumCommentAction)
			auth.GET("/forum/tags", a.adminForumTags)
			auth.POST("/forum/tags/save", a.adminForumTagSave)
			auth.POST("/forum/tags/delete/:id", a.adminForumTagDelete)
			auth.GET("/forum/reports", a.adminForumReports)
			auth.GET("/forum/reports/export.csv", a.RequireRole(RoleAdmin), a.adminForumReportsExport)
			auth.POST("/forum/reports/:id", a.adminReportAction)
			auth.GET("/forum/moderation", a.RequireRole(RoleEditor), a.adminModeration)
			auth.POST("/forum/moderation/:kind/:id", a.RequireRole(RoleEditor), a.adminModerationAction)
			auth.POST("/forum/appeals/:id", a.RequireRole(RoleEditor), a.adminAppealAction)
			auth.GET("/forum/hits", a.adminForumHits)
			auth.GET("/forum/hits/export.csv", a.adminForumHitsExport)
			auth.POST("/forum/hits/delete/:id", a.adminForumHitDelete)
			auth.POST("/forum/hits/clear", a.adminForumHitsClear)
			auth.GET("/forum/words", a.adminForumWords)
			auth.POST("/forum/words", a.adminForumWordsPolicy)
			auth.POST("/forum/words/save", a.adminForumWordSave)
			auth.POST("/forum/words/delete/:id", a.adminForumWordDelete)

			auth.GET("/users", a.RequireRole(RoleAdmin), a.adminUsers)
			auth.GET("/users/new", a.RequireRole(RoleAdmin), a.adminUserNew)
			auth.GET("/users/edit/:id", a.RequireRole(RoleAdmin), a.adminUserEdit)
			auth.POST("/users/save", a.RequireRole(RoleAdmin), a.adminUserSave)
			auth.POST("/users/delete/:id", a.RequireRole(RoleAdmin), a.adminUserDelete)
			auth.GET("/login-logs", a.RequireRole(RoleAdmin), a.adminLoginLogs)

			auth.GET("/settings", a.RequireRole(RoleAdmin), a.adminSettingsGet)
			auth.POST("/settings", a.RequireRole(RoleAdmin), a.adminSettingsSave)
			auth.POST("/settings/reindex-search", a.RequireRole(RoleAdmin), a.adminSettingsReindexSearch)
			auth.POST("/settings/storage-test", a.RequireRole(RoleAdmin), a.adminStorageTest)
			auth.POST("/settings/mail-test", a.RequireRole(RoleAdmin), a.adminSettingsMailTest)
			auth.POST("/settings/mail-preview", a.RequireRole(RoleAdmin), a.adminMailTemplatePreview)
			auth.POST("/settings/mail-test-tpl", a.RequireRole(RoleAdmin), a.adminMailTemplateTestSend)
			auth.GET("/mail-logs", a.RequireRole(RoleAdmin), a.adminMailLogs)
			auth.GET("/metrics", a.RequireRole(RoleAdmin), a.adminMetrics)

			auth.GET("/backup", a.RequireRole(RoleAdmin), a.adminBackup)
			auth.GET("/backup/download", a.RequireRole(RoleAdmin), a.adminBackupDownload)
			auth.POST("/backup/restore", a.RequireRole(RoleAdmin), a.adminBackupRestore)
			auth.POST("/backup/run", a.RequireRole(RoleAdmin), a.adminBackupRun)
			auth.POST("/backup/verify", a.RequireRole(RoleAdmin), a.adminBackupVerify)
			auth.GET("/backup/archive", a.RequireRole(RoleAdmin), a.adminBackupArchive)

			auth.GET("/profile", a.adminProfileGet)
			auth.POST("/profile", a.adminProfileSave)
			auth.POST("/profile/password", a.adminPasswordSave)
			auth.POST("/profile/recovery-email/send", a.adminProfileRecoveryEmailSend)
			auth.POST("/profile/recovery-email/verify", a.adminProfileRecoveryEmailVerify)
			auth.POST("/profile/recovery-email/remove", a.adminProfileRecoveryEmailRemove)
			auth.POST("/profile/2fa/setup", a.adminProfile2FASetup)
			auth.POST("/profile/2fa/enable", a.adminProfile2FAEnable)
			auth.POST("/profile/2fa/disable", a.adminProfile2FADisable)
			auth.POST("/profile/2fa/recovery", a.adminProfileRecoveryGenerate)

			// 商城管理：商品、优惠券、订单、报表都会经手价格、收入与收货信息，
			// 只对管理员开放；作者/编辑仅保留内容相关权限。
			shopAdmin := auth.Group("", a.RequireRole(RoleAdmin))
			{
				shopAdmin.GET("/shop", a.adminProducts)
				shopAdmin.GET("/shop/new", a.adminProductNew)
				shopAdmin.GET("/shop/edit/:id", a.adminProductEdit)
				shopAdmin.POST("/shop/save", a.adminProductSave)
				shopAdmin.POST("/shop/delete/:id", a.adminProductDelete)
				shopAdmin.GET("/coupons", a.adminCoupons)
				shopAdmin.GET("/coupons/new", a.adminCouponNew)
				shopAdmin.GET("/coupons/edit/:id", a.adminCouponEdit)
				shopAdmin.POST("/coupons/save", a.adminCouponSave)
				shopAdmin.POST("/coupons/delete/:id", a.adminCouponDelete)
				shopAdmin.GET("/shipping-zones", a.adminShippingZones)
				shopAdmin.GET("/shipping-zones/new", a.adminShippingZoneNew)
				shopAdmin.GET("/shipping-zones/edit/:id", a.adminShippingZoneEdit)
				shopAdmin.POST("/shipping-zones/save", a.adminShippingZoneSave)
				shopAdmin.POST("/shipping-zones/delete/:id", a.adminShippingZoneDelete)
				shopAdmin.POST("/shipping-zones/toggle/:id", a.adminShippingZoneToggle)
				shopAdmin.GET("/orders", a.adminOrders)
				shopAdmin.GET("/orders/export", a.adminOrdersExport)
				shopAdmin.GET("/reports", a.adminReports)
				shopAdmin.GET("/orders/:id", a.adminOrderDetail)
				shopAdmin.GET("/orders/:id/invoice", a.adminOrderInvoice)
				shopAdmin.POST("/orders/:id/status", a.adminOrderStatus)
				shopAdmin.POST("/orders/:id/shipping", a.adminOrderShipping)
			}
		}
	}

	// 固定链接前缀可以在运行时修改，用 NoRoute 兜底匹配当前前缀。
	// 独立页面挂在根路径（/about），同样靠这里兜底，避免与静态路由冲突。
	r.NoRoute(func(c *gin.Context) {
		if c.Request.Method == http.MethodGet {
			trimmed := strings.Trim(c.Request.URL.Path, "/")
			parts := strings.Split(trimmed, "/")
			if len(parts) == 1 && parts[0] != "" && a.renderPageBySlug(c, parts[0]) {
				return
			}
			if len(parts) == 2 && parts[0] == PostPrefix() && parts[1] != "" {
				c.Params = gin.Params{{Key: "slug", Value: parts[1]}}
				a.publicPost(c)
				return
			}
		}
		a.publicNotFound(c)
	})
	return r
}

// cacheBustMiddleware 在成功的写请求后让前台缓存整体失效。
// 校验失败、权限不足、404 这类写请求并没有改数据，不再无谓地清空全站缓存。
func (a *App) cacheBustMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return
		}
		if c.Writer.Status() < http.StatusBadRequest {
			a.cache.Bump()
		}
	}
}
