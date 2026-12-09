package cms

import (
	"fmt"
	"html/template"
	"strings"
)

// 二维码编码：Byte 模式、纠错等级 L、版本 1-9（最多 232 字节，足够 otpauth 链接）。
// 不引第三方库，输出内联 SVG，后台资料页直接渲染，离线可用。

type qrSpec struct {
	version    int
	ecPerBlock int
	numBlocks  int
	dataCw     int // 数据码字总数
}

var qrSpecs = []qrSpec{
	{1, 7, 1, 19},
	{2, 10, 1, 34},
	{3, 15, 1, 55},
	{4, 20, 1, 80},
	{5, 26, 1, 108},
	{6, 18, 2, 136},
	{7, 20, 2, 156},
	{8, 24, 2, 194},
	{9, 30, 2, 232},
}

func qrChooseSpec(payloadLen int) (qrSpec, bool) {
	for _, s := range qrSpecs {
		// 4 位模式 + 8 位长度 + 数据 + 至少 4 位终止符。
		if payloadLen*8+12+4 <= s.dataCw*8 {
			return s, true
		}
	}
	return qrSpec{}, false
}

// qrCodeSVG 把文本编码成 SVG；文本过长或编码失败返回错误。
func qrCodeSVG(text string) (template.HTML, error) {
	m, err := qrBuildMatrix(text)
	if err != nil {
		return "", err
	}
	return qrRenderSVG(m), nil
}

// qrBuildMatrix 生成最终矩阵（已选定掩码并写入格式信息）。
func qrBuildMatrix(text string) ([][]bool, error) {
	spec, ok := qrChooseSpec(len(text))
	if !ok {
		return nil, fmt.Errorf("文本过长，二维码最多支持 %d 字节", qrSpecs[len(qrSpecs)-1].dataCw-2)
	}
	dataCw := qrEncodeData([]byte(text), spec)
	ecCw := qrReedSolomonBlocks(dataCw, spec)
	stream := qrInterleave(dataCw, ecCw, spec)

	size := 17 + 4*spec.version
	m := newQRMatrix(size)
	qrDrawFunctionPatterns(m, spec.version)
	qrDrawVersionBits(m, spec.version)

	bestPenalty := -1
	var bestModules [][]bool
	for mask := 0; mask < 8; mask++ {
		work := qrCloneMatrix(m)
		qrPlaceData(work, stream, mask)
		qrDrawFormatBits(work, mask)
		p := qrPenalty(work)
		if bestPenalty < 0 || p < bestPenalty {
			bestPenalty = p
			bestModules = work
		}
	}
	return bestModules, nil
}

func newQRMatrix(size int) [][]bool {
	m := make([][]bool, size)
	for i := range m {
		m[i] = make([]bool, size)
	}
	return m
}

func qrCloneMatrix(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = append([]bool(nil), src[i]...)
	}
	return dst
}

// qrDrawFunctionPatterns 画探测图形、定时图形、对齐图形与暗模块，并保留格式/版本区。
func qrDrawFunctionPatterns(m [][]bool, version int) {
	size := len(m)
	// 三个 7x7 探测图形 + 一圈白色分隔带。
	for _, corner := range [][2]int{{0, 0}, {0, size - 7}, {size - 7, 0}} {
		for dy := -1; dy <= 7; dy++ {
			for dx := -1; dx <= 7; dx++ {
				x, y := corner[0]+dx, corner[1]+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				dark := (dx >= 0 && dx <= 6 && (dy == 0 || dy == 6)) ||
					(dy >= 0 && dy <= 6 && (dx == 0 || dx == 6)) ||
					(dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4)
				m[y][x] = dark
			}
		}
	}
	// 定时图形。
	for i := 8; i < size-8; i++ {
		m[6][i] = i%2 == 0
		m[i][6] = i%2 == 0
	}
	// 对齐图形（3x3 中心，含 5x5）。
	for _, cy := range qrAlignmentPositions(version) {
		for _, cx := range qrAlignmentPositions(version) {
			if (cx <= 8 && cy <= 8) || (cx >= size-9 && cy <= 8) || (cx <= 8 && cy >= size-9) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dark := max2(abs2(dx), abs2(dy)) != 1
					m[cy+dy][cx+dx] = dark
				}
			}
		}
	}
	// 暗模块。
	m[size-8][8] = true
}

