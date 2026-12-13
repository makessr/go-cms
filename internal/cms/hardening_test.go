package cms

// 安全加固回归测试：覆盖支付金额强制校验、上传图片像素上限、
// 安装令牌与安装向导访问控制、登录限流键（RemoteAddr 而非可伪造的
// ClientIP）、可信代理收紧，以及备份加密的 PBKDF2 新格式与旧格式兼容。

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 支付回调金额为空时必须报错：空金额等于无法核对，不能跳过校验。
func TestHardeningPayRequiresAmount(t *testing.T) {
	a := newTestApp(t)

	product := Product{Title: "加固测试商品", Slug: "hardening-item-" + randomHex(4), Price: 2500, Stock: 3, Status: ProductPublish}
	if err := a.db.Create(&product).Error; err != nil {
		t.Fatalf("建商品失败: %v", err)
	}
	user := User{Username: "hbuyer-" + randomHex(4), DisplayName: "买家", Email: randomHex(4) + "@example.com", Role: RoleMember}
	if err := a.db.Create(&user).Error; err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	order := Order{
		OrderNo: "HD" + randomHex(10), ProductID: product.ID, UserID: user.ID,
		Title: product.Title, UnitPrice: 2500, Quantity: 1, Total: 2500,
		Contact: "买家", Phone: "13800000000", Status: OrderPending,
	}
	if err := a.db.Create(&order).Error; err != nil {
		t.Fatalf("建订单失败: %v", err)
	}

	if _, err := a.completePay("", order.OrderNo, "T-HD-1", "", ""); err == nil {
		t.Fatal("金额为空时 completePay 必须报错，不能跳过金额校验")
	}
	var after Order
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPending {
		t.Fatalf("金额为空的回调不应改变订单状态，得到 %q", after.Status)
	}

	changed, err := a.completePay("", order.OrderNo, "T-HD-2", "", "25.00")
	if err != nil {
		t.Fatalf("金额正确时回调应当成功: %v", err)
	}
	if !changed {
		t.Fatal("金额正确时首次回调应当改状态")
	}
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPaid {
		t.Fatalf("status = %q, want paid", after.Status)
	}
}

// 解码前用 DecodeConfig 拦掉超像素图片，防「图炸弹」撑爆内存。
func TestHardeningImagePixelLimit(t *testing.T) {
	// 8001 × 5000 = 40,005,000 像素，刚好超过 4000 万上限。
	big := pngHeaderOnly(t, 8001, 5000)
	if checkImagePixels(big) {
		t.Fatal("超过 4000 万像素的图片应被拒绝")
	}
	if out, _, _, ok := convertImageToWebP(big, ".png"); ok || out != nil {
		t.Fatal("超过像素上限的图片不应被解码成 WebP")
	}

	small := encodeTestPNG(t, 64, 48)
	if !checkImagePixels(small) {
		t.Fatal("正常尺寸图片应通过像素检查")
	}
	out, w, h, ok := convertImageToWebP(small, ".png")
	if !ok || len(out) == 0 || w != 64 || h != 48 {
		t.Fatalf("正常图片应能转 WebP，得到 ok=%v w=%d h=%d len=%d", ok, w, h, len(out))
	}
}

