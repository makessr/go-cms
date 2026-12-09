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
			list, err := app.AppliedMigrations()
			if err != nil {
				log.Fatalf("读取迁移记录失败: %v", err)
			}
			fmt.Printf("schema_version=%d\n", cms.SchemaVersion)
			for _, m := range list {
				fmt.Printf("  %d %s %s\n", m.Version, m.Name, m.AppliedAt.Format(time.RFC3339))
			}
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
