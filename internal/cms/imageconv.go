package cms

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path"
	"strings"

	"github.com/gen2brain/webp"
)

// webpQuality 是图片转 WebP 时的质量参数（0-100）。80-85 之间能压掉一半以上的
// 体积，肉眼几乎看不出差别；再低照片的暗部会出现色块。
const webpQuality = 82

// maxImagePixels 是图片解码前的像素上限（宽×高）。image.Decode 会把整张图
// 解成内存位图，RGBA 下占用约 宽×高×4 字节；一张几 KB 的「图炸弹」可以
// 声明 50000×50000 的尺寸，一解码就吃掉几个 GB 内存。处理上传时先只读文件头
// 拿宽高拦一道，超过上限直接拒绝转换（调用方会回退保存原文件）。
const maxImagePixels = 40_000_000

// checkImagePixels 用 DecodeConfig 只读文件头获取宽高，不分配像素内存；
// 读不出尺寸或超过 maxImagePixels 都返回 false。
func checkImagePixels(data []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return false
	}
	// 转 int64 再乘，避免宽高相乘在 32 位平台上溢出。
	return int64(cfg.Width)*int64(cfg.Height) <= maxImagePixels
}

// canConvertImage 判断扩展名是否走 WebP 转换。pdf/webp 原样保存。
func canConvertImage(ext string) bool {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif":
		return true
	}
	return false
}

// convertImageToWebP 解码图片并重新编码为 WebP，返回新的字节、宽高。
// 任何一步失败都返回 ok=false，调用方会退回保存原始文件，
// 保证「转换失败不影响上传」。动图 GIF 直接放弃转换，避免丢失动画。
func convertImageToWebP(data []byte, ext string) (out []byte, width, height int, ok bool) {
	img, ok := decodeForWebP(data, ext)
	if !ok {
		return nil, 0, 0, false
	}
	if o := jpegOrientation(data); o > 1 {
		img = applyOrientation(img, o)
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: webpQuality}); err != nil {
		return nil, 0, 0, false
	}
	b := img.Bounds()
	return buf.Bytes(), b.Dx(), b.Dy(), true
}

func decodeForWebP(data []byte, ext string) (image.Image, bool) {
	// 先只看文件头校验像素上限，防止解码瞬间被图炸弹撑爆内存。
	if !checkImagePixels(data) {
		return nil, false
	}
	if ext == ".gif" {
		g, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil || len(g.Image) == 0 {
			return nil, false
		}
		if len(g.Image) > 1 {
			return nil, false // 动图保留原始 gif
		}
		return g.Image[0], true
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	return img, true
}

// jpegOrientation 读取 JPEG 的 EXIF Orientation（1-8），读不到时返回 1。
// 手机拍的照片常把方向写在这里，不解码就会变成横躺的图。
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			return 1
		}
		marker := data[i+1]
		i += 2
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // 到达图像数据，后面不会再有 EXIF
			return 1
		}
		segLen := int(data[i])<<8 | int(data[i+1])
		if segLen < 2 || i+segLen > len(data) {
			return 1
		}
		if marker == 0xE1 && segLen >= 8 && bytes.Equal(data[i+2:i+8], []byte("Exif\x00\x00")) {
			return tiffOrientation(data[i+8 : i+segLen])
		}
		i += segLen
	}
	return 1
}

// tiffOrientation 解析 TIFF/EXIF 头，取 IFD0 里的 Orientation（tag 0x0112）。
func tiffOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(b[2:4]) != 42 {
		return 1
	}
	off := int(order.Uint32(b[4:8]))
	if off < 8 || off+2 > len(b) {
		return 1
	}
	entries := int(order.Uint16(b[off : off+2]))
	for k := 0; k < entries; k++ {
		e := off + 2 + k*12
		if e+12 > len(b) {
			return 1
		}
		if order.Uint16(b[e:e+2]) != 0x0112 {
			continue
		}
		// 只要 SHORT × 1
		if order.Uint16(b[e+2:e+4]) == 3 && order.Uint32(b[e+4:e+8]) == 1 {
			if v := int(order.Uint16(b[e+8 : e+10])); v >= 1 && v <= 8 {
				return v
			}
		}
		return 1
	}
	return 1
}

