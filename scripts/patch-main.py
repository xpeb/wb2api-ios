#!/usr/bin/env python3
"""把上游 cmd/server/main.go 拆成 main() + runGateway(cfgPath)，供 iOS 静态库入口调用。

同步脚本每次拉完上游都会跑一遍；规则全部带断言——上游改了这些位置就直接失败，
而不是悄悄产出一份编不过或行为不对的快照。

用法: python3 scripts/patch-main.py gateway/cmd/server/main.go
"""

import pathlib
import sys

if len(sys.argv) != 2:
    sys.exit("用法: patch-main.py <path/to/cmd/server/main.go>")

path = pathlib.Path(sys.argv[1])
src = path.read_text(encoding="utf-8")


def sub_once(old: str, new: str, expect: int = 1) -> None:
    global src
    n = src.count(old)
    if n != expect:
        sys.exit(
            f"patch-main: 期望 {expect} 处 {old!r}，实际 {n} 处"
            "（上游 main.go 结构变了，需要更新 scripts/patch-main.py）"
        )
    src = src.replace(old, new)


# 1) os/signal 只在被替换的 signal.NotifyContext 一处使用，替换后 import 会变成未使用。
sub_once('\t"os/signal"\n', "")

# 2) main() 在 flag.Parse() 之后转交 runGateway；原 main 函数体成为 runGateway(cfgPath string)。
old_head = """\tflag.Parse()
\t// 实际生效的配置路径。必须在 flag.Parse() **之后**取值：flag.String 返回的指针
\t// 在 Parse 时才写入命令行值，此前取到的是默认值拷贝，-config 自定义路径时横幅
\t// 会报一份根本没读的文件。下面退回「默认+env」时清空，同理（issue #155）。
\tloadedFrom := *cfgPath
"""
new_head = """\tflag.Parse()
\trunGateway(@@CFG_PATH_PTR@@)
}

// runGateway 是网关主流程（原 main 函数体），从 main 拆出来供 iOS 静态库
// （-buildmode=c-archive -tags carchive，见 ios_export.go）在宿主进程内调用。
// CLI 的 main 只保留桌面初始化、自更新入口与 flag 解析。
func runGateway(cfgPath string) {
\t// 实际生效的配置路径。必须在 flag.Parse() **之后**取值：flag.String 返回的指针
\t// 在 Parse 时才写入命令行值，此前取到的是默认值拷贝，-config 自定义路径时横幅
\t// 会报一份根本没读的文件。下面退回「默认+env」时清空，同理（issue #155）。
\tloadedFrom := cfgPath
"""
sub_once(old_head, new_head)

# 3) 其余 *cfgPath 都改成 runGateway 的参数。
cfg_uses = src.count("*cfgPath")
if cfg_uses < 5:
    sys.exit(f"patch-main: 只剩 {cfg_uses} 处 *cfgPath，上游 main.go 可能已重构，请检查 scripts/patch-main.py")
src = src.replace("*cfgPath", "cfgPath")
# main() 里传给 runGateway 的仍是指针（占位符保护，避免被上面的全局替换误伤）
sub_once("@@CFG_PATH_PTR@@", "*cfgPath")

# 4) 致命错误改走 gatewayFatal：carchive 下 panic 成错误，不让 os.Exit 杀掉宿主 App。
fatal_uses = src.count("log.Fatalf(")
if fatal_uses < 5:
    sys.exit(f"patch-main: 只找到 {fatal_uses} 处 log.Fatalf(，上游 main.go 可能已重构，请检查 scripts/patch-main.py")
src = src.replace("log.Fatalf(", "gatewayFatal(")

# 5) 生命周期 context：CLI 走 signal.NotifyContext，静态库走可被 WbStop 取消的 context。
sub_once(
    "ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)",
    "ctx, stop := gatewaySignalContext()",
)

path.write_text(src, encoding="utf-8")
print(f"patch-main: ok（{cfg_uses} 处 *cfgPath，{fatal_uses} 处 log.Fatalf）")
