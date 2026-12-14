package cms

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// dump/load 是跨数据库迁移（SQLite ↔ MySQL ↔ PostgreSQL，含本地 SQLite 迁往生产库）的 CLI 通道：
// dump 把全库导出成与驱动无关的 JSON，load 在另一个库上重放。
// 行数据按模型字段逐列编码，不用 map[string]any 直接扫描，避免数字、时间、
// 布尔在不同驱动之间漂移；主键与外键都原样保留。

const (
	// DumpFormat 是 dump 文件的格式标识。
	DumpFormat = "gocms-dump"
	// DumpFormatVersion 是 dump 文件本身的格式版本；格式变化时 +1。
	DumpFormatVersion = 1
	// dumpBatchSize 是导入时每批写入的行数。
	dumpBatchSize = 200
)

// ErrDBNotEmpty 表示目标库已有数据，未加 --force 时拒绝导入。
var ErrDBNotEmpty = errors.New("目标数据库不为空")

// postTagRow 对应文章与标签的多对多连接表 post_tags。
type postTagRow struct {
	PostID uint `gorm:"column:post_id;primaryKey"`
	TagID  uint `gorm:"column:tag_id;primaryKey"`
}

// TableName 指定连接表名。
func (postTagRow) TableName() string { return "post_tags" }

// questionTagRow 对应问答与论坛标签的多对多连接表 question_tags。
type questionTagRow struct {
	QuestionID uint `gorm:"column:question_id;primaryKey"`
	ForumTagID uint `gorm:"column:forum_tag_id;primaryKey"`
}

// TableName 指定连接表名。
func (questionTagRow) TableName() string { return "question_tags" }

// dumpTableSpec 描述一张要导出/导入的表；顺序即父表在前的依赖顺序，
// 与 app.go 里 AutoMigrate 的模型清单保持一致（连接表单独列出）。
// selfRefParent 非空表示该表有自引用外键（目前只有分类的 parent_id），
// 导入时先把它置空再删除，导出时父行排在子行前面。
type dumpTableSpec struct {
	table         string
	model         any
	orderBy       []string
	selfRefParent string
}

var dumpTableSpecs = []dumpTableSpec{
	{"users", &User{}, []string{"id"}, ""},
	{"sessions", &Session{}, []string{"id"}, ""},
	{"login_logs", &LoginLog{}, []string{"id"}, ""},
	{"two_factor_recovery_codes", &TwoFactorRecoveryCode{}, []string{"id"}, ""},
	{"categories", &Category{}, []string{"id"}, "parent_id"},
	{"tags", &Tag{}, []string{"id"}, ""},
	{"media", &Media{}, []string{"id"}, ""},
	{"posts", &Post{}, []string{"id"}, ""},
	{"post_tags", &postTagRow{}, []string{"post_id", "tag_id"}, ""},
	{"post_revisions", &PostRevision{}, []string{"id"}, ""},
	{"autosave_drafts", &AutosaveDraft{}, []string{"id"}, ""},
	{"comments", &Comment{}, []string{"id"}, ""},
	{"questions", &Question{}, []string{"id"}, ""},
	{"forum_tags", &ForumTag{}, []string{"id"}, ""},
	{"question_tags", &questionTagRow{}, []string{"question_id", "forum_tag_id"}, ""},
	{"answers", &Answer{}, []string{"id"}, ""},
	{"forum_comments", &ForumComment{}, []string{"id"}, ""},
	{"question_follows", &QuestionFollow{}, []string{"id"}, ""},
	{"notifications", &Notification{}, []string{"id"}, ""},
	{"messages", &Message{}, []string{"id"}, ""},
	{"reports", &Report{}, []string{"id"}, ""},
	{"notification_preferences", &NotificationPreference{}, []string{"id"}, ""},
	{"sensitive_words", &SensitiveWord{}, []string{"id"}, ""},
	{"sensitive_hits", &SensitiveHit{}, []string{"id"}, ""},
	{"message_blocks", &MessageBlock{}, []string{"id"}, ""},
	{"moderation_appeals", &ModerationAppeal{}, []string{"id"}, ""},
	{"moderation_logs", &ModerationLog{}, []string{"id"}, ""},
	{"announcements", &Announcement{}, []string{"id"}, ""},
	{"products", &Product{}, []string{"id"}, ""},
	{"orders", &Order{}, []string{"id"}, ""},
	{"order_items", &OrderItem{}, []string{"id"}, ""},
	{"cart_items", &CartItem{}, []string{"id"}, ""},
	{"coupons", &Coupon{}, []string{"id"}, ""},
	{"mail_logs", &MailLog{}, []string{"id"}, ""},
	{"email_unsubscribes", &EmailUnsubscribe{}, []string{"id"}, ""},
	{"settings", &Setting{}, []string{"key"}, ""},
	{"menu_items", &MenuItem{}, []string{"id"}, ""},
	{"schema_migrations", &SchemaMigration{}, []string{"version"}, ""},
}

