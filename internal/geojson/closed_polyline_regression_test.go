package geojson

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestWriteSmallScaleClosedBulgePreservesClosingEdge 验证小尺度闭合 bulge 不受固定绝对容差影响。
func TestWriteSmallScaleClosedBulgePreservesClosingEdge(t *testing.T) {
	polyline := &entity.EntLwPolyline{
		BaseEntity: entity.BaseEntity{Handle: 0x301},
		Closed:     true,
		Vertices:   []entity.Point2{{}, {X: 1e-12}, {Y: 1e-12}},
		Bulges:     []float64{0, 0, 0.5},
	}
	var output bytes.Buffer
	stats, err := Write(&drawing.Document{ModelSpace: []any{polyline}}, &output, Options{
		Mode:           CoordinateModeCAD,
		CurveTolerance: 1e-14,
	})
	if err != nil || !stats.Complete || stats.Exported["LWPOLYLINE"] != 1 {
		t.Fatalf("小尺度闭合 bulge 导出失败: stats=%+v err=%v", stats, err)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	if len(features) != 1 {
		t.Fatalf("应导出一个闭合多段线要素: %+v", features)
	}
	var coordinates [][2]float64
	if err := json.Unmarshal(features[0].Geometry.Coordinates, &coordinates); err != nil {
		t.Fatal(err)
	}
	if len(coordinates) < 5 || coordinates[0] != coordinates[len(coordinates)-1] {
		t.Fatalf("小尺度闭合末段未离散到首点: %v", coordinates)
	}
	if coordinates[len(coordinates)-2] == coordinates[0] {
		t.Fatalf("小尺度闭合 bulge 未产生弧线采样点: %v", coordinates)
	}
}

// TestWriteRepeatedClosedEndpointReportsTerminalBulge 验证重复首尾点的末端退化 bulge 会沿用部分几何诊断。
func TestWriteRepeatedClosedEndpointReportsTerminalBulge(t *testing.T) {
	polyline := &entity.EntLwPolyline{
		BaseEntity: entity.BaseEntity{Handle: 0x302},
		Closed:     true,
		Vertices:   []entity.Point2{{}, {X: 1}, {}},
		Bulges:     []float64{0, 0, 0.5},
	}
	var output bytes.Buffer
	stats, err := Write(&drawing.Document{ModelSpace: []any{polyline}}, &output, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Exported["LWPOLYLINE"] != 1 || stats.Skipped["LWPOLYLINE"] != 0 {
		t.Fatalf("末端退化 bulge 应保留其余几何并标为不完整: stats=%+v err=%v", stats, err)
	}
	if len(stats.Diagnostics) != 1 || stats.Diagnostics[0].Code != "degenerate_bulge_segment_omitted" || stats.Diagnostics[0].Handle != "302" {
		t.Fatalf("末端退化 bulge 缺少对应诊断: %+v", stats.Diagnostics)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	if len(features) != 1 {
		t.Fatalf("退化 bulge 以外的几何未导出: %+v", features)
	}
	var coordinates [][2]float64
	if err := json.Unmarshal(features[0].Geometry.Coordinates, &coordinates); err != nil {
		t.Fatal(err)
	}
	if len(coordinates) != 3 || coordinates[0] != coordinates[len(coordinates)-1] {
		t.Fatalf("其余闭合折线几何未保留: %v", coordinates)
	}
}
