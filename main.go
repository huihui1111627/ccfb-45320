// Command meshsim 是多集群服务互通控制组件的单进程模拟程序。
//
// 用法：
//
//	meshsim web [-addr :8080]        启动模拟与网页控制台（默认）
//	meshsim selftest [-report path]  固定种子跑一个月观测日程并输出自测报告
package main

import (
	"flag"
	"fmt"
	"os"

	"meshsim/internal/selftest"
	"meshsim/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "web":
		fs := flag.NewFlagSet("web", flag.ExitOnError)
		addr := fs.String("addr", ":8080", "HTTP 监听地址")
		_ = fs.Parse(os.Args[2:])
		web.Serve(*addr)
	case "selftest":
		fs := flag.NewFlagSet("selftest", flag.ExitOnError)
		report := fs.String("report", "selftest-report.json", "自测报告 JSON 输出路径")
		_ = fs.Parse(os.Args[2:])
		rep, pass := selftest.Run(*report)
		printConsoleReport(rep)
		if !pass {
			fmt.Println("\n❌ 自测未全部通过，详见报告：" + *report)
			os.Exit(1)
		}
		fmt.Println("\n✅ 自测全部通过，报告已写入：" + *report)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `meshsim — 多集群服务互通控制组件（单进程模拟）

用法:
  meshsim web [-addr :8080]        启动模拟与网页控制台
  meshsim selftest [-report path]  固定种子跑一个月观测日程并自测`)
}

func printConsoleReport(r *selftest.Report) {
	fmt.Println("==================== meshsim 自测报告 ====================")
	fmt.Printf("种子 %d，虚拟时间 %s ~ %s（%d 天）\n", r.Seed, r.StartVirtualTime, r.EndVirtualTime, r.DurationDays)
	fmt.Printf("集群 %d 个，服务 %d 个，实例 %d 个，程序 %d 个\n", r.Stations, r.Services, r.Instances, r.Programs)
	fmt.Printf("总调用 %d（跨站 %d / 本地 %d），成功 %d，失败 %d\n",
		r.TotalCalls, r.CrossSiteCalls, r.LocalCalls, r.SuccessCalls, r.FailedCalls)
	fmt.Printf("整体成功率 %.4f，跨站成功率 %.4f\n", r.OverallSuccessRate, r.CrossSuccessRate)
	fmt.Printf("跨站原始流量 %d 字节，实际传输 %d 字节，压缩节省 %d 字节（压缩比 %.3f）\n",
		r.RawBytes, r.CompressedBytes, r.SavedByCompression, r.CompressionRatio)
	fmt.Printf("响应哈希不一致 %d，当前在标冲突 %d\n", r.HashMismatches, r.ConflictMarked)
	fmt.Println("----------------------------------------------------------")
	for _, c := range r.Checks {
		mark := "✅"
		if !c.Pass {
			mark = "❌"
		}
		fmt.Printf("%s %s\n    %s\n", mark, c.Name, c.Detail)
	}
}
