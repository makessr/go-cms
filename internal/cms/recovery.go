package cms

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"gorm.io/gorm"
)

const recoveryCodeCount = 10

// recoveryCodeBytes 每次生成 5 字节随机数，Base32 后正好 8 位，
// 展示时折成 XXXX-XXXX，方便抄写。
const recoveryCodeBytes = 5

// newRecoveryCodes 生成一批恢复码明文，调用方负责只展示一次、入库只存哈希。
func newRecoveryCodes(n int) ([]string, error) {
	codes := make([]string, 0, n)
	for i := 0; i < n; i++ {
		raw := make([]byte, recoveryCodeBytes)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		codes = append(codes, totpEncoding.EncodeToString(raw))
	}
	return codes, nil
}

// formatRecoveryCode 把 8 位码折成 XXXX-XXXX。
func formatRecoveryCode(code string) string {
	code = normalizeRecoveryCode(code)
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// normalizeRecoveryCode 统一大小写并去掉分隔符，输入容错用。
func normalizeRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// hashRecoveryCode 恢复码与密码一样不落明文。
func hashRecoveryCode(code string) string {
	sum := sha256.Sum256([]byte(normalizeRecoveryCode(code)))
	return hex.EncodeToString(sum[:])
}

// consumeRecoveryCode 校验恢复码并标记已用；条件更新保证同一码只能成功一次。
func (a *App) consumeRecoveryCode(userID uint, code string) (bool, error) {
	if len(normalizeRecoveryCode(code)) != 8 {
		return false, nil
	}
	res := a.db.Model(&TwoFactorRecoveryCode{}).
		Where("user_id = ? AND code_hash = ? AND used_at IS NULL", userID, hashRecoveryCode(code)).
		Update("used_at", time.Now())
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// recoveryCodesRemaining 返回未使用的恢复码数量。
func (a *App) recoveryCodesRemaining(userID uint) int64 {
	var n int64
	a.db.Model(&TwoFactorRecoveryCode{}).Where("user_id = ? AND used_at IS NULL", userID).Count(&n)
	return n
}

// replaceRecoveryCodes 用新的一批码替换旧码（旧的立即作废）。
func (a *App) replaceRecoveryCodes(userID uint) ([]string, error) {
	codes, err := newRecoveryCodes(recoveryCodeCount)
	if err != nil {
		return nil, err
	}
	err = a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&TwoFactorRecoveryCode{}).Error; err != nil {
			return err
		}
		for _, code := range codes {
			if err := tx.Create(&TwoFactorRecoveryCode{UserID: userID, CodeHash: hashRecoveryCode(code)}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// clearRecoveryCodes 开启关闭两步验证时一起清空，避免残留可用凭据。
func (a *App) clearRecoveryCodes(userID uint) error {
	return a.db.Where("user_id = ?", userID).Delete(&TwoFactorRecoveryCode{}).Error
}
