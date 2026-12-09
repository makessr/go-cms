package cms

// 媒体库增强：图片在线编辑（旋转 / 缩放）与存储迁移。
//
// 编辑直接覆盖原对象（对象名不变），已发布文章里的图片地址不会失效；
// 迁移把文件从旧存储复制到当前存储，并同步更新媒体记录。

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gen2brain/webp"
	"github.com/gin-gonic/gin"
)

// editJPEGQuality 是编辑 JPEG 重新编码时的质量。
const editJPEGQuality = 90

// readMediaObject 读取媒体文件的字节。本地存储直接读磁盘，
// 其他驱动（以及本地记录但地址是绝对 URL 的情况）按公开地址下载。
func (a *App) readMediaObject(m *Media) ([]byte, error) {
	if m == nil || m.FileName == "" {
		return nil, fmt.Errorf("文件名为空")
	}
	local := m.Storage == "" || m.Storage == "local" || strings.HasPrefix(m.URL, "/uploads/")
	if local {
		target := filepath.Join(a.cfg.UploadDir, filepath.FromSlash(m.FileName))
		data, err := os.ReadFile(target)
		if err != nil {
			return nil, fmt.Errorf("读取本地文件失败: %w", err)
		}
		return data, nil
	}
	if strings.TrimSpace(m.URL) == "" {
		return nil, fmt.Errorf("远程文件缺少访问地址")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(m.URL)
	if err != nil {
		return nil, fmt.Errorf("下载文件失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载文件失败：HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("读取下载内容失败: %w", err)
	}
	return data, nil
}

// decodeMediaImage 按扩展名解码图片；webp 走专门解码器，其余走标准库。
func decodeMediaImage(data []byte, ext string) (image.Image, error) {
	var (
		img image.Image
		err error
	)
	if ext == ".webp" {
		img, err = webp.Decode(bytes.NewReader(data))
	} else {
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, fmt.Errorf("解码图片失败: %w", err)
	}
	return img, nil
}

// rotateImage 顺时针旋转图片，degrees 只接受 90 / 180 / 270。
func rotateImage(img image.Image, degrees int) image.Image {
	if degrees%360 == 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.NRGBA
	switch degrees {
	case 90:
		dst = image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, x, img.At(b.Min.X+x, b.Min.Y+y))
			}
		}
	case 180:
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, h-1-y, img.At(b.Min.X+x, b.Min.Y+y))
			}
		}
	case 270:
		dst = image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, w-1-x, img.At(b.Min.X+x, b.Min.Y+y))
			}
		}
	default:
		return img
	}
	return dst
}

// scaleToWidth 把图片等比缩到指定宽度；只缩小不放大，width 不合法时原样返回。
func scaleToWidth(img image.Image, width int) image.Image {
	if width <= 0 {
		return img
	}
	if img.Bounds().Dx() <= width {
		return img
	}
	out := thumbnailImage(img, width)
	if out == nil {
		return img
	}
	return out
}

// encodeMediaImage 按原扩展名重新编码，保持文件格式不变。
func encodeMediaImage(img image.Image, ext string) ([]byte, error) {
	var buf bytes.Buffer
	switch ext {
	case ".webp":
		if err := webp.Encode(&buf, img, webp.Options{Quality: webpQuality}); err != nil {
			return nil, fmt.Errorf("编码 WebP 失败: %w", err)
		}
	case ".png":
		if err := png.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("编码 PNG 失败: %w", err)
		}
	case ".jpg", ".jpeg":
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: editJPEGQuality}); err != nil {
			return nil, fmt.Errorf("编码 JPEG 失败: %w", err)
		}
	default:
		return nil, fmt.Errorf("不支持编辑该格式: %s", ext)
	}
	return buf.Bytes(), nil
}