// applyOrientation 按 EXIF Orientation 摆正图片（2-8 需要重排像素）。
func applyOrientation(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 { // 5-8 是转置类操作，宽高互换
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2: // 水平翻转
				dx, dy = w-1-x, y
			case 3: // 旋转 180°
				dx, dy = w-1-x, h-1-y
			case 4: // 垂直翻转
				dx, dy = x, h-1-y
			case 5: // 转置
				dx, dy = y, x
			case 6: // 顺时针 90°
				dx, dy = h-1-y, x
			case 7: // 反转置
				dx, dy = h-1-y, w-1-x
			case 8: // 逆时针 90°
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// thumbWidth 是列表缩略图的宽度上限（像素）。缩略图只在宽度上收窄，
// 高度按原比例换算，始终不放大。
const thumbWidth = 480

// thumbnailSuffix 是缩略图文件名后缀：原图 xxxx.webp 对应 xxxx-480.webp。
const thumbnailSuffix = "-480.webp"

// thumbnailKey 由原图对象键推出缩略图对象键，两者总在同一目录。
func thumbnailKey(key string) string {
	return strings.TrimSuffix(key, path.Ext(key)) + thumbnailSuffix
}

// thumbnailImage 用 box 滤波（每个目标像素取源图对应区域的平均值）把图片
// 按宽度上限缩小，返回 NRGBA 以保留透明通道。宽度不超过上限时保持原尺寸。
// 自己实现是因为不允许引入 golang.org/x/image。
func thumbnailImage(src image.Image, maxWidth int) *image.NRGBA {
	if src == nil || maxWidth <= 0 {
		return nil
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	dw := maxWidth
	if sw < dw {
		dw = sw
	}
	dh := (sh*dw + sw/2) / sw
	if dh < 1 {
		dh = 1
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	src = normalizeImage(src)
	for y := 0; y < dh; y++ {
		y0 := b.Min.Y + y*sh/dh
		y1 := b.Min.Y + (y+1)*sh/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0 := b.Min.X + x*sw/dw
			x1 := b.Min.X + (x+1)*sw/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			dst.SetNRGBA(x, y, averageBlock(src, x0, y0, x1, y1))
		}
	}
	return dst
}

// averageBlock 求源图 [x0,x1)×[y0,y1) 区域的平均颜色。累加时按 alpha 预乘，
// 否则全透明像素的 RGB（通常是 0）会把半透明边缘拉黑；最后再解预乘。
func averageBlock(src image.Image, x0, y0, x1, y1 int) color.NRGBA {
	var sr, sg, sb, sa, n uint64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			a := uint64(c.A)
			sr += uint64(c.R) * a
			sg += uint64(c.G) * a
			sb += uint64(c.B) * a
			sa += a
			n++
		}
	}
	if n == 0 {
		return color.NRGBA{}
	}
	out := color.NRGBA{A: uint8((sa + n/2) / n)}
	if sa > 0 {
		out.R = uint8((sr + sa/2) / sa)
		out.G = uint8((sg + sa/2) / sa)
		out.B = uint8((sb + sa/2) / sa)
	}
	return out
}

// normalizeImage 把不常见的图像类型（调色板、16 位、CMYK 等）转成 NRGBA，
// 常见类型直接返回，避免给大照片再复制一整份像素内存。
func normalizeImage(src image.Image) image.Image {
	switch src.(type) {
	case *image.NRGBA, *image.RGBA, *image.YCbCr, *image.Gray:
		return src
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

// encodeThumbnail 解码 data 并生成宽 maxWidth 的 WebP 缩略图，返回字节与尺寸。
// 解码或编码失败返回 ok=false，由调用方决定跳过缩略图、继续保存原图。
func encodeThumbnail(data []byte, maxWidth int) (out []byte, width, height int, ok bool) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, false
	}
	thumb := thumbnailImage(img, maxWidth)
	if thumb == nil {
		return nil, 0, 0, false
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, thumb, webp.Options{Quality: webpQuality}); err != nil {
		return nil, 0, 0, false
	}
	b := thumb.Bounds()
	return buf.Bytes(), b.Dx(), b.Dy(), true
}
