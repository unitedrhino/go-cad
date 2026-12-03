package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunProtectsAliasedAndExistingOutput 验证链接别名拒绝与失败时保留旧输出。
func TestRunProtectsAliasedAndExistingOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "source.dxf")
	validDXF := "  0\nSECTION\n  2\nENTITIES\n" +
		"  0\nPOINT\n  5\nA0\n  8\n0\n 10\n12.5\n 20\n-45\n 30\n0\n" +
		"  0\nENDSEC\n  0\nEOF\n"
	if err := os.WriteFile(input, []byte(validDXF), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, createAlias := range map[string]func(string, string) error{
		"hardlink": os.Link,
		"symlink":  os.Symlink,
	} {
		alias := filepath.Join(dir, name+".geojson")
		if err := createAlias(input, alias); err != nil {
			t.Fatalf("创建%s别名: %v", name, err)
		}
		if err := run([]string{"-input", input, "-output", alias, "-cad-local"}); err == nil {
			t.Fatalf("%s 输入输出别名应被拒绝", name)
		}
		contents, err := os.ReadFile(input)
		if err != nil || string(contents) != validDXF {
			t.Fatalf("%s 别名调用损坏输入: err=%v", name, err)
		}
	}
	badInput := filepath.Join(dir, "out-of-range.dxf")
	badDXF := strings.Replace(validDXF, "12.5", "181", 1)
	if err := os.WriteFile(badInput, []byte(badDXF), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "existing.geojson")
	original := []byte("existing output must survive")
	if err := os.WriteFile(output, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-input", badInput, "-output", output, "-wgs84"}); err == nil {
		t.Fatal("越界 WGS 84 坐标应失败")
	}
	contents, err := os.ReadFile(output)
	if err != nil || string(contents) != string(original) {
		t.Fatalf("导出失败覆盖了原有输出: err=%v", err)
	}
	temps, err := filepath.Glob(filepath.Join(dir, ".existing.geojson.tmp-*"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("失败后残留临时文件: %v err=%v", temps, err)
	}
}

// TestRunCoordinateModes 验证 CLI 显式 WGS 84/CAD 模式、互斥选项与实际 DXF 输出。
func TestRunCoordinateModes(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "point.dxf")
	dxf := "  0\nSECTION\n  2\nENTITIES\n" +
		"  0\nPOINT\n  5\nA0\n  8\n0\n 10\n12.5\n 20\n-45\n 30\n0\n" +
		"  0\nENDSEC\n  0\nEOF\n"
	if err := os.WriteFile(input, []byte(dxf), 0o600); err != nil {
		t.Fatal(err)
	}
	wgsOutput := filepath.Join(dir, "wgs.geojson")
	if err := run([]string{"-input", input, "-output", wgsOutput, "-wgs84"}); err != nil {
		t.Fatalf("WGS 84 CLI 导出失败: %v", err)
	}
	var wgs struct {
		Features []struct {
			Geometry struct {
				Type        string     `json:"type"`
				Coordinates [2]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	data, err := os.ReadFile(wgsOutput)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wgs); err != nil {
		t.Fatal(err)
	}
	if len(wgs.Features) != 1 || wgs.Features[0].Geometry.Type != "Point" || wgs.Features[0].Geometry.Coordinates != [2]float64{12.5, -45} {
		t.Fatalf("WGS 84 GeoJSON 坐标不符: %+v", wgs)
	}
	localOutput := filepath.Join(dir, "local.geojson")
	if err := run([]string{"-input", input, "-output", localOutput, "-cad-local"}); err != nil {
		t.Fatalf("CAD 本地坐标 CLI 导出失败: %v", err)
	}
	var local struct {
		Features []struct {
			Geometry struct {
				Type        string     `json:"type"`
				Coordinates [2]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	localData, err := os.ReadFile(localOutput)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(localData, &local); err != nil {
		t.Fatal(err)
	}
	if len(local.Features) != 1 || local.Features[0].Geometry.Coordinates != [2]float64{12.5, -45} {
		t.Fatalf("CAD 本地坐标输出不符: %+v", local)
	}
	lineInput := filepath.Join(dir, "line.dxf")
	lineDXF := "  0\nSECTION\n  2\nENTITIES\n" +
		"  0\nLINE\n  5\nB0\n  8\n0\n 10\n0\n 20\n0\n 11\n1\n 21\n1\n" +
		"  0\nENDSEC\n  0\nEOF\n"
	if err := os.WriteFile(lineInput, []byte(lineDXF), 0o600); err != nil {
		t.Fatal(err)
	}
	budgetOutput := filepath.Join(dir, "budget.geojson")
	if err := run([]string{"-input", lineInput, "-output", budgetOutput, "-cad-local", "-max-total-vertices", "1"}); err == nil {
		t.Fatal("累计顶点预算不足时 CLI 应返回不完整状态")
	}
	var budget struct {
		Features []json.RawMessage `json:"features"`
	}
	budgetData, err := os.ReadFile(budgetOutput)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(budgetData, &budget); err != nil || len(budget.Features) != 0 {
		t.Fatalf("顶点预算输出不是有效前缀 GeoJSON: features=%d err=%v", len(budget.Features), err)
	}
	if err := run([]string{"-input", input, "-output", filepath.Join(dir, "missing-mode.geojson")}); err == nil {
		t.Fatal("CLI 缺少坐标模式时应失败")
	}
	if err := run([]string{"-input", input, "-output", filepath.Join(dir, "both.geojson"), "-wgs84", "-cad-local"}); err == nil {
		t.Fatal("CLI 同时指定两个坐标模式时应失败")
	}
}
