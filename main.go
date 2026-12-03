package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "verify":
		cmdVerify(os.Args[2:])
	case "bigcase":
		cmdBigCase(os.Args[2:])
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `演练覆盖率核验工具（本机 Go，有理数记账）

用法:
  verify <input.json> [--revoke <收据id>] [--branch <分支>] [--snapshot <版本>]
      输出每个版本快照下各分支账单：分母、一次有效覆盖、K 独立来源覆盖、
      最少待复核子条件集合、同源互斥证据对与跨分支共享证据；
      --revoke 追加一条模拟撤销并报告增量变化（不修改输入）。
  bigcase [-n 100000]
      确定性生成十万目标大例，报告实际重核过的组与子条件数，并与全量重算对账。`)
}

func cmdVerify(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	revoke := fs.String("revoke", "", "模拟撤销的收据 id")
	branch := fs.String("branch", "", "限定分支（默认全部）")
	snapVer := fs.String("snapshot", "", "只打印指定版本快照")
	positional, err := reorderFlags(fs, args)
	if err != nil {
		fail(err)
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "verify 需要一个输入文件路径")
		os.Exit(2)
	}
	in, err := LoadInput(positional[0])
	if err != nil {
		fail(err)
	}
	eng, err := Build(in)
	if err != nil {
		fail(err)
	}

	for _, ver := range eng.versions {
		if *snapVer != "" && ver != *snapVer {
			continue
		}
		snap := eng.VersionSnapshot(ver)
		fmt.Println(RenderSnapshot(snap, eng))
	}

	if *revoke != "" {
		res, err := eng.RevokeDelta(*revoke, *branch)
		if err != nil {
			fail(err)
		}
		fmt.Println(RenderRevoke(*revoke, res, eng))
	}
}

func cmdBigCase(args []string) {
	fs := flag.NewFlagSet("bigcase", flag.ExitOnError)
	n := fs.Int("n", 100000, "目标组数量")
	if _, err := reorderFlags(fs, args); err != nil {
		fail(err)
	}
	_, rep, err := RunBigCase(*n)
	if err != nil {
		fail(err)
	}
	fmt.Print(RenderBigCase(rep))
}

// reorderFlags 允许位置参数与 -flag 值交错出现：把所有 flag（及其值）移到前面，
// 位置参数收集到返回值末尾。布尔类 flag 由 flag 包自行处理。
func reorderFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	knownBool := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			knownBool[f.Name] = true
		}
	})
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || a[0] != '-' {
			positional = append(positional, a)
			continue
		}
		name := a[1:]
		if len(name) > 0 && name[0] == '-' {
			name = name[1:]
		}
		// 处理 -name=value 形式。
		base := name
		hasEq := false
		if idx := indexByte(name, '='); idx >= 0 {
			base, hasEq = name[:idx], true
		}
		flags = append(flags, a)
		if !hasEq && !knownBool[base] && i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return positional, nil
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "核验失败: %v\n", err)
	os.Exit(1)
}
