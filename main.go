package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gocms/internal/cms"
)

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
				log.Fatalf("重建搜索索引失败: %v", err)
			}
			fmt.Printf("搜索索引已重建（%s）\n", app.SearchIndexName())
			return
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("关闭时出错: %v", err)
	}
}
