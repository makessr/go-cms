package cms

import (
	"os"
	"testing"
)

func TestAcquireBackupLockSQLiteNoop(t *testing.T) {
	a := newTestApp(t)
	first, err := a.acquireBackupLock()
	if err != nil {
		t.Fatalf("SQLite 获取锁失败: %v", err)
	}
	if first == nil {
		t.Fatal("SQLite 不应返回 nil 锁")
	}
	second, err := a.acquireBackupLock()
	if err != nil {
		t.Fatalf("SQLite 第二次获取锁失败: %v", err)
	}
	if second == nil {
		t.Fatal("SQLite 第二次也应拿到锁（单机单实例由进程内锁保证）")
	}
	second.Release()
	first.Release()
}

func TestAcquireBackupLockCrossProcess(t *testing.T) {
	cases := []struct {
		driver string
		env    string
	}{
		{"mysql", "CMS_TEST_MYSQL_DSN"},
		{"postgres", "CMS_TEST_PG_DSN"},
	}
	for _, tc := range cases {
		dsn := os.Getenv(tc.env)
		if dsn == "" {
			continue
		}
		t.Run(tc.driver, func(t *testing.T) {
			a := newDialectApp(t, tc.driver, dsn)

			first, err := a.acquireBackupLock()
			if err != nil {
				t.Fatalf("第一次获取锁失败: %v", err)
			}
			if first == nil {
				t.Fatal("第一次应拿到锁")
			}

			second, err := a.acquireBackupLock()
			if err != nil {
				t.Fatalf("第二次获取锁出错: %v", err)
			}
			if second != nil {
				second.Release()
				t.Fatal("同一实例第二次不应拿到锁")
			}

			first.Release()
			again, err := a.acquireBackupLock()
			if err != nil {
				t.Fatalf("释放后获取锁失败: %v", err)
			}
			if again == nil {
				t.Fatal("释放后应能重新拿到锁")
			}
			again.Release()
		})
	}
}
