package cms

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// backupCrossLock 是跨进程的备份互斥锁：同一台机器上多个 GoCMS 实例
// （例如 systemd 多副本、蓝绿部署）同时备份会写同名文件、互相覆盖。
// SQLite 单机单实例场景只靠进程内 backupMu；MySQL/PG 用会话级 advisory lock。
type backupCrossLock struct {
	release func()
}

func (l *backupCrossLock) Release() {
	if l != nil && l.release != nil {
		l.release()
	}
}

// acquireBackupLock 尝试拿跨进程锁；拿不到返回 (nil, nil)，表示别的实例在备份。
func (a *App) acquireBackupLock() (*backupCrossLock, error) {
	if a.db == nil {
		return nil, nil
	}
	sqlDB, err := a.db.DB()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	switch a.cfg.Driver {
	case "", "sqlite":
		return &backupCrossLock{}, nil
	case "mysql":
		conn, err := sqlDB.Conn(ctx)
		if err != nil {
			return nil, err
		}
		var got sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK('gocms_backup', 0)").Scan(&got); err != nil {
			conn.Close()
			return nil, err
		}
		if !got.Valid || got.Int64 != 1 {
			conn.Close()
			return nil, nil
		}
		return &backupCrossLock{release: func() {
			_, _ = conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK('gocms_backup')")
			conn.Close()
		}}, nil
	case "postgres":
		conn, err := sqlDB.Conn(ctx)
		if err != nil {
			return nil, err
		}
		var ok bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(hashtext('gocms_backup'))").Scan(&ok); err != nil {
			conn.Close()
			return nil, err
		}
		if !ok {
			conn.Close()
			return nil, nil
		}
		return &backupCrossLock{release: func() {
			_, _ = conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock(hashtext('gocms_backup'))")
			conn.Close()
		}}, nil
	default:
		return nil, errors.New("不支持的数据库类型: " + a.cfg.Driver)
	}
}
