// main.go 实现 dwg2geojson 命令行工具：将 DWG/DXF 模型空间几何导出为 GeoJSON。
// 用法：dwg2geojson -input drawing.dwg -output drawing.geojson (-wgs84 | -cad-local)。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/unitedrhino/go-cad"
)

// main 执行命令并将错误写入 stderr。
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dwg2geojson:", err)
		os.Exit(1)
	}
}

// run 执行一次完整的读取、解析、GeoJSON 导出与诊断汇总流程。
func run(args []string) error {
	flags := flag.NewFlagSet("dwg2geojson", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	input := flags.String("input", "", "输入 DWG 或 DXF 文件路径")
	output := flags.String("output", "", "输出 GeoJSON 文件路径")
	wgs84 := flags.Bool("wgs84", false, "声明输入坐标本身已是 WGS 84，经纬度范围校验不能证明坐标系正确")
	cadLocal := flags.Bool("cad-local", false, "输出 CAD 本地二维坐标；该模式不符合 RFC 7946 地理坐标语义")
	tolerance := flags.Float64("curve-tolerance", 0.1, "曲线最大弦高误差，单位与输入图纸一致")
	maxVertices := flags.Int("max-vertices", 50000, "单个要素的最大顶点数")
	maxTotalVertices := flags.Int("max-total-vertices", 1000000, "全部导出要素的累计最大坐标数")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("不接受位置参数，请使用 -input 和 -output")
	}
	if *input == "" || *output == "" {
		return errors.New("必须指定 -input 和 -output")
	}
	if *wgs84 == *cadLocal {
		return errors.New("必须且只能指定一个坐标模式：-wgs84 或 -cad-local")
	}
	inputAbs, err := filepath.Abs(*input)
	if err != nil {
		return fmt.Errorf("解析输入路径: %w", err)
	}
	outputAbs, err := filepath.Abs(*output)
	if err != nil {
		return fmt.Errorf("解析输出路径: %w", err)
	}
	inputInfo, err := os.Stat(inputAbs)
	if err != nil {
		return fmt.Errorf("读取 %s: %w", inputAbs, err)
	}
	outputDisplay := outputAbs
	if outputInfo, statErr := os.Stat(outputAbs); statErr == nil {
		if os.SameFile(inputInfo, outputInfo) {
			return errors.New("输入与输出路径不能指向同一文件")
		}
		if resolved, resolveErr := filepath.EvalSymlinks(outputAbs); resolveErr == nil {
			outputAbs = resolved
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("检查输出 %s: %w", outputAbs, statErr)
	}
	data, err := os.ReadFile(inputAbs)
	if err != nil {
		return fmt.Errorf("读取 %s: %w", inputAbs, err)
	}
	var doc *cad.Document
	switch strings.ToLower(filepath.Ext(inputAbs)) {
	case ".dxf", ".dxfb":
		doc, err = cad.ParseDXF(data)
	case ".dwg":
		doc, err = cad.Parse(data)
	default:
		return fmt.Errorf("输入格式不支持: %s（仅支持 .dwg、.dxf、.dxfb）", filepath.Ext(inputAbs))
	}
	if err != nil {
		return fmt.Errorf("解析 %s: %w", inputAbs, err)
	}
	options := cad.GeoJSONOptions{CurveTolerance: *tolerance, MaxVerticesPerFeature: *maxVertices, MaxTotalVertices: *maxTotalVertices}
	if *wgs84 {
		options.Mode = cad.GeoJSONModeWGS84
		options.Transform = func(x, y float64) (float64, float64, error) { return x, y, nil }
	} else {
		options.Mode = cad.GeoJSONModeCAD
	}
	temp, err := os.CreateTemp(filepath.Dir(outputAbs), "."+filepath.Base(outputAbs)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建输出临时文件: %w", err)
	}
	tempPath := temp.Name()
	tempExists := true
	defer func() {
		if tempExists {
			_ = os.Remove(tempPath)
		}
	}()
	stats, exportErr := cad.WriteGeoJSON(doc, temp, options)
	closeErr := temp.Close()
	printStats(stats, outputDisplay)
	if exportErr != nil {
		return exportErr
	}
	if closeErr != nil {
		return fmt.Errorf("关闭临时输出文件: %w", closeErr)
	}
	if err := os.Rename(tempPath, outputAbs); err != nil {
		return fmt.Errorf("替换输出 %s: %w", outputDisplay, err)
	}
	tempExists = false
	if !stats.Complete {
		return fmt.Errorf("导出文件已写出，但结果不完整；请检查上述诊断及 %s", outputDisplay)
	}
	return nil
}

// printStats 按实体类型排序输出导出、跳过数量、按原因计数汇总与详细诊断。
func printStats(stats cad.GeoJSONStats, output string) {
	types := make([]string, 0, len(stats.Exported)+len(stats.Skipped))
	seen := make(map[string]bool, cap(types))
	for typ := range stats.Exported {
		seen[typ] = true
	}
	for typ := range stats.Skipped {
		seen[typ] = true
	}
	for typ := range seen {
		types = append(types, typ)
	}
	sort.Strings(types)
	fmt.Fprintf(os.Stderr, "输出: %s；完整: %t\n", output, stats.Complete)
	for _, typ := range types {
		fmt.Fprintf(os.Stderr, "  %-20s 导出=%d 跳过=%d\n", typ, stats.Exported[typ], stats.Skipped[typ])
	}
	for _, diagnostic := range stats.Diagnostics {
		if diagnostic.Handle != "" {
			fmt.Fprintf(os.Stderr, "  [%s] %s handle=%s: %s\n", diagnostic.Code, diagnostic.Type, diagnostic.Handle, diagnostic.Message)
		} else {
			fmt.Fprintf(os.Stderr, "  [%s] %s: %s\n", diagnostic.Code, diagnostic.Type, diagnostic.Message)
		}
	}
	if len(stats.DiagnosticsSummary) > 0 {
		codes := make([]string, 0, len(stats.DiagnosticsSummary))
		for code := range stats.DiagnosticsSummary {
			codes = append(codes, code)
		}
		sort.Strings(codes)
		fmt.Fprintln(os.Stderr, "诊断原因汇总（含超过上限被省略的条目）:")
		for _, code := range codes {
			fmt.Fprintf(os.Stderr, "  %-45s %d\n", code, stats.DiagnosticsSummary[code])
		}
	}
	if stats.DiagnosticsTruncated {
		fmt.Fprintln(os.Stderr, "  其余诊断因数量上限已省略")
	}
}
