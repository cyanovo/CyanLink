package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"cyanlink/internal/client"
)

// Version 由构建脚本注入。
var Version = "1.0.0"

func main() {
	if pw, ok := os.LookupEnv("CYANLINK_ASKPASS"); ok && os.Getenv("SSH_ASKPASS_REQUIRE") == "force" {
		fmt.Println(pw)
		return
	}
	var (
		dataDir     = flag.String("dir", "", "数据目录（默认 %APPDATA%\\CyanLink）")
		host        = flag.String("server", "", "覆盖服务器地址")
		panelPort   = flag.Int("panel", 0, "覆盖面板端口")
		controlPort = flag.Int("control", 0, "覆盖控制端口")
		apiAddr     = flag.String("api", "", "本地 API 监听地址（默认 127.0.0.1:37901）")
		showVersion = flag.Bool("version", false, "打印版本号")
	)
	flag.Parse()
	if *showVersion {
		fmt.Println("cyanlink-core " + Version)
		return
	}

	c, err := client.New(client.Options{
		DataDir:     *dataDir,
		Version:     Version,
		APIAddr:     *apiAddr,
		Host:        *host,
		PanelPort:   *panelPort,
		ControlPort: *controlPort,
	})
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		c.Shutdown()
	}()

	if err := c.Run(); err != nil {
		log.Fatalf("%v", err)
	}
}
