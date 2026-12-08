package cms

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// backupDumpName 是 MySQL/PostgreSQL 备份包里的逻辑导出文件。
const backupDumpName = "dump.sql"

// logicalBackup 判断当前驱动是否走 SQL 逻辑备份。
func (a *App) logicalBackup() bool {
	return a.cfg.Driver == DriverMySQL || a.cfg.Driver == DriverPostgres
}

func quoteSQLIdent(name, driver string) string {
	if driver == DriverMySQL {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// writeLogicalDump 把全库数据写成 MySQL/PostgreSQL 都能直接执行的 SQL。
// 只导出数据，不导出建表语句：恢复到同版本的 GoCMS 即可（表由 migrate 创建）。
// 所有表都在同一个只读快照里读取，避免备份过程中有写入导致数据前后不一致。
func (a *App) writeLogicalDump(w io.Writer) error {
	driver := a.cfg.Driver
	tables, err := a.dumpTableOrder(driver)
	if err != nil {
		return err
	}
	idTables := a.dumpIDTables(driver)

	ctx := context.Background()
	sqlDB, err := a.db.DB()
	if err != nil {
		return fmt.Errorf("获取数据库连接池失败: %w", err)
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	defer conn.Close()
	if driver == DriverMySQL {
		if _, err := conn.ExecContext(ctx, "SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "START TRANSACTION WITH CONSISTENT SNAPSHOT"); err != nil {
			return err
		}
	} else {
		if _, err := conn.ExecContext(ctx, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
			return err
		}
	}
	defer conn.ExecContext(ctx, "ROLLBACK")

	bw := bufio.NewWriterSize(w, 64<<10)
	fmt.Fprintf(bw, "-- GoCMS 逻辑备份\n-- driver: %s\n-- created: %s\n", driver, time.Now().Format(time.RFC3339))
	if driver == DriverMySQL {
		fmt.Fprintln(bw, "SET NAMES utf8mb4;")
		fmt.Fprintln(bw, "SET FOREIGN_KEY_CHECKS=0;")
	} else {
		fmt.Fprintln(bw, "SET client_encoding = 'UTF8';")
	}
	fmt.Fprintln(bw, "START TRANSACTION;")

	if driver == DriverPostgres {
		// 一条 TRUNCATE 清空全库，避免逐表删除时的外键顺序问题。
		quoted := make([]string, 0, len(tables))
		for _, table := range tables {
			quoted = append(quoted, quoteSQLIdent(table, driver))
		}
		if len(quoted) > 0 {
			fmt.Fprintf(bw, "TRUNCATE %s CASCADE;\n", strings.Join(quoted, ", "))
		}
	} else {
		for i := len(tables) - 1; i >= 0; i-- {
			fmt.Fprintf(bw, "DELETE FROM %s;\n", quoteSQLIdent(tables[i], driver))
		}
	}

	for _, table := range tables {
		if err := writeTableRows(ctx, conn, bw, driver, table); err != nil {
			return err
		}
	}
	fmt.Fprintln(bw, "COMMIT;")

	if driver == DriverMySQL {
		fmt.Fprintln(bw, "SET FOREIGN_KEY_CHECKS=1;")
	} else {
		// 显式插入 id 后要把序列推到最大值之后，否则恢复后新数据会主键冲突。
		for _, table := range tables {
			if !idTables[table] {
				continue
			}
			q := quoteSQLIdent(table, driver)
			fmt.Fprintf(bw, "SELECT setval(pg_get_serial_sequence('%s', 'id'), COALESCE((SELECT MAX(id) FROM %s), 1), (SELECT COUNT(*) FROM %s) > 0);\n", table, q, q)
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	return nil
}

// writeTableRows 逐行输出 INSERT，单行一条，避免超大语句和包大小限制。
func writeTableRows(ctx context.Context, conn *sql.Conn, bw *bufio.Writer, driver, table string) error {
	rows, err := conn.QueryContext(ctx, "SELECT * FROM "+quoteSQLIdent(table, driver))
	if err != nil {
		return fmt.Errorf("读取表 %s 失败: %w", table, err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	if len(cols) == 0 {
		return nil
	}

	quotedCols := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = quoteSQLIdent(col, driver)
	}
	colList := strings.Join(quotedCols, ", ")
	tableName := quoteSQLIdent(table, driver)
	values := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("读取表 %s 的数据失败: %w", table, err)
		}
		literals := make([]string, len(cols))
		for i, v := range values {
			literals[i] = sqlValueLiteral(v, types[i].DatabaseTypeName(), driver)
		}
		if _, err := fmt.Fprintf(bw, "INSERT INTO %s (%s) VALUES (%s);\n", tableName, colList, strings.Join(literals, ", ")); err != nil {
			return err
		}
	}
	return rows.Err()
}

// sqlValueLiteral 把驱动返回值转成目标数据库的 SQL 字面量。
func sqlValueLiteral(v any, dbType, driver string) string {
	switch val := v.(type) {
	case nil:
		return "NULL"
	case bool:
		if driver == DriverPostgres {
			if val {
				return "TRUE"
			}
			return "FALSE"
		}
		if val {
			return "1"
		}
		return "0"
	case int:
		return strconv.FormatInt(int64(val), 10)
	case int8:
		return strconv.FormatInt(int64(val), 10)
	case int16:
		return strconv.FormatInt(int64(val), 10)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case uint:
		return strconv.FormatUint(uint64(val), 10)
	case uint8:
		return strconv.FormatUint(uint64(val), 10)
	case uint16:
		return strconv.FormatUint(uint64(val), 10)
	case uint32:
		return strconv.FormatUint(uint64(val), 10)
	case uint64:
		return strconv.FormatUint(val, 10)
	case float32:
		return strconv.FormatFloat(float64(val), 'g', -1, 32)
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64)
	case time.Time:
		return timeLiteral(val, dbType, driver)
	case []byte:
		if isBinarySQLType(dbType) {
			return hexLiteral(val, driver)
		}
		return quoteSQLString(string(val), driver)
	case string:
		return quoteSQLString(val, driver)
	default:
		return quoteSQLString(fmt.Sprint(val), driver)
	}
}

func isBinarySQLType(dbType string) bool {
	upper := strings.ToUpper(dbType)
	return strings.Contains(upper, "BLOB") || strings.Contains(upper, "BINARY") || strings.Contains(upper, "BYTEA")
}

func hexLiteral(raw []byte, driver string) string {
	if driver == DriverMySQL {
		return "X'" + strings.ToUpper(fmt.Sprintf("%x", raw)) + "'"
	}
	return `'\x` + strings.ToUpper(fmt.Sprintf("%x", raw)) + `'::bytea`
}

func timeLiteral(t time.Time, dbType, driver string) string {
	if driver == DriverMySQL && t.IsZero() {
		// MySQL 的 DATETIME 不接受公元 1 年，用允许的最小值兜底。
		return "'1000-01-01 00:00:00'"
	}
	upper := strings.ToUpper(dbType)
	if driver == DriverPostgres && (strings.Contains(upper, "TZ") || strings.Contains(upper, "WITH TIME ZONE")) {
		return "'" + t.Format("2006-01-02 15:04:05.999999-07:00") + "'"
	}
	return "'" + t.Format("2006-01-02 15:04:05.999999") + "'"
}

func quoteSQLString(s, driver string) string {
	var b strings.Builder
	if driver == DriverPostgres {
		// 统一用 E''，反斜杠、换行在标准字符串和扩展字符串下语义一致。
		b.WriteString("E'")
		for _, r := range s {
			switch r {
			case '\\':
				b.WriteString(`\\`)
			case '\'':
				b.WriteString("''")
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case 0:
				// PostgreSQL 文本列不允许 NUL，跳过。
			default:
				b.WriteRune(r)
			}
		}
		b.WriteString("'")
		return b.String()
	}
	b.WriteString("'")
	for _, r := range s {
		switch r {
		case '\'':
			b.WriteString(`\'`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case 0:
			b.WriteString(`\0`)
		case 0x1a:
			b.WriteString(`\Z`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString("'")
	return b.String()
}

// dumpTableOrder 按外键依赖返回父表在前的顺序；有环时把剩余表按名字补在最后。
func (a *App) dumpTableOrder(driver string) ([]string, error) {
	tables, err := a.db.Migrator().GetTables()
	if err != nil {
		return nil, fmt.Errorf("读取数据表列表失败: %w", err)
	}
	filtered := make([]string, 0, len(tables))
	for _, table := range tables {
		lower := strings.ToLower(table)
		if lower == "" || strings.HasPrefix(lower, "sqlite_") || lower == "schema_migrations" {
			continue
		}
		filtered = append(filtered, table)
	}
	sort.Strings(filtered)

	edges := a.foreignKeyEdges(driver)
	children := map[string][]string{}
	indegree := map[string]int{}
	for _, table := range filtered {
		indegree[table] = 0
	}
	for _, edge := range edges {
		parent, child := edge[0], edge[1]
		if parent == child {
			continue
		}
		if _, ok := indegree[parent]; !ok {
			continue
		}
		if _, ok := indegree[child]; !ok {
			continue
		}
		children[parent] = append(children[parent], child)
		indegree[child]++
	}

	ready := make([]string, 0, len(filtered))
	for _, table := range filtered {
		if indegree[table] == 0 {
			ready = append(ready, table)
		}
	}
	order := make([]string, 0, len(filtered))
	for len(ready) > 0 {
		sort.Strings(ready)
		table := ready[0]
		ready = ready[1:]
		order = append(order, table)
		for _, child := range children[table] {
			indegree[child]--
			if indegree[child] == 0 {
				ready = append(ready, child)
			}
		}
	}
	if len(order) < len(filtered) {
		seen := map[string]bool{}
		for _, table := range order {
			seen[table] = true
		}
		for _, table := range filtered {
			if !seen[table] {
				order = append(order, table)
			}
		}
	}
	return order, nil
}

// foreignKeyEdges 读取「父表 -> 子表」的外键关系。读取失败时返回空表，
// 备份仍能生成，只是表顺序退化成字母序。
func (a *App) foreignKeyEdges(driver string) [][2]string {
	var edges [][2]string
	var rows *sql.Rows
	var err error
	switch driver {
	case DriverMySQL:
		rows, err = a.db.Raw(`SELECT REFERENCED_TABLE_NAME, TABLE_NAME
			FROM information_schema.KEY_COLUMN_USAGE
			WHERE TABLE_SCHEMA = DATABASE() AND REFERENCED_TABLE_NAME IS NOT NULL`).Rows()
	case DriverPostgres:
		rows, err = a.db.Raw(`SELECT parent.relname, child.relname
			FROM pg_constraint c
			JOIN pg_class parent ON parent.oid = c.confrelid
			JOIN pg_class child ON child.oid = c.conrelid
			WHERE c.contype = 'f' AND child.relnamespace = 'public'::regnamespace`).Rows()
	default:
		return edges
	}
	if err != nil {
		logErrorf("读取外键关系失败，备份表按字母序导出: %v", err)
		return edges
	}
	defer rows.Close()
	for rows.Next() {
		var parent, child string
		if err := rows.Scan(&parent, &child); err != nil {
			continue
		}
		edges = append(edges, [2]string{parent, child})
	}
	return edges
}

func (a *App) dumpIDTables(driver string) map[string]bool {
	out := map[string]bool{}
	var rows *sql.Rows
	var err error
	switch driver {
	case DriverMySQL:
		rows, err = a.db.Raw(`SELECT TABLE_NAME FROM information_schema.COLUMNS
			WHERE TABLE_SCHEMA = DATABASE() AND COLUMN_NAME = 'id'`).Rows()
	case DriverPostgres:
		rows, err = a.db.Raw(`SELECT table_name FROM information_schema.columns
			WHERE table_schema = current_schema() AND column_name = 'id'`).Rows()
	default:
		return out
	}
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err == nil {
			out[table] = true
		}
	}
	return out
}

// restoreLogicalDump 在同一个连接上执行 dump.sql：MySQL 的会话级
// FOREIGN_KEY_CHECKS 和事务都必须落在同一连接里。
func (a *App) restoreLogicalDump(dumpPath string) error {
	raw, err := os.ReadFile(dumpPath)
	if err != nil {
		return fmt.Errorf("读取 dump.sql 失败: %w", err)
	}
	statements, err := splitSQLStatements(string(raw))
	if err != nil {
		return err
	}

	a.restoreMu.Lock()
	defer a.restoreMu.Unlock()

	sqlDB, err := a.db.DB()
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	defer conn.Close()
	defer func() {
		if a.cfg.Driver == DriverMySQL {
			_, _ = conn.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=1")
		}
	}()

	for i, stmt := range statements {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
			return fmt.Errorf("执行备份 SQL 失败（第 %d 条）: %w", i+1, err)
		}
	}
	a.invalidateSensitiveWords()
	a.cache.Bump()
	return nil
}

// splitSQLStatements 按分号切分 SQL，跳过字符串、标识符和注释里的分号。
func splitSQLStatements(input string) ([]string, error) {
	var out []string
	var b strings.Builder
	runes := []rune(input)
	inSingle, inDouble, inBacktick := false, false, false
	inLineComment, inBlockComment := false, false
	escaped := false
	at := func(i int) rune {
		if i+1 < len(runes) {
			return runes[i+1]
		}
		return 0
	}
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
				b.WriteRune(c)
			}
			continue
		}
		if inBlockComment {
			if c == '*' && at(i) == '/' {
				inBlockComment = false
				b.WriteString("*/")
				i++
			}
			continue
		}
		if inSingle {
			b.WriteRune(c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '\'' {
				if at(i) == '\'' {
					b.WriteRune('\'')
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			b.WriteRune(c)
			if c == '"' {
				if at(i) == '"' {
					b.WriteRune('"')
					i++
					continue
				}
				inDouble = false
			}
			continue
		}
		if inBacktick {
			b.WriteRune(c)
			if c == '`' {
				if at(i) == '`' {
					b.WriteRune('`')
					i++
					continue
				}
				inBacktick = false
			}
			continue
		}

		switch {
		case c == '-' && at(i) == '-':
			inLineComment = true
			b.WriteString("--")
			i++
		case c == '/' && at(i) == '*':
			inBlockComment = true
			b.WriteString("/*")
			i++
		case c == '\'':
			inSingle = true
			b.WriteRune(c)
		case c == '"':
			inDouble = true
			b.WriteRune(c)
		case c == '`':
			inBacktick = true
			b.WriteRune(c)
		case c == ';':
			stmt := strings.TrimSpace(b.String())
			if stmt != "" {
				out = append(out, stmt)
			}
			b.Reset()
		default:
			b.WriteRune(c)
		}
	}
	if inSingle || inDouble || inBacktick || inBlockComment {
		return nil, errors.New("dump.sql 不完整：字符串或注释没有闭合")
	}
	if tail := strings.TrimSpace(b.String()); tail != "" && !onlySQLComments(tail) {
		out = append(out, tail)
	}
	return out, nil
}

// onlySQLComments 判断一段文本去掉注释和空白后是否为空。
func onlySQLComments(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		return false
	}
	return true
}
