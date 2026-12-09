package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// ---- 解码辅助：把矩阵还原成文本，验证编码器 ----

func qrTestReadFormat(m [][]bool) (ecc, mask int, ok bool) {
	raw := 0
	for i := 0; i <= 5; i++ {
		if m[i][8] {
			raw |= 1 << uint(i)
		}
	}
	if m[7][8] {
		raw |= 1 << 6
	}
	if m[8][8] {
		raw |= 1 << 7
	}
	if m[8][7] {
		raw |= 1 << 8
	}
	for i := 9; i < 15; i++ {
		if m[8][14-i] {
			raw |= 1 << uint(i)
		}
	}
	raw ^= 0x5412
	rem := raw
	for i := 14; i >= 10; i-- {
		if (rem>>uint(i))&1 == 1 {
			rem ^= 0x537 << uint(i-10)
		}
	}
	if rem != 0 || raw < 0 {
		return 0, 0, false
	}
	return raw >> 13, (raw >> 10) & 7, true
}

func qrTestReadCodewords(m [][]bool, mask int) []byte {
	size := len(m)
	version := (size - 17) / 4
	var bits []bool
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if ((right + 1) & 2) == 0 {
					y = size - 1 - vert
				}
				if qrReserved(version, x, y) {
					continue
				}
				bits = append(bits, m[y][x] != qrMaskBit(mask, x, y))
			}
		}
	}
	out := make([]byte, len(bits)/8)
	for i := range out {
		var v byte
		for j := 0; j < 8; j++ {
			if bits[i*8+j] {
				v |= 1 << uint(7-j)
			}
		}
		out[i] = v
	}
	return out
}

func qrTestDecode(t *testing.T, text string) string {
	m, err := qrBuildMatrix(text)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	ecc, mask, ok := qrTestReadFormat(m)
	if !ok {
		t.Fatalf("格式信息无效")
	}
	if ecc != 1 {
		t.Fatalf("纠错等级应为 L(01)，实际 %02b", ecc)
	}
	size := len(m)
	version := (size - 17) / 4
	spec := qrSpecs[version-1]
	cw := qrTestReadCodewords(m, mask)
	blockLen := spec.dataCw / spec.numBlocks
	if len(cw) != spec.dataCw+spec.ecPerBlock*spec.numBlocks {
		t.Fatalf("码字长度不符: %d", len(cw))
	}
	// 反交织数据码字。
	data := make([][]byte, spec.numBlocks)
	pos := 0
	for i := 0; i < blockLen; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			data[b] = append(data[b], cw[pos])
			pos++
		}
	}
	payload := []byte{}
	for b := 0; b < spec.numBlocks; b++ {
		payload = append(payload, data[b]...)
	}
	// Byte 模式：4 位模式 + 8 位长度 + 数据位。
	bits := &qrTestBits{data: payload}
	if mode := bits.read(4); mode != 0b0100 {
		t.Fatalf("模式不是 Byte: %04b", mode)
	}
	length := bits.read(8)
	if length != len(text) {
		t.Fatalf("长度不符: %d != %d", length, len(text))
	}
	out := make([]byte, length)
	for i := 0; i < length; i++ {
		out[i] = byte(bits.read(8))
	}
	return string(out)
}

type qrTestBits struct {
	data []byte
	pos  int
}

func (b *qrTestBits) read(n int) int {
	v := 0
	for i := 0; i < n; i++ {
		v <<= 1
		if b.pos < len(b.data)*8 && b.data[b.pos/8]>>uint(7-b.pos%8)&1 == 1 {
			v |= 1
		}
		b.pos++
	}
	return v
}

func qrReencode(text string, spec qrSpec) [][]bool {
	dataCw := qrEncodeData([]byte(text), spec)
	ec := qrReedSolomonBlocks(dataCw, spec)
	stream := qrInterleave(dataCw, ec, spec)
	size := 17 + 4*spec.version
	m := newQRMatrix(size)
	qrDrawFunctionPatterns(m, spec.version)
	qrDrawVersionBits(m, spec.version)
	qrPlaceData(m, stream, 0)
	return m
}

