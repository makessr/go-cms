package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gocms/internal/cms"
)

// printUsage 打印命令行用法。未知命令时不会启动 Web 服务。
func printUsage() {
	fmt.Fprintln(os.Stderr, `GoCMS 用法:
  gocms             启动 Web 服务（默认）
  gocms version     显示版本与构建时间
  gocms migrate     应用数据库迁移并打印迁移台账
  gocms reindex     重建搜索索引
  gocms reindex-search  全量重建外部搜索（Meilisearch）索引（需先启用并配置）
  gocms dump        导出全库数据（默认 gocms-data.json，-o - 输出到 stdout）
  gocms load 文件   导入 dump（换库用；目标库非空时需 --force 覆盖）
  gocms help        显示本帮助

dump 文件包含用户密码哈希、邮箱等敏感数据，权限为 0600；请勿提交到版本库或外传。
换库步骤见 docs/DEPLOY.md「换数据库（dump/load）」。`)
}

// dumpUsage 打印 dump 子命令的用法。
func dumpUsage() {
	fmt.Fprintln(os.Stderr, `用法: gocms dump [-o 文件]
  -o 文件   输出路径，默认 gocms-data.json；-o - 表示写到 stdout`)
}

// loadUsage 打印 load 子命令的用法。
func loadUsage() {
	fmt.Fprintln(os.Stderr, `用法: gocms load <dump文件> [--force]
  --force   目标库已有数据时清空并覆盖（危险，操作前请先备份）`)
}

// parseDumpArgs 解析 dump 的参数，返回输出路径；ok=false 表示已打印帮助无需继续。
func parseDumpArgs(args []string) (out string, ok bool) {
	out = "gocms-data.json"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-o":
			i++
			if i >= len(args) {
				fmt.Fprintln(os.Stderr, "-o 需要一个文件路径（-o - 表示输出到 stdout）")
				dumpUsage()
				os.Exit(1)
			}
			out = args[i]
		case "-h", "--help":
			dumpUsage()
			return "", false
		default:
			fmt.Fprintf(os.Stderr, "未知参数: %s\n\n", args[i])
			dumpUsage()
			os.Exit(1)
		}
	}
	return out, true
}

// parseLoadArgs 解析 load 的文件与 --force；ok=false 表示已打印帮助无需继续。
func parseLoadArgs(args []string) (path string, force, ok bool) {
	for _, a := range args {
		switch {
		case a == "--force":
			force = true
		case a == "-h" || a == "--help":
			loadUsage()
			return "", false, false
		case strings.HasPrefix(a, "-") && a != "-":
			fmt.Fprintf(os.Stderr, "未知参数: %s\n\n", a)
			loadUsage()
			os.Exit(1)
		default:
			if path != "" {
				fmt.Fprintln(os.Stderr, "只能指定一个 dump 文件")
				loadUsage()
				os.Exit(1)
			}
			path = a
		}
	}
	if path == "" {
		fmt.Fprintln(os.Stderr, "缺少 dump 文件")
		loadUsage()
		os.Exit(1)
	}
	return path, force, true
}