// DumpTableNames 按导入顺序返回 dump 覆盖的表名，供 CLI 打印与测试使用。
func DumpTableNames() []string {
	out := make([]string, len(dumpTableSpecs))
	for i, spec := range dumpTableSpecs {
		out[i] = spec.table
	}
	return out
}

// orderClause 生成按主键排序的 ORDER BY，保证同一库多次 dump 的行的顺序一致。
func (spec dumpTableSpec) orderClause(driver string) string {
	parts := make([]string, len(spec.orderBy))
	for i, col := range spec.orderBy {
		parts[i] = quoteSQLIdent(col, driver)
	}
	return strings.Join(parts, ", ")
}

// dumpFileHeader 是 dump 文件顶层的元信息。
type dumpFileHeader struct {
	Format        string `json:"format"`
	FormatVersion int    `json:"format_version"`
	SchemaVersion int    `json:"schema_version"`
	CreatedAt     string `json:"created_at"`
}

// DumpData 把全库数据写入 w，返回每张表的行数。
// 所有表在同一个事务（同一个只读快照）里读取，避免导出过程中数据前后不一致。
func DumpData(db *gorm.DB, w io.Writer) (map[string]int, error) {
	if err := checkDumpTables(db); err != nil {
		return nil, err
	}

	bw := bufio.NewWriterSize(w, 64<<10)
	counts := make(map[string]int, len(dumpTableSpecs))
	header := dumpFileHeader{
		Format:        DumpFormat,
		FormatVersion: DumpFormatVersion,
		SchemaVersion: SchemaVersion,
		CreatedAt:     time.Now().Format(time.RFC3339),
	}
	// 头字段顺序固定：tables 单独流式写入，避免把整库数据攒在内存里。
	if _, err := fmt.Fprintf(bw, `{"format":%q,"format_version":%d,"schema_version":%d,"created_at":%q,"tables":[`,
		DumpFormat, DumpFormatVersion, SchemaVersion, header.CreatedAt); err != nil {
		return nil, fmt.Errorf("写入 dump 失败: %w", err)
	}

	ctx := context.Background()
	store := &sync.Map{}
	err := db.Transaction(func(tx *gorm.DB) error {
		driver := tx.Dialector.Name()
		for i, spec := range dumpTableSpecs {
			s, err := schema.Parse(spec.model, store, tx.NamingStrategy)
			if err != nil {
				return fmt.Errorf("解析模型 %s 失败: %w", spec.table, err)
			}
			rowsPtr := reflect.New(reflect.SliceOf(reflect.TypeOf(spec.model).Elem()))
			if err := tx.Model(spec.model).
				Order(spec.orderClause(driver)).
				Find(rowsPtr.Interface()).Error; err != nil {
				return fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
			}
			rows := rowsPtr.Elem()
			if spec.selfRefParent != "" {
				sorted, err := sortSelfRefParentFirst(s, ctx, rows, spec.selfRefParent)
				if err != nil {
					return fmt.Errorf("整理表 %s 的外键顺序失败: %w", spec.table, err)
				}
				rows = sorted
			}
			if i > 0 {
				if err := bw.WriteByte(','); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintf(bw, `{"model":%q,"rows":[`, spec.table); err != nil {
				return err
			}
			for j := 0; j < rows.Len(); j++ {
				if j > 0 {
					if err := bw.WriteByte(','); err != nil {
						return err
					}
				}
				row, err := encodeDumpRow(s, ctx, rows.Index(j))
				if err != nil {
					return fmt.Errorf("编码表 %s 第 %d 行失败: %w", spec.table, j+1, err)
				}
				if _, err := bw.Write(row); err != nil {
					return err
				}
			}
			if _, err := bw.WriteString("]}"); err != nil {
				return err
			}
			counts[spec.table] = rows.Len()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := bw.WriteString("]}\n"); err != nil {
		return nil, fmt.Errorf("写入 dump 失败: %w", err)
	}
	if err := bw.Flush(); err != nil {
		return nil, fmt.Errorf("写入 dump 失败: %w", err)
	}
	return counts, nil
}

// encodeDumpRow 按模型字段逐列编码成 JSON 对象；列名用数据库列名，
var timePtrType = reflect.TypeOf((*time.Time)(nil))

// 这样 json:"-" 的密码哈希、两步验证密钥等敏感列也不会丢。
func encodeDumpRow(s *schema.Schema, ctx context.Context, rv reflect.Value) ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	first := true
	for _, field := range s.Fields {
		// 关联字段（Author、Category 等）没有数据库列名，不写入 dump。
		if field.DBName == "" {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		key, err := json.Marshal(field.DBName)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		value, _ := field.ValueOf(ctx, rv)
		// *time.Time 的零值写成 null：MySQL 严格模式拒绝零日期，换库导入时也按“未设置”处理。
		if v := reflect.ValueOf(value); v.IsValid() && v.Type() == timePtrType && !v.IsNil() && v.Elem().Interface().(time.Time).IsZero() {
			value = nil
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("字段 %s: %w", field.DBName, err)
		}
		b.Write(raw)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

// sortSelfRefParentFirst 把自引用父子表（目前只有分类的 parent_id）的行重排成
// 父行在前：MySQL 逐行检查外键，子行排在新建的父行之前会插入失败；
// SQLite/PostgreSQL 虽然更宽松，但统一按父先子后的顺序导出最稳妥。
func sortSelfRefParentFirst(s *schema.Schema, ctx context.Context, rows reflect.Value, parentCol string) (reflect.Value, error) {
	var parentField *schema.Field
	for _, field := range s.Fields {
		if field.DBName == parentCol {
			parentField = field
			break
		}
	}
	if parentField == nil {
		return rows, fmt.Errorf("找不到自引用列 %s", parentCol)
	}
	idField := s.PrioritizedPrimaryField
	if idField == nil {
		return rows, errors.New("缺少主键，无法按外键依赖排序")
	}

	n := rows.Len()
	ids := make([]uint, n)
	for i := 0; i < n; i++ {
		value, _ := idField.ValueOf(ctx, rows.Index(i))
		id, ok := dumpValueUint(value)
		if !ok {
			return rows, fmt.Errorf("第 %d 行主键无法识别", i+1)
		}
		ids[i] = id
	}

	out := reflect.MakeSlice(rows.Type(), 0, n)
	emitted := make([]bool, n)
	emittedIDs := make(map[uint]bool, n)
	for out.Len() < n {
		progress := false
		for i := 0; i < n; i++ {
			if emitted[i] {
				continue
			}
			value, _ := parentField.ValueOf(ctx, rows.Index(i))
			if parent, ok := dumpValueUint(value); ok && !emittedIDs[parent] {
				continue
			}
			out = reflect.Append(out, rows.Index(i))
			emitted[i] = true
			emittedIDs[ids[i]] = true
			progress = true
		}
		if !progress {
			return rows, fmt.Errorf("列 %s 存在环，无法按外键依赖导出", parentCol)
		}
	}
	return out, nil
}

// dumpValueUint 把字段值（可能是指针）转成 uint；取不到或为 0 时返回 false。
func dumpValueUint(value any) (uint, bool) {
	rv := reflect.ValueOf(value)
	for rv.IsValid() && rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0, false
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return 0, false
	}
	switch rv.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := rv.Uint()
		return uint(n), n != 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := rv.Int()
		return uint(n), n != 0
	}
	return 0, false
}

// LoadData 从 r 读取 dump 并写入 db：全部表在一个事务里清空/写入，失败回滚。
// force=false 时目标库已有数据返回 ErrDBNotEmpty；force=true 时按依赖逆序清空。
func LoadData(db *gorm.DB, r io.Reader, force bool) (map[string]int, error) {
	dec := json.NewDecoder(bufio.NewReader(r))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("读取 dump 文件失败: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("不是有效的 GoCMS dump 文件：顶层不是 JSON 对象")
	}

	var header dumpFileHeader
	var counts map[string]int
	tablesDone := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("读取 dump 文件失败: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("不是有效的 GoCMS dump 文件：顶层键不是字符串")
		}
		switch key {
		case "format":
			err = dec.Decode(&header.Format)
		case "format_version":
			err = dec.Decode(&header.FormatVersion)
		case "schema_version":
			err = dec.Decode(&header.SchemaVersion)
		case "created_at":
			err = dec.Decode(&header.CreatedAt)
		case "tables":
			if err := validateDumpHeader(header); err != nil {
				return nil, err
			}
			counts, err = loadDumpTables(db, dec, force)
			if err != nil {
				return nil, err
			}
			tablesDone = true
		default:
			return nil, fmt.Errorf("dump 文件包含未知字段 %q，可能来自更高版本的程序", key)
		}
		if err != nil {
			return nil, fmt.Errorf("读取 dump 文件失败: %w", err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("dump 文件不完整: %w", err)
	}
	if !tablesDone {
		return nil, errors.New("dump 文件缺少 tables 字段")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("dump 文件末尾有多余内容")
	}
	return counts, nil
}

// validateDumpHeader 校验格式与结构版本，给出中文提示。
func validateDumpHeader(header dumpFileHeader) error {
	if header.Format != DumpFormat {
		return fmt.Errorf("不是 GoCMS dump 文件（format=%q）", header.Format)
	}
	if header.FormatVersion != DumpFormatVersion {
		return fmt.Errorf("不支持的 dump 格式版本 %d，当前程序只支持 %d；请使用相同版本的 gocms 导出/导入",
			header.FormatVersion, DumpFormatVersion)
	}
	if header.SchemaVersion > SchemaVersion {
		return fmt.Errorf("dump 的结构版本为 %d，高于当前程序支持的 %d；请先升级 gocms 再导入",
			header.SchemaVersion, SchemaVersion)
	}
	if header.SchemaVersion < SchemaVersion {
		return fmt.Errorf("dump 的结构版本为 %d，低于当前程序的 %d；请先在旧库执行 `gocms migrate` 升级，再重新 dump",
			header.SchemaVersion, SchemaVersion)
	}
	return nil
}

// loadDumpTables 在事务里清空目标库并逐表写入 dump。
func loadDumpTables(db *gorm.DB, dec *json.Decoder, force bool) (map[string]int, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("读取 dump 文件失败: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return nil, errors.New("dump 文件的 tables 不是数组")
	}

	counts := make(map[string]int, len(dumpTableSpecs))
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := checkTargetTables(tx); err != nil {
			return err
		}
		if err := prepareTargetTables(tx, force); err != nil {
			return err
		}
		store := &sync.Map{}
		idx := 0
		for dec.More() {
			if idx >= len(dumpTableSpecs) {
				return errors.New("dump 文件的表数量多于当前程序支持的清单，可能来自更高版本")
			}
			spec := dumpTableSpecs[idx]
			n, err := loadDumpTable(tx, dec, spec, store)
			if err != nil {
				return err
			}
			counts[spec.table] = n
			idx++
		}
		if idx != len(dumpTableSpecs) {
			return fmt.Errorf("dump 文件缺少表 %s（应与当前程序版本一致）", dumpTableSpecs[idx].table)
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("dump 文件不完整: %w", err)
		}
		// 落库后核对行数，发现被触发器/约束吞掉的行立即回滚。
		for _, spec := range dumpTableSpecs {
			var got int64
			if err := tx.Model(spec.model).Count(&got).Error; err != nil {
				return fmt.Errorf("核对表 %s 行数失败: %w", spec.table, err)
			}
			if got != int64(counts[spec.table]) {
				return fmt.Errorf("表 %s 写入后行数为 %d，期望 %d", spec.table, got, counts[spec.table])
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// MySQL/PostgreSQL 显式写入主键后要修自增序列，失败只告警。
	warnSequenceFix(db, counts)
	return counts, nil
}

// checkTargetTables 确认目标库已经迁移过，缺表时提示先 migrate。
func checkTargetTables(tx *gorm.DB) error {
	for _, spec := range dumpTableSpecs {
		if !tx.Migrator().HasTable(spec.table) {
			return fmt.Errorf("目标数据库缺少表 %s，请先执行 `gocms migrate`", spec.table)
		}
	}
	return nil
}

// prepareTargetTables 在目标库非空时拒绝或清空（force），并打开本事务需要的外键开关。
func prepareTargetTables(tx *gorm.DB, force bool) error {
	var nonEmpty []string
	for _, spec := range dumpTableSpecs {
		var n int64
		if err := tx.Model(spec.model).Count(&n).Error; err != nil {
			return fmt.Errorf("统计表 %s 行数失败: %w", spec.table, err)
		}
		if n > 0 {
			nonEmpty = append(nonEmpty, fmt.Sprintf("%s(%d)", spec.table, n))
		}
	}
	if len(nonEmpty) > 0 && !force {
		shown := nonEmpty
		if len(shown) > 6 {
			shown = shown[:6]
		}
		suffix := ""
		if len(nonEmpty) > len(shown) {
			suffix = " 等"
		}
		return fmt.Errorf("%w：%s%s 已有数据，导入会清空并覆盖；确认后加 --force 再执行",
			ErrDBNotEmpty, strings.Join(shown, "、"), suffix)
	}

	driver := tx.Dialector.Name()
	if driver == DriverSQLite {
		// SQLite 的外键检查默认是语句级立即检查，延迟到提交再校验，
		// 这样多行插入的批次顺序不会影响结果。
		if err := tx.Exec("PRAGMA defer_foreign_keys = ON").Error; err != nil {
			return fmt.Errorf("设置 SQLite 外键延迟检查失败: %w", err)
		}
	}

	// 自引用外键（目前只有分类的 parent_id）先把父级置空再整表删除，
	// 避免自引用行在不同数据库上的删除顺序差异。
	for _, spec := range dumpTableSpecs {
		if spec.selfRefParent == "" {
			continue
		}
		stmt := fmt.Sprintf("UPDATE %s SET %s = NULL",
			quoteSQLIdent(spec.table, driver), quoteSQLIdent(spec.selfRefParent, driver))
		if err := tx.Exec(stmt).Error; err != nil {
			return fmt.Errorf("清空表 %s 的自引用关联失败: %w", spec.table, err)
		}
	}

	for i := len(dumpTableSpecs) - 1; i >= 0; i-- {
		table := dumpTableSpecs[i].table
		if err := tx.Exec("DELETE FROM " + quoteSQLIdent(table, driver)).Error; err != nil {
			return fmt.Errorf("清空表 %s 失败: %w", table, err)
		}
	}
	return nil
}

// loadDumpTable 读取 dump 里的一张表并分批写入，返回行数。
func loadDumpTable(tx *gorm.DB, dec *json.Decoder, spec dumpTableSpec, store *sync.Map) (int, error) {
	s, err := schema.Parse(spec.model, store, tx.NamingStrategy)
	if err != nil {
		return 0, fmt.Errorf("解析模型 %s 失败: %w", spec.table, err)
	}
	tok, err := dec.Token()
	if err != nil {
		return 0, fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return 0, fmt.Errorf("dump 文件的表 %s 不是 JSON 对象", spec.table)
	}

	sliceType := reflect.SliceOf(reflect.TypeOf(spec.model).Elem())
	batch := reflect.MakeSlice(sliceType, 0, dumpBatchSize)
	inserted := 0
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		if err := tx.CreateInBatches(batch.Interface(), dumpBatchSize).Error; err != nil {
			return fmt.Errorf("写入表 %s 失败: %w", spec.table, err)
		}
		inserted += batch.Len()
		batch = reflect.MakeSlice(sliceType, 0, dumpBatchSize)
		return nil
	}

	modelSeen, rowsSeen := false, false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return 0, fmt.Errorf("dump 文件的表 %s 含非法键", spec.table)
		}
		switch key {
		case "model":
			var name string
			if err := dec.Decode(&name); err != nil {
				return 0, fmt.Errorf("读取表 %s 的 model 字段失败: %w", spec.table, err)
			}
			if name != spec.table {
				return 0, fmt.Errorf("dump 表顺序不匹配：期望 %s，文件里是 %s", spec.table, name)
			}
			modelSeen = true
		case "rows":
			if !modelSeen {
				return 0, fmt.Errorf("dump 文件的表 %s 缺少 model 字段", spec.table)
			}
			tok, err := dec.Token()
			if err != nil {
				return 0, fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
			}
			if delim, ok := tok.(json.Delim); !ok || delim != '[' {
				return 0, fmt.Errorf("dump 文件的表 %s 的 rows 不是数组", spec.table)
			}
			rowNo := 0
			for dec.More() {
				var raw map[string]json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return 0, fmt.Errorf("解析表 %s 第 %d 行失败: %w", spec.table, rowNo+1, err)
				}
				row, err := decodeDumpRow(s, raw)
				if err != nil {
					return 0, fmt.Errorf("解析表 %s 第 %d 行失败: %w", spec.table, rowNo+1, err)
				}
				batch = reflect.Append(batch, row)
				rowNo++
				if batch.Len() >= dumpBatchSize {
					if err := flush(); err != nil {
						return 0, err
					}
				}
			}
			if _, err := dec.Token(); err != nil {
				return 0, fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
			}
			rowsSeen = true
		default:
			return 0, fmt.Errorf("dump 文件的表 %s 含未知字段 %q", spec.table, key)
		}
	}
	if _, err := dec.Token(); err != nil {
		return 0, fmt.Errorf("读取表 %s 失败: %w", spec.table, err)
	}
	if err := flush(); err != nil {
		return 0, err
	}
	if !rowsSeen {
		return 0, fmt.Errorf("dump 文件的表 %s 缺少 rows 字段", spec.table)
	}
	return inserted, nil
}

// decodeDumpRow 把一行的列值还原成具体模型类型；未知/缺失字段说明版本不匹配。
func decodeDumpRow(s *schema.Schema, raw map[string]json.RawMessage) (reflect.Value, error) {
	rv := reflect.New(s.ModelType).Elem()
	known := make(map[string]bool, len(s.Fields))
	ctx := context.Background()
	for _, field := range s.Fields {
		// 关联字段没有数据库列名，不参与解码。
		if field.DBName == "" {
			continue
		}
		known[field.DBName] = true
		rawValue, ok := raw[field.DBName]
		if !ok {
			return rv, fmt.Errorf("表 %s 缺少字段 %q（dump 与当前程序版本不匹配）", s.Table, field.DBName)
		}
		holder := reflect.New(field.FieldType)
		if err := json.Unmarshal(rawValue, holder.Interface()); err != nil {
			return rv, fmt.Errorf("表 %s 字段 %q 解析失败: %w", s.Table, field.DBName, err)
		}
		cell := holder.Elem()
		// 旧 dump 可能把未设置的 *time.Time 写成零日期；MySQL 严格模式无法写入，这里归为 nil。
		if cell.Type() == timePtrType && !cell.IsNil() && cell.Elem().Interface().(time.Time).IsZero() {
			cell = reflect.Zero(timePtrType)
		}
		if err := field.Set(ctx, rv, cell.Interface()); err != nil {
			return rv, fmt.Errorf("表 %s 字段 %q 赋值失败: %w", s.Table, field.DBName, err)
		}
	}
	for col := range raw {
		// 兼容修复前导出的 dump：当时关联字段被写成 "" 键，忽略它。
		if col == "" {
			continue
		}
		if !known[col] {
			return rv, fmt.Errorf("表 %s 含未知字段 %q（dump 与当前程序版本不匹配）", s.Table, col)
		}
	}
	return rv, nil
}

// checkDumpTables 对比清单与数据库实际表，缺表直接报错，避免导出残缺数据。
func checkDumpTables(db *gorm.DB) error {
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return fmt.Errorf("读取数据表列表失败: %w", err)
	}
	existing := make(map[string]bool, len(tables))
	for _, table := range tables {
		existing[strings.ToLower(table)] = true
	}
	var missing []string
	for _, spec := range dumpTableSpecs {
		if !existing[spec.table] {
			missing = append(missing, spec.table)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("数据库缺少表 %s，请先执行 `gocms migrate`", strings.Join(missing, "、"))
	}
	return nil
}

// warnSequenceFix 修正 MySQL/PostgreSQL 的自增序列；失败只告警。
func warnSequenceFix(db *gorm.DB, counts map[string]int) {
	driver := db.Dialector.Name()
	if driver != DriverMySQL && driver != DriverPostgres {
		return
	}
	store := &sync.Map{}
	for _, spec := range dumpTableSpecs {
		s, err := schema.Parse(spec.model, store, db.NamingStrategy)
		if err != nil {
			continue
		}
		hasAutoID := false
		for _, field := range s.Fields {
			if field.PrimaryKey && field.AutoIncrement {
				hasAutoID = true
				break
			}
		}
		if !hasAutoID {
			continue
		}
		table := quoteSQLIdent(spec.table, driver)
		switch driver {
		case DriverMySQL:
			var maxID sql.NullInt64
			if err := db.Raw("SELECT MAX(id) FROM " + table).Scan(&maxID).Error; err != nil {
				logErrorf("读取表 %s 的最大 id 失败，跳过自增修正: %v", spec.table, err)
				continue
			}
			next := int64(1)
			if maxID.Valid && maxID.Int64 >= 0 {
				next = maxID.Int64 + 1
			}
			if err := db.Exec(fmt.Sprintf("ALTER TABLE %s AUTO_INCREMENT = %d", table, next)).Error; err != nil {
				logErrorf("修正表 %s 的 AUTO_INCREMENT 失败（忽略）: %v", spec.table, err)
			}
		case DriverPostgres:
			q := fmt.Sprintf(
				"SELECT setval(pg_get_serial_sequence('%s', 'id'), GREATEST(COALESCE((SELECT MAX(id) FROM %s), 1), 1), COALESCE((SELECT MAX(id) FROM %s), 0) > 0)",
				spec.table, table, table)
			if err := db.Exec(q).Error; err != nil {
				logErrorf("修正表 %s 的序列失败（忽略）: %v", spec.table, err)
			}
		}
	}
}