func TestQRCodeRoundTrip(t *testing.T) {
	cases := []string{
		"HELLO",
		"otpauth://totp/GoCMS:admin?secret=JBSWY3DPEHPK3PXP&issuer=GoCMS",
		"中文内容测试：两步验证二维码",
	}
	for _, text := range cases {
		if got := qrTestDecode(t, text); got != text {
			t.Fatalf("解码不一致:\nwant %q\ngot  %q", text, got)
		}
	}
}

func TestQRCodeStructure(t *testing.T) {
	spec, _ := qrChooseSpec(len("HELLO"))
	m := qrReencode("HELLO", spec)
	size := len(m)
	if size != 17+4*spec.version {
		t.Fatalf("尺寸错误")
	}
	for _, c := range [][2]int{{3, 3}, {3, size - 4}, {size - 4, 3}} {
		if !m[c[1]][c[0]] {
			t.Fatalf("探测图形缺失: %v", c)
		}
	}
	for i := 8; i < size-8; i++ {
		if m[6][i] != (i%2 == 0) {
			t.Fatalf("定时图形错误 row6 col%d", i)
		}
		if m[i][6] != (i%2 == 0) {
			t.Fatalf("定时图形错误 col6 row%d", i)
		}
	}
	if !m[size-8][8] {
		t.Fatalf("暗模块缺失")
	}
}

func TestQRCodeTooLong(t *testing.T) {
	if _, err := qrCodeSVG(strings.Repeat("a", 300)); err == nil {
		t.Fatal("超长文本应当报错")
	}
}

func TestQRCodeRsSyndromes(t *testing.T) {
	for _, text := range []string{"A", "otpauth://totp/GoCMS:admin?secret=JBSWY3DPEHPK3PXP&issuer=GoCMS"} {
		spec, ok := qrChooseSpec(len(text))
		if !ok {
			t.Fatalf("文本过长")
		}
		data := qrEncodeData([]byte(text), spec)
		ec := qrReedSolomonBlocks(data, spec)
		blockLen := spec.dataCw / spec.numBlocks
		for b := 0; b < spec.numBlocks; b++ {
			codeword := append(append([]byte(nil), data[b*blockLen:(b+1)*blockLen]...), ec[b]...)
			root := byte(1)
			for i := 0; i < spec.ecPerBlock; i++ {
				var acc byte
				for _, c := range codeword {
					acc = qrGfMul(acc, root) ^ c
				}
				if acc != 0 {
					t.Fatalf("第 %d 块第 %d 个校验根非零", b, i)
				}
				root = qrGfMul(root, 2)
			}
		}
	}
}

func TestQRCodeRendererProducesPath(t *testing.T) {
	svg, err := qrCodeSVG("test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), "<path fill=\"#000\"") {
		t.Fatal("SVG 缺少深色路径")
	}
}

// TestProfilePageRendersTwoFactorQR 资料页在待确认状态应内联二维码。
func TestProfilePageRendersTwoFactorQR(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "qr-admin", Email: "qr@example.com", Role: RoleAdmin, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "qr-session-" + randomHex(6), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	// 初始：未生成密钥，不应出现二维码。
	get := func() string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/admin/profile", nil)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
		a.router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("资料页状态 = %d", w.Code)
		}
		return w.Body.String()
	}
	if strings.Contains(get(), "twofa-qr") {
		t.Fatal("未生成密钥时不应有二维码")
	}
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/setup", url.Values{}); w.Code != http.StatusFound {
		t.Fatalf("生成密钥应 302，实际 %d", w.Code)
	}
	body := get()
	if !strings.Contains(body, "twofa-qr") || !strings.Contains(body, "<svg") {
		t.Fatalf("待确认状态应内联二维码: %s", truncateRunes(body, 300))
	}
}
