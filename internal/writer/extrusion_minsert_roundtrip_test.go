package writer

import (
	"bytes"
	"strings"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestDXFDWGWritePreservesLwPolylineAndInsertExtrusion 验证 DXF/DWG 实际序列化后再解析仍保留两个实体的非默认挤出向量。
func TestDXFDWGWritePreservesLwPolylineAndInsertExtrusion(t *testing.T) {
	source := []byte(`  0
SECTION
  2
BLOCKS
  0
BLOCK
  5
10
  2
BLOCK_A
 70
0
 10
0
 20
0
 30
0
  0
LINE
  5
11
  8
0
 10
0
 20
0
 11
1
 21
1
  0
ENDBLK
  5
12
  0
ENDSEC
  0
SECTION
  2
ENTITIES
  0
LWPOLYLINE
  5
20
  8
0
 90
2
 70
0
 10
0
 20
0
 10
10
 20
0
210
0
220
1
230
0
  0
INSERT
  5
21
  8
0
  2
BLOCK_A
 10
5
 20
6
 30
0
 41
1
 42
1
 43
1
210
1
220
0
230
0
  0
ENDSEC
  0
EOF
`)
	parsed, err := drawing.ParseDXF(source)
	if err != nil {
		t.Fatalf("解析源 DXF 失败: %v", err)
	}
	assertLwPolylineAndInsertExtrusion(t, parsed)

	var dxf bytes.Buffer
	if err := drawing.WriteDXF(parsed, &dxf); err != nil {
		t.Fatalf("写出 DXF 失败: %v", err)
	}
	dxfRoundTrip, err := drawing.ParseDXF(dxf.Bytes())
	if err != nil {
		t.Fatalf("回读 DXF 失败: %v", err)
	}
	assertLwPolylineAndInsertExtrusion(t, dxfRoundTrip)

	var dwg bytes.Buffer
	if err := WriteDwg(parsed, &dwg); err != nil {
		t.Fatalf("DXF 转 DWG 失败: %v", err)
	}
	dwgRoundTrip, err := drawing.Parse(dwg.Bytes())
	if err != nil {
		t.Fatalf("回读 DWG 失败: %v", err)
	}
	assertLwPolylineAndInsertExtrusion(t, dwgRoundTrip)
}

// assertLwPolylineAndInsertExtrusion 校验解析结果中的 LWPOLYLINE 与 INSERT 挤出方向。
func assertLwPolylineAndInsertExtrusion(t *testing.T, doc *drawing.Document) {
	t.Helper()
	var polyline *entity.EntLwPolyline
	var insert *entity.EntInsert
	for _, ent := range doc.ModelSpace {
		switch e := ent.(type) {
		case *entity.EntLwPolyline:
			polyline = e
		case *entity.EntInsert:
			insert = e
		}
	}
	if polyline == nil {
		t.Errorf("结果缺少 LWPOLYLINE")
	} else if polyline.Extrusion != (entity.Point3{Y: 1}) {
		t.Errorf("LWPOLYLINE 挤出方向丢失: %+v", polyline.Extrusion)
	}
	if insert == nil {
		t.Errorf("结果缺少 INSERT")
	} else if insert.Extrusion != (entity.Point3{X: 1}) {
		t.Errorf("INSERT 挤出方向丢失: %+v", insert.Extrusion)
	}
}

// TestWriteMInsertReturnsError 验证 DXF 与 DWG 写出不会把 MINSERT 静默降级成单个 INSERT。
func TestWriteMInsertReturnsError(t *testing.T) {
	source := []byte(`  0
SECTION
  2
ENTITIES
  0
MINSERT
  5
A0
  2
BLOCK_A
 10
1
 20
2
 30
0
 41
1
 42
1
 43
1
 70
2
 71
3
 44
4
 45
5
  0
ENDSEC
  0
EOF
`)
	doc, err := drawing.ParseDXF(source)
	if err != nil {
		t.Fatalf("解析 MINSERT DXF 失败: %v", err)
	}
	if len(doc.ModelSpace) != 1 {
		t.Fatalf("模型空间 MINSERT 数量不符: %d", len(doc.ModelSpace))
	}
	insert, ok := doc.ModelSpace[0].(*entity.EntInsert)
	if !ok || insert.TypeName != "MINSERT" {
		t.Fatalf("MINSERT 类型未在实体结构中保留: %T %+v", doc.ModelSpace[0], insert)
	}

	var dxf bytes.Buffer
	if err := drawing.WriteDXF(doc, &dxf); err == nil || !strings.Contains(err.Error(), "MINSERT") {
		t.Fatalf("WriteDXF 应明确报告 MINSERT 不支持，err=%v", err)
	}
	var dwg bytes.Buffer
	if err := WriteDwg(doc, &dwg); err == nil || !strings.Contains(err.Error(), "MINSERT") {
		t.Fatalf("WriteDwg 应明确报告 MINSERT 不支持，err=%v", err)
	}
}
