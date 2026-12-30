// LowEndTalk_Bot：扫描 LowEndTalk Offers 区新帖，AI 提取中文线报并推送 Telegram。
//
// 用法：
//
//	lowendtalk_bot engine            定时扫描推送
//	lowendtalk_bot engine --once     只扫描一轮（可加 --dry-run 只打印不推送）
//	lowendtalk_bot admin             启动网页后台（默认 3344 端口）
//	lowendtalk_bot all               同进程同时跑 engine + admin（单容器/单服务部署）
//	lowendtalk_bot version           显示版本
//
// 作者：Alilang
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"lowendtalk_bot/internal/bot"
)

// version 可在构建时用 -ldflags "-X main.version=vX.Y.Z" 注入（release 构建）。
var version = "1.0.0"

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "engine":
		fs := flag.NewFlagSet("engine", flag.ExitOnError)
		once := fs.Bool("once", false, "只扫描一轮后退出")
		dryRun := fs.Bool("dry-run", false, "只打印将要推送的消息，不真正推送（配合 --once）")
		_ = fs.Parse(os.Args[2:])
		if *once {
			cfg := bot.LoadConfig()
			state := bot.LoadState()
			em := &bot.ExitManager{Cfg: cfg, State: state}
			result, err := bot.ScanOnce(ctx, cfg, state, em, bot.ScanOptions{DryRun: *dryRun})
			if err != nil {
				log.Fatalf("扫描失败: %v", err)
			}
			fmt.Printf("扫描结果: %s\n", result)
			if result.Blocked {
				fmt.Println("全部出口被拦截或连接失败（真实抓取未成功）")
			}
			return
		}
		if err := bot.RunEngine(ctx); err != nil {
			log.Fatalf("engine 退出: %v", err)
		}
	case "admin":
		if err := bot.RunAdmin(ctx); err != nil {
			log.Fatalf("admin 退出: %v", err)
		}
	case "all":
		// 单进程双角色：任一退出则取消另一个，适合单容器/单个 systemd 服务部署。
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		errCh := make(chan error, 2)
		go func() { errCh <- bot.RunEngine(ctx) }()
		go func() { errCh <- bot.RunAdmin(ctx) }()
		if err := <-errCh; err != nil {
			cancel()
			log.Fatalf("all 退出: %v", err)
		}
		cancel()
		<-errCh
	case "version", "--version", "-v":
		fmt.Printf("LowEndTalk_Bot %s（作者 Alilang）\n", version)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `LowEndTalk_Bot %s（作者 Alilang）

用法:
  lowendtalk_bot engine [--once] [--dry-run]   扫描推送
  lowendtalk_bot admin                          网页后台（3344）
  lowendtalk_bot all                            同进程 engine + admin
  lowendtalk_bot version                        版本
`, version)
}