func qrAlignmentPositions(version int) []int {
	switch version {
	case 2:
		return []int{6, 18}
	case 3:
		return []int{6, 22}
	case 4:
		return []int{6, 26}
	case 5:
		return []int{6, 30}
	case 6:
		return []int{6, 34}
	case 7:
		return []int{6, 22, 38}
	case 8:
		return []int{6, 24, 42}
	case 9:
		return []int{6, 26, 46}
	}
	return nil
}

func abs2(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func max2(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// qrReserved 判断模块是否为功能图形（数据不可占用）。
func qrReserved(version, x, y int) bool {
	size := 17 + 4*version
	// 探测图形与分隔带。
	if (x < 9 && y < 9) || (x >= size-8 && y < 9) || (x < 9 && y >= size-8) {
		return true
	}
	// 定时图形。
	if x == 6 || y == 6 {
		return true
	}
	// 对齐图形。
	for _, cy := range qrAlignmentPositions(version) {
		for _, cx := range qrAlignmentPositions(version) {
			if (cx <= 8 && cy <= 8) || (cx >= size-9 && cy <= 8) || (cx <= 8 && cy >= size-9) {
				continue
			}
			if abs2(x-cx) <= 2 && abs2(y-cy) <= 2 {
				return true
			}
		}
	}
	// 格式信息区（暗模块包含在内）。
	if y == 8 && (x <= 8 || x >= size-8) {
		return true
	}
	if x == 8 && (y <= 8 || y >= size-7) {
		return true
	}
	if x == 8 && y == size-8 {
		return true
	}
	// 版本信息区（版本 7 起）。
	if version >= 7 {
		if x >= size-11 && x <= size-9 && y <= 5 {
			return true
		}
		if y >= size-11 && y <= size-9 && x <= 5 {
			return true
		}
	}
	return false
}

// qrPlaceData 按之字形填充数据并应用掩码。
func qrPlaceData(m [][]bool, stream []byte, mask int) {
	size := len(m)
	bitIdx := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := ((right + 1) & 2) == 0
				y := vert
				if upward {
					y = size - 1 - vert
				}
				if qrReserved((size-17)/4, x, y) {
					continue
				}
				var dark bool
				if bitIdx < len(stream)*8 {
					dark = ((stream[bitIdx>>3] >> (7 - uint(bitIdx&7))) & 1) != 0
				}
				bitIdx++
				m[y][x] = dark != qrMaskBit(mask, x, y)
			}
		}
	}
}

func qrMaskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	case 7:
		return ((x+y)%2+x*y%3)%2 == 0
	}
	return false
}

// qrEncodeData 生成数据码字（含终止符与填充）。
func qrEncodeData(text []byte, spec qrSpec) []byte {
	var bits []bool
	appendBits := func(value, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (value>>uint(i))&1 == 1)
		}
	}
	appendBits(0b0100, 4)
	appendBits(len(text), 8) // 版本 1-9 固定 8 位长度
	for _, b := range text {
		appendBits(int(b), 8)
	}
	capacity := spec.dataCw * 8
	term := capacity - len(bits)
	if term > 4 {
		term = 4
	}
	for i := 0; i < term; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	out := make([]byte, spec.dataCw)
	for i := 0; i < spec.dataCw && i*8 < len(bits); i++ {
		var v byte
		for j := 0; j < 8; j++ {
			if bits[i*8+j] {
				v |= 1 << uint(7-j)
			}
		}
		out[i] = v
	}
	for i := len(bits) / 8; i < spec.dataCw; i++ {
		if i%2 == len(bits)/8%2 {
			out[i] = 0xEC
		} else {
			out[i] = 0x11
		}
	}
	return out
}