// exitNotInstalled 在数据库尚未配置时给出可操作的提示，而不是空指针崩溃。
func exitNotInstalled() {
	fmt.Fprintln(os.Stderr, "数据库尚未配置：没有找到 config.json，也没有设置 CMS_DB_DRIVER。请先启动 gocms 完成安装，或通过环境变量指定数据库。")
	os.Exit(1)
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-version", "--version":
			fmt.Printf("GoCMS %s\nbuilt: %s\n", cms.Version, cms.BuildTime)
			return
		case "help", "-h", "--help":
			printUsage()
			return
		case "migrate":
			cfg := cms.LoadConfig()
			app, err := cms.New(cfg)
			if err != nil {
				log.Fatalf("迁移失败: %v", err)
			}
			if !app.Installed() {
				exitNotInstalled()
			}
			list, err := app.AppliedMigrations()
			if err != nil {
				log.Fatalf("读取迁移记录失败: %v", err)
			}
			fmt.Printf("schema_version=%d\n", cms.SchemaVersion)
			fmt.Printf("search_index=%s\n", app.SearchIndexName())
			for _, m := range list {
				fmt.Printf("  %d %s %s\n", m.Version, m.Name, m.AppliedAt.Format(time.RFC3339))
			}
			return
		case "reindex":
			cfg := cms.LoadConfig()
			app, err := cms.New(cfg)
			if err != nil {
				log.Fatalf("重建搜索索引失败: %v", err)
			}
			if !app.Installed() {
				exitNotInstalled()
			}
			if err := app.RebuildSearchIndex(); err != nil {
				// MySQL/PostgreSQL 没有 FTS5，搜索走 LIKE：属于无需重建，不是失败，退出码保持 0。
				if strings.Contains(err.Error(), "无需重建") {
					fmt.Fprintln(os.Stderr, err.Error())
					return
				}
				log.Fatalf("重建搜索索引失败: %v", err)
			}
			fmt.Printf("搜索索引已重建（%s）\n", app.SearchIndexName())
			return
		case "reindex-search":
			cfg := cms.LoadConfig()
			app, err := cms.New(cfg)
			if err != nil {
				log.Fatalf("重建外部搜索索引失败: %v", err)
			}
			if !app.Installed() {
				exitNotInstalled()
			}
			res, err := app.ReindexMeiliSearch(context.Background())
			if err != nil {
				fmt.Fprintf(os.Stderr, "重建外部搜索索引失败: %v\n", err)
				fmt.Fprintln(os.Stderr, "提示：请先在后台「设置 → 搜索」启用 Meilisearch、填写服务地址并保存，再执行本命令；也可在设置页点「重建搜索索引」。")
				os.Exit(1)
			}
			fmt.Printf("Meilisearch 索引已重建：文章 %d 篇，问答 %d 条\n", res.Posts, res.Questions)
			return
		case "dump":
			out, ok := parseDumpArgs(os.Args[2:])
			if !ok {
				return
			}
			cfg := cms.LoadConfig()
			app, err := cms.New(cfg)
			if err != nil {
				log.Fatalf("导出失败: %v", err)
			}
			if !app.Installed() {
				exitNotInstalled()
			}
			var w io.Writer
			if out == "-" {
				w = os.Stdout
			} else {
				f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
				if err != nil {
					log.Fatalf("创建导出文件失败: %v", err)
				}
				defer f.Close()
				// 目标文件已存在时 OpenFile 不会收紧权限，显式改成 0600（Windows 忽略）。
				if err := os.Chmod(out, 0o600); err != nil {
					log.Printf("警告：无法把 %s 权限设为 0600: %v", out, err)
				}
				w = f
			}
			counts, err := cms.DumpData(app.DB(), w)
			if err != nil {
				log.Fatalf("导出失败: %v", err)
			}
			rows := 0
			for _, n := range counts {
				rows += n
			}
			fmt.Fprintf(os.Stderr, "已导出 %d 张表、共 %d 行 → %s\n", len(counts), rows, out)
			fmt.Fprintln(os.Stderr, "提示：dump 含密码哈希与邮箱，请勿提交到版本库或外传。")
			return
		case "load":
			path, force, ok := parseLoadArgs(os.Args[2:])
			if !ok {
				return
			}
			cfg := cms.LoadConfig()
			app, err := cms.New(cfg)
			if err != nil {
				log.Fatalf("导入失败: %v", err)
			}
			if !app.Installed() {
				exitNotInstalled()
			}
			f, err := os.Open(path)
			if err != nil {
				log.Fatalf("打开 dump 文件失败: %v", err)
			}
			defer f.Close()
			counts, err := cms.LoadData(app.DB(), f, force)
			if errors.Is(err, cms.ErrDBNotEmpty) {
				fmt.Fprintln(os.Stderr, err.Error())
				os.Exit(2)
			}
			if err != nil {
				log.Fatalf("导入失败（已回滚，目标库未改变）: %v", err)
			}
			rows := 0
			for _, name := range cms.DumpTableNames() {
				n := counts[name]
				rows += n
				fmt.Printf("%-28s %d\n", name, n)
			}
			fmt.Printf("共 %d 张表、%d 行；必要时执行 `gocms migrate` 校验、`gocms reindex` 重建索引。\n", len(counts), rows)
			return
		default:
			fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", os.Args[1])
			printUsage()
			os.Exit(1)
		}
	}
	cfg := cms.LoadConfig()

	log.Printf("GoCMS %s（构建于 %s）", cms.Version, cms.BuildTime)

	app, err := cms.New(cfg)
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.Router(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		host := cfg.Addr
		if strings.HasPrefix(host, ":") {
			host = "localhost" + host
		}
		log.Printf("CMS 已启动: http://%s", host)
		if app.Installed() {
			log.Printf("管理后台:   http://%s/admin", host)
		} else {
			log.Printf("尚未安装:   http://%s/install", host)
		}
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务启动失败: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit

	log.Println("正在关闭服务...")
	app.FlushViews()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("关闭时出错: %v", err)
	}
}
