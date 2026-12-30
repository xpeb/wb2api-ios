// SPDX-FileCopyrightText: 2026 xpeb
// SPDX-License-Identifier: MIT
//
// 把 workbuddy2api-panel 网关以 iOS 静态库（c-archive）形式提供，供原生 App 内嵌调用。
//
// 只在 -buildmode=c-archive（-tags carchive）时编进库：普通 `go build ./cmd/server` 不会包含本文件。
// App 侧通过 WbStart / WbStop / WbStatus 控制网关，数据目录在 App 沙盒内。
// 主流程复用 main.go 里拆出来的 runGateway(cfgPath)（见 scripts/patch-main.py）。

//go:build carchive

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// 运行时状态（进程内单实例）。
var (
	iosMu       sync.Mutex
	iosBaseCtx  context.Context
	iosBaseStop context.CancelFunc
	iosDone     chan struct{}
	iosAddr     string
	iosDataDir  string
	iosAPIKey   string
	iosErr      string
	iosLogFile  *os.File
	// iosStopping 停机进行中：取消已发出但运行协程还没退出，挡住并发 WbStart。
	iosStopping bool
	// iosStarting 启动进行中：准备阶段在锁外做，WbStatus 仍能立刻返回。
	iosStarting bool
)

// gatewayExit 是 gatewayFatal 在静态库模式下的「退出」方式：panic 后由运行协程 recover
// 成错误信息返回给 App，绝不能用 os.Exit 把宿主进程杀掉。
type gatewayExit struct{ msg string }

func gatewayFatal(format string, args ...any) {
	panic(gatewayExit{msg: fmt.Sprintf(format, args...)})
}

// gatewaySignalContext 在静态库模式下返回可被 WbStop 取消的生命周期 context。
func gatewaySignalContext() (context.Context, context.CancelFunc) {
	iosMu.Lock()
	base := iosBaseCtx
	iosMu.Unlock()
	if base == nil {
		base = context.Background()
	}
	return context.WithCancel(base)
}

// WbStart 启动网关。
//
// 入参：数据目录（App 沙盒，绝对路径）、监听地址（空 = 127.0.0.1:7863）、api_key（空 = 用配置里的）。
// 返回值：成功返回 NULL；失败返回错误信息字符串（须用 WbFree 释放）。
//
//export WbStart
func WbStart(cDataDir, cListen, cAPIKey *C.char) *C.char {
	dataDir := strings.TrimSpace(C.GoString(cDataDir))
	listen := strings.TrimSpace(C.GoString(cListen))
	apiKey := strings.TrimSpace(C.GoString(cAPIKey))
	if err := iosStart(dataDir, listen, apiKey); err != nil {
		return C.CString(err.Error())
	}
	return nil
}

// WbStop 停止网关（优雅停机，最多 8 秒）。返回 NULL 表示成功。
//
//export WbStop
func WbStop() *C.char {
	if err := iosStop(); err != nil {
		return C.CString(err.Error())
	}
	return nil
}

// WbStatus 返回状态快照 JSON（须用 WbFree 释放）。
//
//export WbStatus
func WbStatus() *C.char {
	return C.CString(iosStatusJSON())
}

// WbFree 释放本库返回的 C 字符串。
//
//export WbFree
func WbFree(p unsafe.Pointer) {
	C.free(p)
}

// iosStart 在 dataDir 里准备配置与目录后启动网关，监听就绪才返回。
func iosStart(dataDir, listen, apiKey string) error {
	iosMu.Lock()
	if iosStopping {
		iosMu.Unlock()
		return fmt.Errorf("网关正在停止，请稍后再启动")
	}
	if iosStarting {
		iosMu.Unlock()
		return fmt.Errorf("网关正在启动，请稍后再试")
	}
	if iosDone != nil {
		addr := iosAddr
		iosMu.Unlock()
		return fmt.Errorf("网关已在运行：%s", addr)
	}
	if dataDir == "" {
		iosMu.Unlock()
		return fmt.Errorf("数据目录不能为空")
	}
	iosStarting = true
	iosMu.Unlock()

	started := false
	defer func() {
		if !started {
			iosMu.Lock()
			iosStarting = false
			iosMu.Unlock()
		}
	}()

	if listen == "" {
		listen = "127.0.0.1:7863"
	}
	authDir := filepath.Join(dataDir, "auths")
	stateDir := filepath.Join(dataDir, "data")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		return fmt.Errorf("创建 auths 目录失败：%w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return fmt.Errorf("创建 data 目录失败：%w", err)
	}

	// 日志：写到数据目录 gateway.log（启动时超过 5 MiB 先轮转一次）。
	// os.Stderr 也指向该文件：runGateway 会把 log 输出重设为 desktopLogTargets(pn.Logs())，
	// 其中含 os.Stderr，两处都指到文件，日志才会留在 gateway.log。
	if iosLogFile == nil {
		logPath := filepath.Join(dataDir, "gateway.log")
		if st, err := os.Stat(logPath); err == nil && st.Size() > 5<<20 {
			_ = os.Rename(logPath, logPath+".1")
		}
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			iosLogFile = f
			os.Stderr = f
			log.SetOutput(f)
		}
	}

	cfgPath := filepath.Join(dataDir, "config.json")
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if _, werr := WriteDefault(cfgPath); werr != nil {
			return fmt.Errorf("写入默认配置失败：%w", werr)
		}
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		return fmt.Errorf("加载配置失败：%w", err)
	}
	// App 沙盒内固定用绝对路径：配置里缺省是相对路径（./auths、./data/state.json）。
	if cfg.AuthDir == "" || !filepath.IsAbs(cfg.AuthDir) {
		cfg.AuthDir = authDir
	}
	if cfg.StateFile == "" || !filepath.IsAbs(cfg.StateFile) {
		cfg.StateFile = filepath.Join(stateDir, "state.json")
	}
	cfg.Listen = listen
	if apiKey != "" {
		cfg.APIKey = apiKey
	}
	// 沙盒内一键更新不可用（没有可 exec 的新可执行文件），关掉自动更新以免面板反复失败。
	cfg.Update.AutoEnabled = false
	// 与启动同口径的安全检查：非回环监听 + 空/样例 api_key 拒绝启动。
	if err := insecureKeyError(cfg.Listen, cfg.APIKey); err != nil {
		return err
	}
	// 把解析后的沙盒绝对路径、监听地址与自动更新开关写回 config.json：
	// 面板「配置」页与下次启动看到的是同一份。监听地址以 App 设置页为准。
	persistSandboxConfig(cfgPath, cfg)

	baseCtx, baseStop := context.WithCancel(context.Background())
	done := make(chan struct{})

	iosMu.Lock()
	iosDataDir = dataDir
	iosAddr = cfg.Listen
	iosAPIKey = cfg.APIKey
	iosErr = ""
	iosStopping = false
	iosStarting = false
	iosBaseCtx = baseCtx
	iosBaseStop = baseStop
	iosDone = done
	iosMu.Unlock()
	started = true

	go func() {
		defer close(done)
		defer func() {
			r := recover()
			iosMu.Lock()
			if r != nil {
				if ex, ok := r.(gatewayExit); ok {
					iosErr = ex.msg
				} else {
					iosErr = fmt.Sprintf("panic: %v", r)
				}
			}
			// 运行协程退出（正常停机或运行出错）：清掉运行态，允许再次 WbStart。
			if iosDone == done {
				iosDone = nil
				iosBaseCtx = nil
				iosBaseStop = nil
				iosAddr = ""
				iosStopping = false
			}
			iosMu.Unlock()
		}()
		runGateway(cfgPath)
	}()

	return iosWaitListening(cfg.Listen, done, 20*time.Second)
}