// ---- Reed-Solomon（GF(256)，本原多项式 0x11D） ----

var qrGfExp [512]byte
var qrGfLog [256]byte

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		qrGfExp[i] = byte(x)
		qrGfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		qrGfExp[i] = qrGfExp[i-255]
	}
}

func qrGfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return qrGfExp[int(qrGfLog[a])+int(qrGfLog[b])]
}

// qrRsGenerator 返回生成多项式（次数 degree），系数为最高次到常数项。
func qrRsGenerator(degree int) []byte {
	gen := make([]byte, degree)
	gen[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			gen[j] = qrGfMul(gen[j], root)
			if j+1 < degree {
				gen[j] ^= gen[j+1]
			}
		}
		root = qrGfMul(root, 2)
	}
	return gen
}

// qrReedSolomonBlocks 返回每块纠错码字（块大小相同，版本 1-9 均如此）。
func qrReedSolomonBlocks(data []byte, spec qrSpec) [][]byte {
	blockLen := spec.dataCw / spec.numBlocks
	gen := qrRsGenerator(spec.ecPerBlock)
	out := make([][]byte, spec.numBlocks)
	for b := 0; b < spec.numBlocks; b++ {
		msg := data[b*blockLen : (b+1)*blockLen]
		rem := append([]byte(nil), msg...)
		rem = append(rem, make([]byte, spec.ecPerBlock)...)
		for i := 0; i < blockLen; i++ {
			factor := rem[i]
			if factor == 0 {
				continue
			}
			// 生成多项式隐式含最高次项 1。
			for j := 0; j < len(gen); j++ {
				rem[i+1+j] ^= qrGfMul(gen[j], factor)
			}
		}
		out[b] = rem[blockLen:]
	}
	return out
}

// qrInterleave 按规范交织数据码字与纠错码字。
func qrInterleave(data []byte, ec [][]byte, spec qrSpec) []byte {
	blockLen := spec.dataCw / spec.numBlocks
	out := make([]byte, 0, spec.dataCw+spec.ecPerBlock*spec.numBlocks)
	for i := 0; i < blockLen; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, data[b*blockLen+i])
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, ec[b][i])
		}
	}
	return out
}

// qrDrawFormatBits 写入两份格式信息（纠错等级 L = 01）。
func qrDrawFormatBits(m [][]bool, mask int) {
	size := len(m)
	bits := qrFormatBits(mask)
	// 第一份：围绕左上探测图形。
	for i := 0; i <= 5; i++ {
		m[i][8] = qrBit(bits, i)
	}
	m[7][8] = qrBit(bits, 6)
	m[8][8] = qrBit(bits, 7)
	m[8][7] = qrBit(bits, 8)
	for i := 9; i < 15; i++ {
		m[8][14-i] = qrBit(bits, i)
	}
	// 第二份：右上与左下。
	for i := 0; i < 8; i++ {
		m[8][size-1-i] = qrBit(bits, i)
	}
	for i := 8; i < 15; i++ {
		m[size-15+i][8] = qrBit(bits, i)
	}
}

func qrFormatBits(mask int) int {
	data := (1 << 3) | mask // 纠错等级 L（01）| 掩码
	rem := data << 10
	for i := 14; i >= 10; i-- {
		if (rem>>uint(i))&1 == 1 {
			rem ^= 0x537 << uint(i-10)
		}
	}
	value := (data << 10) | (rem & 0x3FF)
	return value ^ 0x5412
}

func qrBit(value, i int) bool { return (value>>uint(i))&1 == 1 }