// adminMediaEdit 对已上传图片做旋转 / 缩放，覆盖原对象并更新记录。
func (a *App) adminMediaEdit(c *gin.Context) {
	back := backURL(c, "/admin/media")
	id := parseUint(c.Param("id"))
	var m Media
	if err := a.db.First(&m, id).Error; err != nil {
		a.SetFlash(c, "error", "文件不存在")
		c.Redirect(http.StatusFound, back)
		return
	}
	if !m.IsImage() {
		a.SetFlash(c, "error", "只有图片可以在线编辑")
		c.Redirect(http.StatusFound, back)
		return
	}
	ext := strings.ToLower(filepath.Ext(m.FileName))
	switch ext {
	case ".webp", ".png", ".jpg", ".jpeg":
	default:
		a.SetFlash(c, "error", "该格式不支持在线编辑，动图请用「替换」")
		c.Redirect(http.StatusFound, back)
		return
	}

	rotate := atoiDefault(c.PostForm("rotate"), 0)
	if rotate != 0 && rotate != 90 && rotate != 180 && rotate != 270 {
		a.SetFlash(c, "error", "旋转角度只能是 0 / 90 / 180 / 270")
		c.Redirect(http.StatusFound, back)
		return
	}
	width := atoiDefault(c.PostForm("width"), 0)
	if width < 0 || width > 5000 {
		a.SetFlash(c, "error", "缩放宽度请控制在 0 到 5000 像素")
		c.Redirect(http.StatusFound, back)
		return
	}

	store, err := a.newStorage()
	if err != nil {
		a.SetFlash(c, "error", "读取存储配置失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	if m.Storage != "" && m.Storage != store.Name() {
		a.SetFlash(c, "error", fmt.Sprintf("该文件存放在 %s，当前存储是 %s，请先迁移后再编辑", m.Storage, store.Name()))
		c.Redirect(http.StatusFound, back)
		return
	}

	data, err := a.readMediaObject(&m)
	if err != nil {
		a.SetFlash(c, "error", "读取原图失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	img, err := decodeMediaImage(data, ext)
	if err != nil {
		a.SetFlash(c, "error", err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}

	beforeW := img.Bounds().Dx()
	out := rotateImage(img, rotate)
	out = scaleToWidth(out, width)
	afterW, afterH := out.Bounds().Dx(), out.Bounds().Dy()
	if rotate == 0 && afterW == beforeW {
		a.SetFlash(c, "error", "没有做任何修改（宽度不小于原图，未旋转）")
		c.Redirect(http.StatusFound, back)
		return
	}

	encoded, err := encodeMediaImage(out, ext)
	if err != nil {
		a.SetFlash(c, "error", err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	fileURL, err := store.Put(c.Request.Context(), m.FileName, encoded, m.MimeType)
	if err != nil {
		a.SetFlash(c, "error", "写入存储失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	thumbURL := m.ThumbURL
	if (m.ThumbURL != "" || ext == ".webp") && m.IsImage() {
		if u := putThumbnail(store, m.FileName, encoded); u != "" {
			thumbURL = u
		}
	}
	m.URL = fileURL
	m.ThumbURL = thumbURL
	m.Storage = store.Name()
	m.Size = int64(len(encoded))
	m.Width = afterW
	m.Height = afterH
	if err := a.db.Save(&m).Error; err != nil {
		a.SetFlash(c, "error", "保存记录失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}

	action := ""
	if rotate != 0 {
		action = fmt.Sprintf("旋转 %d°", rotate)
	}
	if width > 0 && afterW < beforeW {
		if action != "" {
			action += "并"
		}
		action += fmt.Sprintf("缩放到宽度 %d", afterW)
	}
	a.SetFlash(c, "success", fmt.Sprintf("已%s，当前尺寸 %d×%d，大小 %s", action, afterW, afterH, formatBytes(m.Size)))
	c.Redirect(http.StatusFound, back)
}

// adminMediaMigrate 把不在当前存储上的文件复制到当前存储，并更新媒体记录。
//
// 本地旧文件迁移成功后直接删除；旧对象在远程存储上时，本程序没有源存储的
// 凭据，无法代为删除，只能提示手动清理。
func (a *App) adminMediaMigrate(c *gin.Context) {
	back := backURL(c, "/admin/media")
	target, err := a.newStorage()
	if err != nil {
		a.SetFlash(c, "error", "读取当前存储配置失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}

	var files []Media
	if err := a.db.Where("storage IS NULL OR storage = '' OR storage <> ?", target.Name()).
		Order("id").Find(&files).Error; err != nil {
		a.SetFlash(c, "error", "读取媒体列表失败："+err.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	if len(files) == 0 {
		a.SetFlash(c, "success", "所有文件都已在当前存储（"+target.Name()+"）上，无需迁移")
		c.Redirect(http.StatusFound, back)
		return
	}

	migrated, failed, leftovers := 0, 0, 0
	var problems []string
	for i := range files {
		m := &files[i]
		oldStorage := m.Storage
		if oldStorage == "" {
			oldStorage = "local"
		}
		if err := a.migrateMediaTo(m, target); err != nil {
			failed++
			if len(problems) < 5 {
				problems = append(problems, m.OriginalName+"："+err.Error())
			}
			continue
		}
		migrated++
		if oldStorage != "local" && oldStorage != target.Name() {
			leftovers++
			continue
		}
		if oldStorage == "local" && target.Name() != "local" {
			a.removeLocalMediaFiles(m)
		}
	}

	msg := fmt.Sprintf("已迁移 %d 个文件到 %s", migrated, target.Name())
	if failed > 0 {
		msg += fmt.Sprintf("，%d 个失败：%s", failed, truncateRunes(strings.Join(problems, "；"), 180))
	}
	if leftovers > 0 {
		msg += fmt.Sprintf("，%d 个旧对象在远程存储上，需手动清理", leftovers)
	}
	if failed > 0 {
		a.SetFlash(c, "error", msg)
	} else {
		a.SetFlash(c, "success", msg)
	}
	c.Redirect(http.StatusFound, back)
}

// migrateMediaTo 把一个文件写入目标存储并更新记录。
func (a *App) migrateMediaTo(m *Media, target Storage) error {
	data, err := a.readMediaObject(m)
	if err != nil {
		return err
	}
	fileURL, err := target.Put(context.Background(), m.FileName, data, m.MimeType)
	if err != nil {
		return fmt.Errorf("写入 %s 失败：%w", target.Name(), err)
	}
	thumbURL := ""
	if m.IsImage() && (m.ThumbURL != "" || strings.HasSuffix(strings.ToLower(m.FileName), ".webp")) {
		thumbURL = putThumbnail(target, m.FileName, data)
	}
	m.URL = fileURL
	m.ThumbURL = thumbURL
	m.Storage = target.Name()
	return a.db.Save(m).Error
}

// removeLocalMediaFiles 删除本地磁盘上的原图与缩略图。
func (a *App) removeLocalMediaFiles(m *Media) {
	if m.FileName == "" {
		return
	}
	path := filepath.Join(a.cfg.UploadDir, filepath.FromSlash(m.FileName))
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("删除本地文件 %s 失败: %v", path, err)
	}
	thumbKey := thumbnailKey(m.FileName)
	if err := os.Remove(filepath.Join(a.cfg.UploadDir, filepath.FromSlash(thumbKey))); err != nil && !os.IsNotExist(err) {
		log.Printf("删除本地缩略图 %s 失败: %v", thumbKey, err)
	}
}
