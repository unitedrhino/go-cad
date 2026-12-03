package drawing_test

import (
	"bytes"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
	"github.com/unitedrhino/go-cad/internal/geojson"
	"github.com/unitedrhino/go-cad/internal/render"
)

// TestMInsertDXFParseExportWriteRefusalAndRender 验证 DXF MINSERT 阵列参数解析、GeoJSON 诊断、写出拒绝及单实例兼容渲染。
func TestMInsertDXFParseExportWriteAndRender(t *testing.T) {
	doc, err := drawing.ParseDXF([]byte(minsertDXFSource()))
	if err != nil {
		t.Fatalf("解析 DXF 失败: %v", err)
	}
	insert := firstMInsert(t, doc)
	if !insert.IsArray || insert.ArrayRows != 2 || insert.ArrayCols != 3 || insert.ArrayRowSpacing != 4 || insert.ArrayColSpacing != 5 {
		t.Fatalf("MINSERT 阵列参数解析不符: %+v", insert)
	}

	var geoJSON bytes.Buffer
	stats, err := geojson.Write(doc, &geoJSON, geojson.Options{Mode: geojson.CoordinateModeCAD})
	if err != nil {
		t.Fatalf("GeoJSON 导出失败: %v", err)
	}
	if stats.Complete || stats.Skipped["MINSERT"] != 1 || !hasDiagnostic(stats.Diagnostics, "array_insert_unsupported") {
		t.Fatalf("GeoJSON 未明确诊断 MINSERT 阵列: %+v", stats)
	}

	var dxf bytes.Buffer
	if err := drawing.WriteDXF(doc, &dxf); err == nil || !strings.Contains(err.Error(), "MINSERT") {
		t.Fatalf("当前 DXF 写出尚不支持完整 MINSERT，必须明确拒绝，err=%v", err)
	}

	assertSingleInstanceRender(t, doc)
}

// TestMInsertJSONTypeAndRefusalAndRender 验证 ParseJSON 保留 MINSERT 类型、未知阵列参数时写出拒绝、GeoJSON 诊断与兼容渲染。
func TestMInsertJSONTypeAndRefusalAndRender(t *testing.T) {
	doc, err := drawing.ParseJSON([]byte(minsertJSONSource()))
	if err != nil {
		t.Fatalf("解析 JSON 失败: %v", err)
	}
	insert := firstMInsert(t, doc)
	if insert.TypeName != "MINSERT" || insert.BaseEntity.TypeName != "MINSERT" {
		t.Fatalf("ParseJSON 丢失 MINSERT TypeName: %+v", insert.BaseEntity)
	}
	if insert.IsArray {
		t.Fatal("JSON 未提供阵列参数时，不应臆造可无损写出的阵列数据")
	}
	var dxf bytes.Buffer
	if err := drawing.WriteDXF(doc, &dxf); err == nil || !strings.Contains(err.Error(), "MINSERT") {
		t.Fatalf("缺少阵列参数的 MINSERT 写出应明确拒绝，err=%v", err)
	}

	var output bytes.Buffer
	stats, err := geojson.Write(doc, &output, geojson.Options{Mode: geojson.CoordinateModeCAD})
	if err != nil {
		t.Fatalf("GeoJSON 导出失败: %v", err)
	}
	if stats.Complete || stats.Skipped["MINSERT"] != 1 || !hasDiagnostic(stats.Diagnostics, "array_insert_unsupported") {
		t.Fatalf("ParseJSON 的 MINSERT 未被 GeoJSON 明确诊断: %+v", stats)
	}

	assertSingleInstanceRender(t, doc)
}

// minsertDXFSource 构造含一个线段块和一个 3 列×2 行 MINSERT 的 ASCII DXF。
func minsertDXFSource() string {
	return "  0\nSECTION\n  2\nBLOCKS\n" +
		"  0\nBLOCK\n  5\n10\n  2\nBLOCK_A\n 10\n0\n 20\n0\n 30\n0\n" +
		"  0\nLINE\n  5\n11\n  8\n0\n 10\n0\n 20\n0\n 11\n2\n 21\n0\n" +
		"  0\nENDBLK\n  5\n12\n  0\nENDSEC\n" +
		"  0\nSECTION\n  2\nENTITIES\n" +
		"  0\nMINSERT\n  5\nA0\n  8\n0\n  2\nBLOCK_A\n 10\n10\n 20\n20\n 30\n0\n" +
		" 41\n1\n 42\n1\n 43\n1\n 70\n3\n 71\n2\n 44\n5\n 45\n4\n" +
		"  0\nENDSEC\n  0\nEOF\n"
}

// minsertJSONSource 构造 dwgread 风格 JSON；MINSERT 刻意不含阵列参数以验证保守拒绝。
func minsertJSONSource() string {
	return `{
		"FILEHEADER":{"version":"AC1015"},
		"OBJECTS":[
			{"entity":"MINSERT","handle":[0,1,10],"type":8,"entmode":2,
			 "ins_pt":[10,20,0],"scale":[1,1,1],"rotation":0,"block_header":[0,1,20]},
			{"object":"BLOCK_HEADER","handle":[0,1,20],"name":"BLOCK_A","base_pt":[0,0,0]},
			{"entity":"LINE","handle":[0,1,30],"type":19,"entmode":0,"ownerhandle":[0,1,20],
			 "start":[0,0,0],"end":[2,0,0]}
		]}`
}

// firstMInsert 返回模型空间中的首个 INSERT，并要求其原类型名为 MINSERT。
func firstMInsert(t *testing.T, doc *drawing.Document) *entity.EntInsert {
	t.Helper()
	for _, candidate := range doc.ModelSpace {
		if insert, ok := candidate.(*entity.EntInsert); ok && insert.TypeName == "MINSERT" {
			return insert
		}
	}
	t.Fatalf("模型空间未找到 MINSERT: %#v", doc.ModelSpace)
	return nil
}

// hasDiagnostic 判断诊断列表是否包含指定代码。
func hasDiagnostic(diagnostics []geojson.Diagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

// assertSingleInstanceRender 验证旧渲染语义仍展开一个基准实例，并通过 PNG API 实际绘出图元。
func assertSingleInstanceRender(t *testing.T, doc *drawing.Document) {
	t.Helper()
	primitives := drawing.NewTessellator(doc).ExpandAll()
	if len(primitives) != 1 || len(primitives[0].Strokes) != 1 {
		t.Fatalf("MINSERT 应保持旧的单基准实例渲染语义，得到 %d 图元", len(primitives))
	}
	stroke := primitives[0].Strokes[0]
	if stroke.X1 != 10 || stroke.Y1 != 20 || stroke.X2 != 12 || stroke.Y2 != 20 {
		t.Fatalf("MINSERT 基准实例坐标不符: %+v", stroke)
	}
	pngBytes, err := render.RenderPNG(doc, render.RenderOptions{Width: 256, Background: color.RGBA{R: 255, G: 255, B: 255, A: 255}})
	if err != nil {
		t.Fatalf("PNG 渲染失败: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("PNG 解码失败: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Empty() {
		t.Fatalf("PNG 图像尺寸为空: %v", bounds)
	}
	ink := false
	for y := bounds.Min.Y; y < bounds.Max.Y && !ink; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r < 0xffff || g < 0xffff || b < 0xffff {
				ink = true
				break
			}
		}
	}
	if !ink {
		t.Fatal("PNG 渲染结果没有绘制基准实例图元")
	}
}
