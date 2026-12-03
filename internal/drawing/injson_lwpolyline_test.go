package drawing

import (
	"fmt"
	"testing"

	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestParseJSONLwPolylineDWGClosedFlag 确认 gold DWG flag 的 0x200 闭合位会映射到规范化状态，且不与 DXF bit 0 混淆。
func TestParseJSONLwPolylineDWGClosedFlag(t *testing.T) {
	// 测试矩阵覆盖 DWG 闭合位、DXF 闭合位以及未闭合标志，顶点首尾不重合以排除几何推断。
	cases := []struct {
		name       string
		flag       uint16
		wantClosed bool
	}{
		{name: "open", flag: 0, wantClosed: false},
		{name: "dxf_bit_zero_is_not_dwg_closed", flag: 0x001, wantClosed: false},
		{name: "dwg_closed", flag: 0x200, wantClosed: true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s_%#x", tc.name, tc.flag), func(t *testing.T) {
			// gold JSON 的 flag 是 DWG 原始标志值；0x200 表示闭合。
			raw := []byte(fmt.Sprintf(`{"FILEHEADER":{"version":"AC1015"},"OBJECTS":[{"entity":"LWPOLYLINE","handle":[0,1,17],"flag":%d,"points":[[0,0],[1,0],[1,1]]}]}`, tc.flag))
			doc, err := ParseJSON(raw)
			if err != nil {
				t.Fatalf("ParseJSON() error = %v", err)
			}
			polyline, ok := doc.ByHandle[17].(*entity.EntLwPolyline)
			if !ok {
				t.Fatalf("handle 17 实体类型错误: %T", doc.ByHandle[17])
			}
			if polyline.Flags != tc.flag {
				t.Errorf("原始 flag = %#x, want %#x", polyline.Flags, tc.flag)
			}
			if polyline.Closed != tc.wantClosed || polyline.IsClosed() != tc.wantClosed {
				t.Errorf("闭合状态 closed=%t IsClosed()=%t, want %t", polyline.Closed, polyline.IsClosed(), tc.wantClosed)
			}
		})
	}
}
