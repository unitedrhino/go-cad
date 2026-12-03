package geojson

import (
	"bytes"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
)

// TestParseJSONNonDefaultExtrusionsAreSkipped 验证 JSON 来源实体的非默认方向不会被误写成 XY 几何。
func TestParseJSONNonDefaultExtrusionsAreSkipped(t *testing.T) {
	source := []byte(`{"FILEHEADER":{"version":"AC1015"},"OBJECTS":[
		{"entity":"LINE","handle":[0,1,1],"start":[0,0,0],"end":[1,1,0],"extrusion":[1,0,0]},
		{"entity":"CIRCLE","handle":[0,1,2],"center":[0,0,0],"radius":2,"extrusion":[0,1,0]},
		{"entity":"ARC","handle":[0,1,3],"center":[0,0,0],"radius":2,"start_angle":0,"end_angle":1,"extrusion":[0,0,-1]},
		{"entity":"POINT","handle":[0,1,4],"location":[1,2,0],"extrusion":[-1,0,0]},
		{"entity":"ELLIPSE","handle":[0,1,5],"center":[0,0,0],"sm_axis":[2,0,0],"axis_ratio":0.5,"start_angle":0,"end_angle":6.28,"extrusion":[0,-1,0]},
		{"entity":"LWPOLYLINE","handle":[0,1,6],"flag":0,"points":[[0,0],[1,0]],"extrusion":[0,0,-1]}
	]}`)
	doc, err := drawing.ParseJSON(source)
	if err != nil {
		t.Fatalf("ParseJSON 失败: %v", err)
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatalf("GeoJSON 导出失败: %v", err)
	}
	if stats.Complete {
		t.Fatal("非默认 extrusion 实体被当作完整 XY 几何导出")
	}
	for _, name := range []string{"LINE", "CIRCLE", "ARC", "POINT", "ELLIPSE", "LWPOLYLINE"} {
		if stats.Skipped[name] != 1 {
			t.Errorf("%s 跳过数 = %d, want 1", name, stats.Skipped[name])
		}
	}
	for _, diagnostic := range stats.Diagnostics {
		if diagnostic.Code != "non_default_ocs" {
			t.Errorf("诊断代码 = %q, want non_default_ocs", diagnostic.Code)
		}
	}
}
