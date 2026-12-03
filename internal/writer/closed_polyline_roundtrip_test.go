package writer

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestClosedLwPolylineDXFDWGWriteRoundTrip 验证 DXF 组码 70 bit 0 与 DWG 位流 0x200 在解析和再写出中保持独立。
func TestClosedLwPolylineDXFDWGWriteRoundTrip(t *testing.T) {
	polyline := &entity.EntLwPolyline{
		Closed:   true,
		Vertices: []entity.Point2{{}, {X: 10}, {X: 10, Y: 10}},
		Bulges:   []float64{0, 0, 0},
	}
	source := fwdSynthDoc(t, polyline)
	var dxf bytes.Buffer
	if err := drawing.WriteDXF(source, &dxf); err != nil {
		t.Fatalf("写出初始 DXF 失败: %v", err)
	}
	dxfDoc, err := drawing.ParseDXF(dxf.Bytes())
	if err != nil {
		t.Fatalf("解析初始 DXF 失败: %v", err)
	}
	dxfPolyline := requireLwPolyline(t, dxfDoc)
	if !dxfPolyline.Closed || dxfPolyline.Flags != 1 {
		t.Fatalf("DXF 组码 70 闭合位未归一化: closed=%t flags=%#x", dxfPolyline.Closed, dxfPolyline.Flags)
	}
	assertClosedAudit(t, dxfDoc)

	var dwg bytes.Buffer
	if err := WriteDwg(dxfDoc, &dwg); err != nil {
		t.Fatalf("DXF 转 DWG 失败: %v", err)
	}
	dwgDoc, err := drawing.Parse(dwg.Bytes())
	if err != nil {
		t.Fatalf("解析生成的 DWG 失败: %v", err)
	}
	dwgPolyline := requireLwPolyline(t, dwgDoc)
	if !dwgPolyline.Closed || dwgPolyline.Flags&0x200 == 0 || dwgPolyline.Flags&1 != 0 {
		t.Fatalf("DWG 闭合位与 DXF 标志混淆: closed=%t flags=%#x", dwgPolyline.Closed, dwgPolyline.Flags)
	}
	assertClosedAudit(t, dwgDoc)

	var rewrittenDXF bytes.Buffer
	if err := drawing.WriteDXF(dwgDoc, &rewrittenDXF); err != nil {
		t.Fatalf("解析后再写出 DXF 失败: %v", err)
	}
	rewrittenDXFDoc, err := drawing.ParseDXF(rewrittenDXF.Bytes())
	if err != nil {
		t.Fatalf("回读再写出的 DXF 失败: %v", err)
	}
	rewrittenDXFPolyline := requireLwPolyline(t, rewrittenDXFDoc)
	if !rewrittenDXFPolyline.Closed || rewrittenDXFPolyline.Flags != 1 {
		t.Fatalf("DWG 再写 DXF 未恢复组码 70 bit 0: closed=%t flags=%#x", rewrittenDXFPolyline.Closed, rewrittenDXFPolyline.Flags)
	}
	assertClosedAudit(t, rewrittenDXFDoc)

	var rewrittenDWG bytes.Buffer
	if err := WriteDwg(dwgDoc, &rewrittenDWG); err != nil {
		t.Fatalf("解析后再写出 DWG 失败: %v", err)
	}
	rewrittenDWGDoc, err := drawing.Parse(rewrittenDWG.Bytes())
	if err != nil {
		t.Fatalf("回读再写出的 DWG 失败: %v", err)
	}
	rewrittenDWGPolyline := requireLwPolyline(t, rewrittenDWGDoc)
	if !rewrittenDWGPolyline.Closed || rewrittenDWGPolyline.Flags&0x200 == 0 || rewrittenDWGPolyline.Flags&1 != 0 {
		t.Fatalf("DWG 再写未保留独立的 0x200 闭合位: closed=%t flags=%#x", rewrittenDWGPolyline.Closed, rewrittenDWGPolyline.Flags)
	}
}

// requireLwPolyline 从解析结果中取出唯一的 LWPOLYLINE。
func requireLwPolyline(t *testing.T, doc *drawing.Document) *entity.EntLwPolyline {
	t.Helper()
	var found *entity.EntLwPolyline
	for _, ent := range doc.ModelSpace {
		if polyline, ok := ent.(*entity.EntLwPolyline); ok {
			if found != nil {
				t.Fatal("文档包含多个 LWPOLYLINE")
			}
			found = polyline
		}
	}
	if found == nil {
		t.Fatal("文档缺少 LWPOLYLINE")
	}
	return found
}

// assertClosedAudit 验证结构化审计输出中的 closed 字段反映归一化状态。
func assertClosedAudit(t *testing.T, doc *drawing.Document) {
	t.Helper()
	dump, err := drawing.DumpEntitiesDoc(doc)
	if err != nil {
		t.Fatalf("导出闭合审计失败: %v", err)
	}
	var rows []drawing.DumpEntityRow
	if err := json.Unmarshal([]byte(dump), &rows); err != nil {
		t.Fatalf("解析闭合审计失败: %v", err)
	}
	for _, row := range rows {
		if row.Type == "LWPOLYLINE" {
			if row.DXF["closed"] != true {
				t.Fatalf("审计 closed 未反映闭合状态: %+v", row.DXF)
			}
			return
		}
	}
	t.Fatal("审计输出缺少 LWPOLYLINE")
}