// 安装令牌：生成一次、落库、只读校验；本机放行，远程必须带正确令牌。
func TestHardeningInstallToken(t *testing.T) {
	a := newTestApp(t)
	a.setInstalled(false)
	// 模板路径是相对仓库根目录写的，测试进程 cwd 是包目录，渲染前先切回去。
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}

	token := a.installToken()
	if len(token) != 32 {
		t.Fatalf("安装令牌应为 32 位十六进制，得到 %q", token)
	}
	if got := a.setting(installTokenKey, ""); got != token {
		t.Fatalf("安装令牌应写入 settings，得到 %q", got)
	}
	if again := a.installToken(); again != token {
		t.Fatalf("安装令牌应保持稳定，得到 %q 与 %q", token, again)
	}

	remoteAllowed := func(method, target string, form url.Values) bool {
		req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		// 默认 httptest 的 RemoteAddr 是 192.0.2.1:1234（非回环）。
		req.RemoteAddr = "203.0.113.9:5555"
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		return a.installRequestAllowed(c)
	}
	if remoteAllowed(http.MethodGet, "/install", url.Values{}) {
		t.Fatal("远程请求不带令牌时不应放行安装向导")
	}
	if remoteAllowed(http.MethodGet, "/install?token=wrong", url.Values{}) {
		t.Fatal("远程请求令牌错误时不应放行安装向导")
	}
	if !remoteAllowed(http.MethodGet, "/install?token="+token, url.Values{}) {
		t.Fatal("远程请求带正确 query 令牌时应放行")
	}
	if !remoteAllowed(http.MethodPost, "/install", url.Values{"token": {token}}) {
		t.Fatal("远程请求带正确表单令牌时应放行")
	}

	// 本机（IPv4 / IPv6 回环）不需要令牌。
	for _, addr := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		req := httptest.NewRequest(http.MethodGet, "/install", nil)
		req.RemoteAddr = addr
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		if !a.installRequestAllowed(c) {
			t.Fatalf("本机 %s 访问安装向导应放行", addr)
		}
	}

	// 处理器层面：远程无令牌 403；带令牌 200；已安装后 404。
	engine := gin.New()
	engine.GET("/install", a.installPage)
	doGet := func(target, remote string) int {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w.Code
	}
	if code := doGet("/install", "203.0.113.9:5555"); code != http.StatusForbidden {
		t.Fatalf("远程无令牌访问安装页 = %d, want 403", code)
	}
	if code := doGet("/install?token="+token, "203.0.113.9:5555"); code != http.StatusOK {
		t.Fatalf("远程带令牌访问安装页 = %d, want 200", code)
	}
	a.setInstalled(true)
	if code := doGet("/install?token="+token, "127.0.0.1:5555"); code != http.StatusNotFound {
		t.Fatalf("已安装后安装页 = %d, want 404", code)
	}
	a.setInstalled(false)
}

