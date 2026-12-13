package cms

import (
	"strconv"
	"testing"
)

func TestSchemaMigrationsRecorded(t *testing.T) {
	a := newTestApp(t)

	list, err := a.AppliedMigrations()
	if err != nil {
		t.Fatalf("读取迁移记录失败: %v", err)
	}
	if len(list) != len(schemaSteps) {
		t.Fatalf("迁移记录数 = %d，期望 %d", len(list), len(schemaSteps))
	}
	for i, m := range list {
		if m.Version != schemaSteps[i].Version {
			t.Fatalf("第 %d 条版本 = %d，期望 %d", i, m.Version, schemaSteps[i].Version)
		}
		if m.Name != schemaSteps[i].Name {
			t.Fatalf("版本 %d 名称 = %q，期望 %q", m.Version, m.Name, schemaSteps[i].Name)
		}
	}

	if !schemaStepsAreOrdered() {
		t.Fatal("schemaSteps 版本号未按升序排列")
	}
	if last := schemaSteps[len(schemaSteps)-1]; last.Version != SchemaVersion {
		t.Fatalf("最后一步迁移版本 = %d，与 SchemaVersion %d 不一致", last.Version, SchemaVersion)
	}

	var row Setting
	if err := a.db.Where(&Setting{Key: "schema_version"}).First(&row).Error; err != nil {
		t.Fatalf("读取 schema_version 失败: %v", err)
	}
	if row.Value != strconv.Itoa(SchemaVersion) {
		t.Fatalf("schema_version = %q，期望 %d", row.Value, SchemaVersion)
	}
}

func TestSchemaMigrationsIdempotent(t *testing.T) {
	a := newTestApp(t)
	first, err := a.AppliedMigrations()
	if err != nil {
		t.Fatalf("读取迁移记录失败: %v", err)
	}
	if err := a.migrate(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	second, err := a.AppliedMigrations()
	if err != nil {
		t.Fatalf("读取迁移记录失败: %v", err)
	}
	if len(first) != len(second) {
		t.Fatalf("重复迁移后记录数 %d → %d，不应增加", len(first), len(second))
	}
}

func TestSchemaMigrationsSeedsLegacyDatabase(t *testing.T) {
	a := newTestApp(t)

	// 模拟老库：没有 ledger，只有 settings.schema_version=2。
	if err := a.db.Migrator().DropTable(&SchemaMigration{}); err != nil {
		t.Fatalf("删除迁移表失败: %v", err)
	}
	if err := a.saveSettings(map[string]string{"schema_version": "2"}); err != nil {
		t.Fatalf("写入旧版本号失败: %v", err)
	}

	if err := a.migrate(); err != nil {
		t.Fatalf("老库迁移失败: %v", err)
	}
	list, err := a.AppliedMigrations()
	if err != nil {
		t.Fatalf("读取迁移记录失败: %v", err)
	}
	if len(list) != len(schemaSteps) {
		t.Fatalf("老库补登记后记录数 = %d，期望 %d", len(list), len(schemaSteps))
	}
}
