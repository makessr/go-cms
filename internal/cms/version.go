package cms

// Version 和 BuildTime 由构建脚本通过 -ldflags "-X ..." 注入；
// 直接 go run / go build 时保持 dev，便于区分开发构建。
var (
	Version   = "dev"
	BuildTime = "unknown"
)

// SchemaVersion 是数据库结构的版本号。模型有破坏性变更时手动 +1，
// 旧程序读到更高的版本号会拒绝启动，避免降级写坏数据。
const SchemaVersion = 10
