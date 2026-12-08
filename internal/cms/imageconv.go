package cms

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"

	"github.com/gen2brain/webp"
)

// webpQuality 是图片转 WebP 时的质量参数（0-100）。80-85 之间能压掉一半以上的
// 体积，肉眼几乎看不出差别；再低照片的暗部会出现色块。
const webpQuality = 82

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
