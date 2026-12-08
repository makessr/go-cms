package cms

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// 加密备份文件格式：
//
//	GCMSENC1 | 12 字节随机 nonce | AES-256-GCM 密文
//
// GCM 是 AEAD，标准库没有提供 cipher.Stream 形式的 GCM，所以这里按固定
// 64 KiB 分块加密：每一块的 nonce = 起始 nonce 的末 8 字节加块序号，
// AAD = 块序号 + 是否最后一块。整包仍然是「magic + nonce + 密文」，
// 但读写只占用一个分块的缓冲区，不需要把整个备份读进内存。
const (
	backupEncMagic      = "GCMSENC1"
	backupEncNonceSize  = 12
	backupEncChunkSize  = 64 << 10
	backupEncTagSize    = 16
	backupEncHeaderSize = len(backupEncMagic) + backupEncNonceSize
)

// backupEncryptionEnabled 表示当前进程配置了备份口令。
// 口令按原样使用，空白字符也算口令的一部分，因此不能用 TrimSpace 判断。
func (a *App) backupEncryptionEnabled() bool {
	return a.cfg.BackupPassphrase != ""
}

// encryptBackupFile 把 srcPath 流式加密到 dstPath；失败时删除未完成的 dstPath。
func encryptBackupFile(srcPath, dstPath, passphrase string) (err error) {
	gcm, err := newBackupGCM(passphrase)
	if err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("打开待加密备份失败: %w", err)
	}
	defer in.Close()
	out, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("创建加密备份失败: %w", err)
	}
	success := false
	defer func() {
		if cerr := out.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("写入加密备份失败: %w", cerr)
		}
		if !success {
			_ = os.Remove(dstPath)
		}
	}()

	nonce := make([]byte, backupEncNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("生成加密随机数失败: %w", err)
	}
	if _, err := out.Write([]byte(backupEncMagic)); err != nil {
		return fmt.Errorf("写入加密备份头失败: %w", err)
	}
	if _, err := out.Write(nonce); err != nil {
		return fmt.Errorf("写入加密备份头失败: %w", err)
	}

	br := bufio.NewReaderSize(in, backupEncChunkSize)
	buf := make([]byte, backupEncChunkSize)
	for index := uint64(0); ; index++ {
		n, rerr := io.ReadFull(br, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return fmt.Errorf("读取待加密备份失败: %w", rerr)
		}
		if n == 0 {
			break
		}
		final := true
		if n == len(buf) {
			// 刚好读满一块时，要再确认后面是否还有数据，才能标记「最后一块」。
			if _, perr := br.Peek(1); perr == nil {
				final = false
			} else if perr != io.EOF {
				return fmt.Errorf("读取待加密备份失败: %w", perr)
			}
		}
		sealed := gcm.Seal(nil, backupChunkNonce(nonce, index), buf[:n], backupChunkAAD(index, final))
		if _, err := out.Write(sealed); err != nil {
			return fmt.Errorf("写入加密备份失败: %w", err)
		}
		if final {
			break
		}
	}
	success = true
	return nil
}

// decryptBackupFile 把 srcPath 流式解密到 dstPath；口令错误和文件损坏
// 在 GCM 校验阶段都会失败，返回同一句中文提示。
func decryptBackupFile(srcPath, dstPath, passphrase string) (err error) {
	gcm, err := newBackupGCM(passphrase)
	if err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("打开加密备份失败: %w", err)
	}
	defer in.Close()
	out, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("创建解密临时文件失败: %w", err)
	}
	success := false
	defer func() {
		if cerr := out.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("写入解密备份失败: %w", cerr)
		}
		if !success {
			_ = os.Remove(dstPath)
		}
	}()

	header := make([]byte, backupEncHeaderSize)
	if _, err := io.ReadFull(in, header); err != nil {
		return errors.New("加密备份文件不完整：文件头损坏")
	}
	if !bytes.Equal(header[:len(backupEncMagic)], []byte(backupEncMagic)) {
		return errors.New("不是 GoCMS 加密备份文件（文件头不匹配）")
	}
	nonce := header[len(backupEncMagic):]

	br := bufio.NewReaderSize(in, backupEncChunkSize+backupEncTagSize)
	buf := make([]byte, backupEncChunkSize+backupEncTagSize)
	for index := uint64(0); ; index++ {
		n, rerr := io.ReadFull(br, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return fmt.Errorf("读取加密备份失败: %w", rerr)
		}
		if n == 0 {
			break
		}
		if n < backupEncTagSize {
			return errors.New("备份解密失败：口令错误或文件已损坏")
		}
		final := true
		if n == len(buf) {
			if _, perr := br.Peek(1); perr == nil {
				final = false
			} else if perr != io.EOF {
				return fmt.Errorf("读取加密备份失败: %w", perr)
			}
		}
		plain, oerr := gcm.Open(nil, backupChunkNonce(nonce, index), buf[:n], backupChunkAAD(index, final))
		if oerr != nil {
			return errors.New("备份解密失败：口令错误或文件已损坏")
		}
		if _, err := out.Write(plain); err != nil {
			return fmt.Errorf("写入解密备份失败: %w", err)
		}
		if final {
			break
		}
	}
	success = true
	return nil
}

func newBackupGCM(passphrase string) (cipher.AEAD, error) {
	if passphrase == "" {
		return nil, errors.New("未配置备份口令，无法加解密备份")
	}
	// 口令按原样哈希：前后空格也是口令的一部分。
	key := sha256.Sum256([]byte(passphrase))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("初始化备份加密失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化备份加密失败: %w", err)
	}
	if gcm.NonceSize() != backupEncNonceSize {
		return nil, fmt.Errorf("备份加密 nonce 长度异常: %d", gcm.NonceSize())
	}
	return gcm, nil
}

func backupChunkNonce(base []byte, index uint64) []byte {
	nonce := make([]byte, len(base))
	copy(nonce, base)
	counter := binary.BigEndian.Uint64(nonce[len(nonce)-8:]) + index
	binary.BigEndian.PutUint64(nonce[len(nonce)-8:], counter)
	return nonce
}

func backupChunkAAD(index uint64, final bool) []byte {
	aad := make([]byte, 9)
	binary.BigEndian.PutUint64(aad[:8], index)
	if final {
		aad[8] = 1
	}
	return aad
}

// isEncryptedBackupFile 只读文件头，判断是否是 GCMSENC1 格式。
func isEncryptedBackupFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(backupEncMagic))
	n, err := io.ReadFull(f, head)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return n == len(backupEncMagic) && bytes.Equal(head, []byte(backupEncMagic)), nil
}

// prepareRestoreZip 把上传/备份目录里的 .enc 解密到 workDir 下的临时 zip；
// 明文 zip 原样返回。encryptedHint 来自文件名后缀，用于给损坏的 .enc
// 更明确的提示。
func (a *App) prepareRestoreZip(src string, encryptedHint bool, workDir string) (string, error) {
	encrypted, err := isEncryptedBackupFile(src)
	if err != nil {
		return "", fmt.Errorf("读取备份文件失败: %w", err)
	}
	if !encrypted {
		if encryptedHint {
			return "", errors.New("不是有效的 GoCMS 加密备份文件（文件头不匹配）")
		}
		return src, nil
	}
	if !a.backupEncryptionEnabled() {
		return "", errors.New("备份已加密，请先配置 CMS_BACKUP_PASSPHRASE 再恢复")
	}
	dst := filepath.Join(workDir, "decrypted.zip")
	if err := decryptBackupFile(src, dst, a.cfg.BackupPassphrase); err != nil {
		return "", err
	}
	return dst, nil
}
