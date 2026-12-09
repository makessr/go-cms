package cms

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// 搜索索引：SQLite 上用 FTS5 建倒排索引，分词器用 trigram（3 字滑窗），
// 因此「对象存储」这类 3 字以上的中文子串能走索引；少于 3 个字或含空白的
// 查询仍回退 LIKE，与旧行为保持一致。MySQL / PostgreSQL 没有跨方言的等效
// 实现，继续用 LIKE，索引表只在 SQLite 上创建。
const (
	ftsMinRunes = 3
	postFTS     = "post_fts"
	questionFTS = "question_fts"
)

type ftsIndexSpec struct {
	Table   string
	Source  string
	Columns string
}

var ftsIndexes = []ftsIndexSpec{
	{Table: postFTS, Source: "posts", Columns: "title, content"},
	{Table: questionFTS, Source: "questions", Columns: "title, content"},
}

// sqliteSearch 表示当前数据库能用 FTS5 索引（driver 为空按 SQLite 处理）。
func (a *App) sqliteSearch() bool {
	return a.cfg.Driver == "" || a.cfg.Driver == DriverSQLite
}

// SearchIndexName 供 `gocms migrate` 与排查输出。
func (a *App) SearchIndexName() string {
	if a.sqliteSearch() {
		return "fts5(trigram)"
	}
	return "like"
}

// ensureSearchIndex 建 FTS 表与同步触发器；触发器缺失（例如 AutoMigrate 重建
// 表时把触发器丢掉）就重建索引补回来。每次启动调用，幂等且只有一条查询开销。
func (a *App) ensureSearchIndex() error {
	if !a.sqliteSearch() {
		return nil
	}
	for _, spec := range ftsIndexes {
		lost, err := a.searchTriggersLost(spec)
		if err != nil {
			return err
		}
		create := fmt.Sprintf(
			`CREATE VIRTUAL TABLE IF NOT EXISTS %s USING fts5(%s, content='%s', content_rowid='id', tokenize='trigram')`,
			spec.Table, spec.Columns, spec.Source)
		if err := a.db.Exec(create).Error; err != nil {
			return fmt.Errorf("创建搜索索引失败（%s）: %w", spec.Table, err)
		}
		for _, stmt := range ftsTriggerStatements(spec) {
			if err := a.db.Exec(stmt).Error; err != nil {
				return fmt.Errorf("创建搜索索引触发器失败（%s）: %w", spec.Table, err)
			}
		}
		if lost {
			if err := a.rebuildSearchIndexTable(spec); err != nil {
				return err
			}
		}
	}
	return nil
}

// RebuildSearchIndex 强制重建全部索引，供 `gocms reindex` 使用
// （例如手工改过库、或从旧备份恢复后想确保索引与文章一致）。
func (a *App) RebuildSearchIndex() error {
	if !a.sqliteSearch() {
		return fmt.Errorf("当前数据库（%s）不支持 FTS5 索引，搜索使用 LIKE，无需重建", fallback(a.cfg.Driver, DriverSQLite))
	}
	if err := a.ensureSearchIndex(); err != nil {
		return err
	}
	for _, spec := range ftsIndexes {
		if err := a.rebuildSearchIndexTable(spec); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) rebuildSearchIndexTable(spec ftsIndexSpec) error {
	if err := a.db.Exec(fmt.Sprintf(`INSERT INTO %s(%s) VALUES ('rebuild')`, spec.Table, spec.Table)).Error; err != nil {
		return fmt.Errorf("重建搜索索引失败（%s）: %w", spec.Table, err)
	}
	return nil
}

// searchTriggersLost 判断三只同步触发器是否齐全；不齐全时索引可能已经
// 和源表脱节，调用方建完触发器后要重建一次索引。
func (a *App) searchTriggersLost(spec ftsIndexSpec) (bool, error) {
	names := make([]string, 0, 3)
	for _, suffix := range []string{"_ai", "_au", "_ad"} {
		names = append(names, spec.Table+suffix)
	}
	var found int64
	err := a.db.Raw(`SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name IN (?, ?, ?)`,
		names[0], names[1], names[2]).Scan(&found).Error
	if err != nil {
		return false, fmt.Errorf("检查搜索索引触发器失败（%s）: %w", spec.Table, err)
	}
	return found < int64(len(names)), nil
}

func ftsTriggerStatements(spec ftsIndexSpec) []string {
	cols := strings.Split(spec.Columns, ",")
	newVals := make([]string, len(cols))
	oldVals := make([]string, len(cols))
	for i, col := range cols {
		col = strings.TrimSpace(col)
		newVals[i] = "new." + col
		oldVals[i] = "old." + col
	}
	name := spec.Table
	return []string{
		fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_ai AFTER INSERT ON %[2]s BEGIN INSERT INTO %[1]s(rowid, %[3]s) VALUES (new.id, %[4]s); END`,
			name, spec.Source, spec.Columns, strings.Join(newVals, ", ")),
		fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_au AFTER UPDATE ON %[2]s BEGIN INSERT INTO %[1]s(%[1]s, rowid, %[3]s) VALUES ('delete', old.id, %[4]s); INSERT INTO %[1]s(rowid, %[3]s) VALUES (new.id, %[5]s); END`,
			name, spec.Source, spec.Columns, strings.Join(oldVals, ", "), strings.Join(newVals, ", ")),
		fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_ad AFTER DELETE ON %[2]s BEGIN INSERT INTO %[1]s(%[1]s, rowid, %[3]s) VALUES ('delete', old.id, %[4]s); END`,
			name, spec.Source, spec.Columns, strings.Join(oldVals, ", ")),
	}
}

// ftsMatchCondition 生成可拼进 WHERE 的 FTS 子查询条件与参数；ok=false 时
// 调用方应回退 LIKE（非 SQLite、少于 3 个字、或带空白——与 LIKE 整串匹配
// 语义一致，避免把多词查询拆成 AND 后命中变多）。
func (a *App) ftsMatchCondition(ftsTable, q string) (string, string, bool) {
	if !a.sqliteSearch() || utf8.RuneCountInString(q) < ftsMinRunes {
		return "", "", false
	}
	if strings.ContainsAny(q, " \t\r\n") {
		return "", "", false
	}
	return fmt.Sprintf("id IN (SELECT rowid FROM %s WHERE %s MATCH ?)", ftsTable, ftsTable), ftsPhrase(q), true
}

// ftsPhrase 把用户输入包成 FTS5 短语查询，避免 * " ^ : 等语法字符被解释。
func ftsPhrase(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}