// iosWaitListening 等网关真正开始监听（或启动失败退出）再返回，保证 WbStart 返回成功时端口可用。
// 超时仍未就绪时返回 nil：启动仍在进行，状态由 WbStatus 反映，不阻塞 App 主流程。
func iosWaitListening(listen string, done chan struct{}, timeout time.Duration) error {
	target := listen
	if host, port, err := net.SplitHostPort(listen); err == nil {
		switch host {
		case "", "0.0.0.0", "::":
			host = "127.0.0.1"
		}
		target = net.JoinHostPort(host, port)
	}
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-done:
			iosMu.Lock()
			msg := iosErr
			iosMu.Unlock()
			if msg == "" {
				msg = "网关在启动过程中退出"
			}
			return fmt.Errorf("%s", msg)
		default:
		}
		if conn, err := net.DialTimeout("tcp", target, 300*time.Millisecond); err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func iosStop() error {
	iosMu.Lock()
	stop, done := iosBaseStop, iosDone
	if done == nil {
		starting := iosStarting
		iosMu.Unlock()
		if starting {
			return fmt.Errorf("网关正在启动，请稍后再停止")
		}
		return nil
	}
	iosStopping = true
	iosMu.Unlock()
	if stop != nil {
		stop()
	}
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		iosMu.Lock()
		iosStopping = false
		iosMu.Unlock()
		return fmt.Errorf("停止超时（8 秒），网关仍在收尾")
	}
	iosMu.Lock()
	if iosDone == done {
		iosDone = nil
		iosBaseCtx = nil
		iosBaseStop = nil
		iosAddr = ""
	}
	iosStopping = false
	iosMu.Unlock()
	return nil
}

// persistSandboxConfig 把沙盒绝对路径、监听地址与自动更新开关回写到 config.json
// （只改这几个键，其余原样保留）。失败静默忽略：内存里的 cfg 已经生效。
func persistSandboxConfig(cfgPath string, cfg *Config) {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	m["auth_dir"] = cfg.AuthDir
	m["state_file"] = cfg.StateFile
	m["listen"] = cfg.Listen
	upd, _ := m["update"].(map[string]any)
	if upd == nil {
		upd = map[string]any{}
	}
	upd["auto_enabled"] = false
	m["update"] = upd
	if out, err := json.MarshalIndent(m, "", "  "); err == nil {
		_ = os.WriteFile(cfgPath, out, 0o600)
	}
}

// iosStatusJSON 状态快照：Swift 侧 GatewayStatus 只解码这几个字段。
// 锁内只拷贝字段；读 config.json 取实时 api_key 放在锁外，避免持锁做文件 I/O。
func iosStatusJSON() string {
	iosMu.Lock()
	addr := iosAddr
	dataDir := iosDataDir
	apiKey := iosAPIKey
	errMsg := iosErr
	running := iosDone != nil && !iosStopping
	iosMu.Unlock()

	// api_key 以 config.json 为准：面板/设置页会热改它，启动时记下的 iosAPIKey 可能已过期。
	if dataDir != "" {
		if live, ok := readAPIKey(dataDir); ok {
			apiKey = live
		}
	}

	b, err := json.Marshal(map[string]any{
		"running": running,
		"addr":    addr,
		"api_key": apiKey,
		"error":   errMsg,
		"version": appVersion,
	})
	if err != nil {
		return `{"running":false}`
	}
	return string(b)
}

// readAPIKey 读 dataDir/config.json 里当前的 api_key（面板热改后会落盘）。
func readAPIKey(dataDir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err != nil {
		return "", false
	}
	var m struct {
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", false
	}
	return m.APIKey, true
}