// 登录限流键必须基于可信的客户端 IP：公网直连伪造 X-Forwarded-For 不能绕过，
// 反向代理后面则按真实客户端分别计数（所有管理员不会共用一个桶）。
func TestHardeningLoginLimiterKey(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}

	// remoteHost 仍被安装向导等逻辑使用，覆盖它的剥端口逻辑。
	cases := []struct{ addr, want string }{
		{"203.0.113.5:12345", "203.0.113.5"},
		{"[2001:db8::1]:8080", "2001:db8::1"},
		{"203.0.113.5", "203.0.113.5"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.addr
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		if got := remoteHost(c); got != tc.want {
			t.Fatalf("remoteHost(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}

	a.limiter = newLoginLimiter(2, time.Minute)
	engine := gin.New()
	// 模拟 buildRouter：可信代理收紧到回环，ClientIP 只采信可信代理转发的头。
	a.configureTrustedProxies(engine)
	engine.POST("/admin/login", a.loginPost)
	usernames := []string{"hz-login-1", "hz-login-2", "hz-login-3"}
	t.Cleanup(func() {
		for _, u := range usernames {
			loginAccountLimiter.reset(accountLimitKey(u))
		}
		a.limiter.reset("203.0.113.77")
		a.limiter.reset("198.51.100.1")
		a.limiter.reset("198.51.100.2")
	})
	attempt := func(username, remoteAddr, xff string) int {
		form := url.Values{"username": {username}, "password": {"wrong-password"}}
		req := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", xff)
		req.RemoteAddr = remoteAddr
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w.Code
	}

	// 1) 公网直连：伪造的 X-Forwarded-For 不被采信，换头也不能绕过 IP 限流。
	if code := attempt("hz-login-1", "203.0.113.77:4444", "198.51.100.1"); code != http.StatusUnauthorized {
		t.Fatalf("第 1 次错误密码 = %d, want 401", code)
	}
	if code := attempt("hz-login-1", "203.0.113.77:4444", "198.51.100.2"); code != http.StatusUnauthorized {
		t.Fatalf("第 2 次错误密码 = %d, want 401", code)
	}
	if code := attempt("hz-login-1", "203.0.113.77:4444", "198.51.100.3"); code != http.StatusTooManyRequests {
		t.Fatalf("换 X-Forwarded-For 后第 3 次 = %d, want 429（伪造头不应改变限流键）", code)
	}

	// 2) 反向代理（127.0.0.1 可信）：按 X-Forwarded-For 里的真实客户端分别计数。
	a.limiter = newLoginLimiter(2, time.Minute)
	for i := 0; i < 2; i++ {
		if code := attempt("hz-login-2", "127.0.0.1:5000", "198.51.100.1"); code != http.StatusUnauthorized {
			t.Fatalf("反代后客户端 A 第 %d 次 = %d, want 401", i+1, code)
		}
	}
	if code := attempt("hz-login-3", "127.0.0.1:5000", "198.51.100.2"); code != http.StatusUnauthorized {
		t.Fatalf("反代后不同客户端 = %d, want 401（应各自计数，而不是共用代理 IP）", code)
	}
}

// 可信代理默认收紧到回环：公网直连伪造 X-Forwarded-For 不影响 ClientIP。
func TestHardeningTrustedProxies(t *testing.T) {
	clientIP := func(r *gin.Engine) string {
		r.GET("/ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
		req := httptest.NewRequest(http.MethodGet, "/ip", nil)
		req.RemoteAddr = "203.0.113.5:3456"
		req.Header.Set("X-Forwarded-For", "1.2.3.4")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	// 默认配置（无库）：只信任 127.0.0.1/::1，公网请求的伪造头被忽略。
	r := gin.New()
	(&App{}).configureTrustedProxies(r)
	if got := clientIP(r); got != "203.0.113.5" {
		t.Fatalf("默认可信代理下 ClientIP = %q, want 203.0.113.5（忽略伪造头）", got)
	}

	// settings 配置了可信代理 10.9.9.9：来自它的 X-Forwarded-For 才被采信。
	a := newTestApp(t)
	if err := a.saveSettings(map[string]string{"trusted_proxies": "10.9.9.9"}); err != nil {
		t.Fatalf("写 trusted_proxies 失败: %v", err)
	}
	r2 := gin.New()
	a.configureTrustedProxies(r2)
	r2.GET("/ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "10.9.9.9:1111"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	w := httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if got := w.Body.String(); got != "198.51.100.7" {
		t.Fatalf("可信代理链下 ClientIP = %q, want 198.51.100.7", got)
	}

	// 配置非法时回退默认值，不能让 SetTrustedProxies 失败后放行所有代理。
	a2 := newTestApp(t)
	if err := a2.saveSettings(map[string]string{"trusted_proxies": "not-an-ip"}); err != nil {
		t.Fatalf("写非法 trusted_proxies 失败: %v", err)
	}
	r3 := gin.New()
	a2.configureTrustedProxies(r3)
	if got := clientIP(r3); got != "203.0.113.5" {
		t.Fatalf("非法可信代理配置下 ClientIP = %q, want 203.0.113.5", got)
	}
}

// 备份加密：新格式必须是 PBKDF2+随机盐+迭代次数，且旧格式仍可解密。
func TestHardeningBackupKDFCompatibility(t *testing.T) {
	dir := t.TempDir()
	// 约 90KB，跨两个 64KiB 分块，顺便验证分块循环在新格式下没改坏。
	plain := bytes.Repeat([]byte("GoCMS 备份数据 "), 5000)
	src := filepath.Join(dir, "src.bin")
	if err := os.WriteFile(src, plain, 0o644); err != nil {
		t.Fatalf("写明文失败: %v", err)
	}
	const passphrase = "p@ss 口令"

	enc := filepath.Join(dir, "v2.enc")
	if err := encryptBackupFile(src, enc, passphrase); err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	raw, err := os.ReadFile(enc)
	if err != nil {
		t.Fatalf("读加密文件失败: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte(backupEncMagic)) {
		t.Fatalf("新备份 magic 不对: %q", raw[:len(backupEncMagic)])
	}
	if got := binary.BigEndian.Uint32(raw[len(backupEncMagic)+backupEncSaltSize : len(backupEncMagic)+backupEncSaltSize+4]); got != uint32(backupEncIterations) {
		t.Fatalf("迭代次数 = %d, want %d", got, backupEncIterations)
	}
	salt1 := append([]byte(nil), raw[len(backupEncMagic):len(backupEncMagic)+backupEncSaltSize]...)
	if isZeroBytes(salt1) {
		t.Fatal("随机盐不能全为 0")
	}

	enc2 := filepath.Join(dir, "v2b.enc")
	if err := encryptBackupFile(src, enc2, passphrase); err != nil {
		t.Fatalf("第二次加密失败: %v", err)
	}
	raw2, err := os.ReadFile(enc2)
	if err != nil {
		t.Fatalf("读第二个加密文件失败: %v", err)
	}
	salt2 := raw2[len(backupEncMagic) : len(backupEncMagic)+backupEncSaltSize]
	if bytes.Equal(salt1, salt2) {
		t.Fatal("每次加密都应生成新的随机盐")
	}

	out := filepath.Join(dir, "out.bin")
	if err := decryptBackupFile(enc, out, passphrase); err != nil {
		t.Fatalf("解密新格式失败: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("读解密结果失败: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("解密内容不一致：len=%d want %d", len(got), len(plain))
	}

	// 旧格式（GCMSENC1：SHA-256 派生、无盐无迭代）必须仍能恢复。
	legacy := filepath.Join(dir, "v1.enc")
	writeLegacyEncryptedFile(t, legacy, plain, passphrase)
	encrypted, err := isEncryptedBackupFile(legacy)
	if err != nil || !encrypted {
		t.Fatalf("旧格式应被识别为加密备份: encrypted=%v err=%v", encrypted, err)
	}
	outLegacy := filepath.Join(dir, "out-legacy.bin")
	if err := decryptBackupFile(legacy, outLegacy, passphrase); err != nil {
		t.Fatalf("解密旧格式失败（必须兼容）: %v", err)
	}
	gotLegacy, err := os.ReadFile(outLegacy)
	if err != nil {
		t.Fatalf("读旧格式解密结果失败: %v", err)
	}
	if !bytes.Equal(gotLegacy, plain) {
		t.Fatalf("旧格式解密内容不一致：len=%d want %d", len(gotLegacy), len(plain))
	}

	if err := decryptBackupFile(enc, filepath.Join(dir, "bad.bin"), "错误的口令"); err == nil || !strings.Contains(err.Error(), "口令错误或文件已损坏") {
		t.Fatalf("错误口令应报统一提示，得到 %v", err)
	}
}

// pngHeaderOnly 只写 PNG 签名和 IHDR，足够让 image.DecodeConfig 读出宽高，
// 不会真的分配像素内存——用来模拟「声明超大尺寸的图炸弹」。
func pngHeaderOnly(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8  // 位深
	ihdr[9] = 6  // 颜色类型：RGBA
	ihdr[10] = 0 // 压缩方法
	ihdr[11] = 0 // 过滤方法
	ihdr[12] = 0 // 非交错
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(ihdr)))
	buf.Write(length[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr)
	crc := crc32.NewIEEE()
	crc.Write([]byte("IHDR"))
	crc.Write(ihdr)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	buf.Write(sum[:])
	return buf.Bytes()
}

// encodeTestPNG 生成一张真实可解码的小 PNG。
func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, 0, color.RGBA{R: 10, G: 120, B: 200, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

func isZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// writeLegacyEncryptedFile 按 v1 旧格式（SHA-256 派生密钥、无盐无迭代）
// 生成加密备份，用来验证新代码对老备份的向下兼容。
func writeLegacyEncryptedFile(t *testing.T, path string, plain []byte, passphrase string) {
	t.Helper()
	key := sha256.Sum256([]byte(passphrase))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatalf("初始化旧格式密钥失败: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("初始化旧格式 GCM 失败: %v", err)
	}
	nonce := make([]byte, backupEncNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("生成旧格式 nonce 失败: %v", err)
	}
	var buf bytes.Buffer
	buf.WriteString(backupEncLegacyMagic)
	buf.Write(nonce)
	for index := uint64(0); ; index++ {
		start := int(index) * backupEncChunkSize
		end := start + backupEncChunkSize
		final := end >= len(plain)
		if end > len(plain) {
			end = len(plain)
		}
		buf.Write(gcm.Seal(nil, backupChunkNonce(nonce, index), plain[start:end], backupChunkAAD(index, final)))
		if final {
			break
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写旧格式加密文件失败: %v", err)
	}
}
