package cms

import (
	"bufio"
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

	"golang.org/x/crypto/pbkdf2"
)

// 加密备份文件格式（v2，当前写入格式）：
//
//	GCMSENC2 | salt(16 字节随机) | iterations(uint32 大端) | nonce(12 字节) | AES-256-GCM 密文
//
// 密钥 = PBKDF2-HMAC-SHA256(口令, salt, iterations, 32 字节)，iterations 固定 100000。
// 每个备份都用新随机盐，同一口令两次备份得到的密钥也不同，离线爆破的代价
// 是单次 SHA-256 的一万倍以上，弱口令也不至于当场被彩虹表解开。
//
// 旧版（v1，只读兼容，不再写出）：
//
//	GCMSENC1 | nonce(12 字节) | AES-256-GCM 密文，密钥 = SHA-256(口令)
//
// v1 没有盐也没有迭代，恢复老备份时按 magic 自动识别，用旧 KDF 解密。
//
// GCM 是 AEAD，标准库没有提供 cipher.Stream 形式的 GCM，所以这里按固定
// 64 KiB 分块加密：每一块的 nonce = 起始 nonce 的末 8 字节加块序号，
// AAD = 块序号 + 是否最后一块。整包仍然是「magic + 头 + 密文」，
// 但读写只占用一个分块的缓冲区，不需要把整个备份读进内存。
const (
	backupEncMagic         = "GCMSENC2"
	backupEncLegacyMagic   = "GCMSENC1"
	backupEncSaltSize      = 16
	backupEncIterations    = 100000
	backupEncNonceSize     = 12
	backupEncChunkSize     = 64 << 10
	backupEncTagSize       = 16
	backupEncHeaderSize    = len(backupEncMagic) + backupEncSaltSize + 4 + backupEncNonceSize
	backupEncMinIterations = 1000
	backupEncMaxIterations = 10_000_000
)

// backupEncryptionEnabled 表示当前进程配置了备份口令。
// 口令按原样使用，空白字符也算口令的一部分，因此不能用 TrimSpace 判断。
func (a *App) backupEncryptionEnabled() bool {
	return a.cfg.BackupPassphrase != ""
}

// encryptBackupFile 把 srcPath 流式加密到 dstPath；失败时删除未完成的 dstPath。
func encryptBackupFile(srcPath, dstPath, passphrase string) (err error) {
	// 每次备份生成新的随机盐，避免同一口令产生可复用的密钥。
	salt := make([]byte, backupEncSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("生成加密随机盐失败: %w", err)
	}
	gcm, err := newBackupGCM(passphrase, salt, backupEncIterations)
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
	header := make([]byte, 0, backupEncHeaderSize)
	header = append(header, backupEncMagic...)
	header = append(header, salt...)
	var iterBuf [4]byte
	binary.BigEndian.PutUint32(iterBuf[:], uint32(backupEncIterations))
	header = append(header, iterBuf[:]...)
	header = append(header, nonce...)
	if _, err := out.Write(header); err != nil {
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
// 在 GCM 校验阶段都会失败，返回同一句中文提示。同时兼容 v1 旧格式。
func decryptBackupFile(srcPath, dstPath, passphrase string) (err error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("打开加密备份失败: %w", err)
	}
	defer in.Close()

	// 先读 magic 判断格式，再构造对应的 GCM。
	head := make([]byte, len(backupEncMagic))
	if _, err := io.ReadFull(in, head); err != nil {
		return errors.New("加密备份文件不完整：文件头损坏")
	}
	var gcm cipher.AEAD
	var nonce []byte
	switch string(head) {
	case backupEncMagic:
		fixed := make([]byte, backupEncSaltSize+4+backupEncNonceSize)
		if _, err := io.ReadFull(in, fixed); err != nil {
			return errors.New("加密备份文件不完整：文件头损坏")
		}
		salt := fixed[:backupEncSaltSize]
		iterations := int(binary.BigEndian.Uint32(fixed[backupEncSaltSize : backupEncSaltSize+4]))
		nonce = fixed[backupEncSaltSize+4:]
		gcm, err = newBackupGCM(passphrase, salt, iterations)
		if err != nil {
			return err
		}
	case backupEncLegacyMagic:
		// 旧格式只有 nonce，没有盐和迭代次数。
		nonce = make([]byte, backupEncNonceSize)
		if _, err := io.ReadFull(in, nonce); err != nil {
			return errors.New("加密备份文件不完整：文件头损坏")
		}
		gcm, err = newLegacyBackupGCM(passphrase)
		if err != nil {
			return err
		}
	default:
		return errors.New("不是 GoCMS 加密备份文件（文件头不匹配）")
	}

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

// deriveBackupKey 用 PBKDF2-HMAC-SHA256 从口令和随机盐派生 32 字节 AES 密钥。
// 迭代次数从文件头读入，必须落在合理区间：否则伪造一个超大迭代次数就能让
// 恢复流程长时间卡住（拒绝服务）。
func deriveBackupKey(passphrase string, salt []byte, iterations int) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("未配置备份口令，无法加解密备份")
	}
	if iterations < backupEncMinIterations || iterations > backupEncMaxIterations {
		return nil, fmt.Errorf("加密备份的迭代次数异常: %d", iterations)
	}
	// 口令按原样参与派生：前后空格也是口令的一部分。
	return pbkdf2.Key([]byte(passphrase), salt, iterations, 32, sha256.New), nil
}

// newBackupGCM 用 PBKDF2 派生密钥后构造 AES-256-GCM（v2 格式）。
func newBackupGCM(passphrase string, salt []byte, iterations int) (cipher.AEAD, error) {
	key, err := deriveBackupKey(passphrase, salt, iterations)
	if err != nil {
		return nil, err
	}
	return newBackupAEAD(key)
}

// newLegacyBackupGCM 兼容 v1 旧格式：密钥直接是 SHA-256(口令)，无盐无迭代。
// 只用于解密老备份，新备份不再使用。
func newLegacyBackupGCM(passphrase string) (cipher.AEAD, error) {
	if passphrase == "" {
		return nil, errors.New("未配置备份口令，无法加解密备份")
	}
	sum := sha256.Sum256([]byte(passphrase))
	return newBackupAEAD(sum[:])
}

func newBackupAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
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

// isEncryptedBackupFile 只读文件头，判断是否是 GoCMS 加密备份（新格式或旧格式）。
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
	if n != len(backupEncMagic) {
		return false, nil
	}
	magic := string(head)
	return magic == backupEncMagic || magic == backupEncLegacyMagic, nil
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
