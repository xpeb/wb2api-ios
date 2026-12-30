// SPDX-FileCopyrightText: 2026 xpeb
// SPDX-License-Identifier: MIT
//
// CLI（非 carchive）构建下的 gatewayFatal / gatewaySignalContext：
// 与 ios_export.go 里的静态库实现一一对应（那边用 panic + 可取消 context，不退出宿主进程）。

//go:build !carchive

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// gatewayFatal 是 runGateway 内的致命错误出口：CLI 模式下等价 log.Fatalf。
func gatewayFatal(format string, args ...any) { log.Fatalf(format, args...) }

// gatewaySignalContext 是 runGateway 的生命周期 context：CLI 下响应 SIGINT/SIGTERM。
func gatewaySignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