// qrDrawVersionBits 写入版本信息（版本 7 起）。
func qrDrawVersionBits(m [][]bool, version int) {
	if version < 7 {
		return
	}
	size := len(m)
	rem := version << 12
	for i := 17; i >= 12; i-- {
		if (rem>>uint(i))&1 == 1 {
			rem ^= 0x1F25 << uint(i-12)
		}
	}
	bits := (version << 12) | (rem & 0xFFF)
	for i := 0; i < 18; i++ {
		bit := qrBit(bits, i)
		a, b := size-11+i%3, i/3
		m[b][a] = bit
		m[a][b] = bit
	}
}

// qrPenalty 计算掩码惩罚分（标准四条规则）。
func qrPenalty(m [][]bool) int {
	size := len(m)
	score := 0
	// 规则 1：行/列连续同色 >= 5。
	for y := 0; y < size; y++ {
		run := 1
		for x := 1; x < size; x++ {
			if m[y][x] == m[y][x-1] {
				run++
			} else {
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
		}
		if run >= 5 {
			score += 3 + run - 5
		}
	}
	for x := 0; x < size; x++ {
		run := 1
		for y := 1; y < size; y++ {
			if m[y][x] == m[y-1][x] {
				run++
			} else {
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
		}
		if run >= 5 {
			score += 3 + run - 5
		}
	}
	// 规则 2：2x2 同色块。
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			c := m[y][x]
			if c == m[y][x+1] && c == m[y+1][x] && c == m[y+1][x+1] {
				score += 3
			}
		}
	}
	// 规则 3：1011101 前后带 4 个浅色。
	for y := 0; y < size; y++ {
		for x := 0; x+11 <= size; x++ {
			if qrFinderLike(m, y, x, true) {
				score += 40
			}
		}
	}
	for x := 0; x < size; x++ {
		for y := 0; y+11 <= size; y++ {
			if qrFinderLike(m, y, x, false) {
				score += 40
			}
		}
	}
	// 规则 4：黑白比例偏离 50%。
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if m[y][x] {
				dark++
			}
		}
	}
	ratio := dark * 100 / (size * size)
	diff := ratio - 50
	if diff < 0 {
		diff = -diff
	}
	score += (diff / 5) * 10
	return score
}

// qrFinderLike 判断一条 11 模块线段是否为「1011101 前/后带 4 个浅色」。
func qrFinderLike(m [][]bool, y, x int, horizontal bool) bool {
	at := func(i int) bool {
		if horizontal {
			return m[y][x+i]
		}
		return m[y+i][x]
	}
	match := func(p []bool) bool {
		for i, v := range p {
			if at(i) != v {
				return false
			}
		}
		return true
	}
	before := []bool{false, false, false, false, true, false, true, true, true, false, true}
	after := []bool{true, false, true, true, true, false, true, false, false, false, false}
	return match(before) || match(after)
}

// qrRenderSVG 输出带 4 模块静区的 SVG（深色路径 + 白色底）。
func qrRenderSVG(m [][]bool) template.HTML {
	size := len(m)
	quiet := 4
	total := size + quiet*2
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 `)
	b.WriteString(itoa(total))
	b.WriteString(` `)
	b.WriteString(itoa(total))
	b.WriteString(`" width="192" height="192" shape-rendering="crispEdges" role="img" aria-label="两步验证二维码">`)
	b.WriteString(`<rect width="`)
	b.WriteString(itoa(total))
	b.WriteString(`" height="`)
	b.WriteString(itoa(total))
	b.WriteString(`" fill="#fff"/><path fill="#000" d="`)
	for y := 0; y < size; y++ {
		run := 0
		for x := 0; x <= size; x++ {
			dark := x < size && m[y][x]
			if dark {
				run++
				continue
			}
			if run > 0 {
				b.WriteString("M")
				b.WriteString(itoa(x - run + quiet))
				b.WriteString(" ")
				b.WriteString(itoa(y + quiet))
				b.WriteString("h")
				b.WriteString(itoa(run))
				b.WriteString("v1h-")
				b.WriteString(itoa(run))
				b.WriteString("z")
				run = 0
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return template.HTML(b.String())
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
