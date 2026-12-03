package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"cyanlink/internal/auth"
	"cyanlink/internal/server"
)

// Version 由构建脚本注入（-ldflags "-X main.Version=..."）。
var Version = "1.0.0"

func main() {
	var (
		cfgPath     = flag.String("config", "/etc/cyanlink/config.json", "配置文件路径")
		initAdmin   = flag.Bool("init-admin", false, "创建/重置管理员密码后退出")
		initUser    = flag.String("user", "cyan", "-init-admin 使用的用户名")
		initRole    = flag.String("role", "admin", "-init-admin 使用的角色")
		panelPort   = flag.Int("panel", 0, "覆盖面板端口")
		controlPort = flag.Int("control", 0, "覆盖控制端口")
		rangeLo     = flag.Int("range-lo", 0, "覆盖穿透端口起始")
		rangeHi     = flag.Int("range-hi", 0, "覆盖穿透端口结束")
		dataDir     = flag.String("datadir", "", "覆盖数据目录")
		publicHost  = flag.String("host", "", "覆盖对外主机名/IP")
		bindPanel   = flag.String("bind-panel", "", "覆盖面板监听地址")
		bindControl = flag.String("bind-control", "", "覆盖控制监听地址")
		showVersion = flag.Bool("version", false, "打印版本号")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("cyanlink-server " + Version)
		return
	}

	cfg, err := server.LoadConfig(*cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			cfg = server.DefaultConfig()
		} else {
			log.Fatalf("读取配置失败: %v", err)
		}
	}
	if *panelPort > 0 {
		cfg.PanelPort = *panelPort
	}
	if *controlPort > 0 {
		cfg.ControlPort = *controlPort
	}
	if *rangeLo > 0 {
		cfg.PortRange[0] = *rangeLo
	}
	if *rangeHi > 0 {
		cfg.PortRange[1] = *rangeHi
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	if *publicHost != "" {
		cfg.PublicHost = *publicHost
	}
	if *bindPanel != "" {
		cfg.BindPanel = *bindPanel
	}
	if *bindControl != "" {
		cfg.BindControl = *bindControl
	}
	cfg = cfg.Normalize()

	if *initAdmin {
		if err := runInitAdmin(cfg, *initUser, *initRole); err != nil {
			log.Fatalf("创建账号失败: %v", err)
		}
		return
	}

	logger := log.New(os.Stdout, "", log.LstdFlags)
	srv, err := server.New(cfg, Version, logger)
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		s := <-sigCh
		logger.Printf("收到信号 %v", s)
		srv.Shutdown()
	}()

	if err := srv.Run(); err != nil {
		log.Fatalf("服务启动失败: %v", err)
	}
}

// runInitAdmin 从环境变量或 stdin 读密码，创建/重置账号。
func runInitAdmin(cfg server.Config, username, role string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if role != "admin" && role != "user" {
		return fmt.Errorf("角色只能是 admin 或 user")
	}
	pw := os.Getenv("CYANLINK_ADMIN_PASSWORD")
	if pw == "" {
		fmt.Fprintf(os.Stderr, "请输入 %s 的密码（至少 8 位，输入不回显请用管道或环境变量）: ", username)
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("读取密码失败: %w", err)
		}
		pw = strings.TrimSpace(line)
	}
	if len(pw) < 8 {
		return fmt.Errorf("密码至少 8 位")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	store, err := server.NewUserStore(cfg.DataDir + "/users.json")
	if err != nil {
		return err
	}
	salt := auth.RandHex(16)
	verifier := auth.Verifier(pw, salt, auth.DefaultIter)
	if existing := store.Get(username); existing != nil {
		if err := store.SetPassword(username, salt, verifier, auth.DefaultIter); err != nil {
			return err
		}
		fmt.Printf("已重置账号密码：%s（角色 %s）\n", username, existing.Role)
		return nil
	}
	if _, err := store.Create(username, role, salt, verifier, auth.DefaultIter); err != nil {
		return err
	}
	fmt.Printf("已创建账号：%s（角色 %s）\n", username, role)
	return nil
}
