package writer

import (
	"bytes"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestDXFWritePreservesParsedExtrusions 验证 DXF 新解析的实体方向经 DXF 写出后仍可回读。
func TestDXFWritePreservesParsedExtrusions(t *testing.T) {
	source := []byte(`  0
SECTION
  2
ENTITIES
  0
LINE
  5
1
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
210
1
220
0
230
0
  0
CIRCLE
  5
2
  8
0
 10
0
 20
0
 40
2
210
0
220
1
230
0
  0
ARC
  5
3
  8
0
 10
0
 20
0
 40
2
 50
0
 51
90
210
0
220
0
230
-1
  0
POINT
  5
4
  8
0
 10
1
 20
2
210
0
220
-1
230
0
  0
ELLIPSE
  5
5
  8
0
 10
0
 20
0
 11
0
 21
2
 40
0.5
 41
0
 42
6.28
210
-1
220
0
230
0
  0
LWPOLYLINE
  5
6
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
1
 20
0
210
0
220
0
230
-1
  0
POLYLINE
  5
7
  8
0
 66
1
 70
0
210
1
220
0
230
0
  0
VERTEX
  5
8
  8
0
 10
0
 20
0
 30
0
  0
VERTEX
  5
9
  8
0
 10
1
 20
0
 30
0
  0
SEQEND
  5
A
  0
ENDSEC
  0
EOF
`)
	doc, err := drawing.ParseDXF(source)
	if err != nil {
		t.Fatalf("解析源 DXF 失败: %v", err)
	}
	want := map[string]entity.Point3{
		"LINE":        {X: 1},
		"CIRCLE":      {Y: 1},
		"ARC":         {Z: -1},
		"POINT":       {Y: -1},
		"ELLIPSE":     {X: -1},
		"LWPOLYLINE":  {Z: -1},
		"POLYLINE_2D": {X: 1},
	}
	assertEntityExtrusions(t, doc, want)

	var encoded bytes.Buffer
	if err := drawing.WriteDXF(doc, &encoded); err != nil {
		t.Fatalf("写出 DXF 失败: %v", err)
	}
	got, err := drawing.ParseDXF(encoded.Bytes())
	if err != nil {
		t.Fatalf("回读 DXF 失败: %v", err)
	}
	assertEntityExtrusions(t, got, want)
}

// TestJSONExtrusionDirectionsSurviveDWGRoundtrip 验证 ParseJSON 的实体方向经 DWG 写出和回读后保持。
func TestJSONExtrusionDirectionsSurviveDWGRoundtrip(t *testing.T) {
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
	want := map[string]entity.Point3{
		"LINE":       {X: 1},
		"CIRCLE":     {Y: 1},
		"ARC":        {Z: -1},
		"POINT":      {X: -1},
		"ELLIPSE":    {Y: -1},
		"LWPOLYLINE": {Z: -1},
	}
	var encoded bytes.Buffer
	if err := WriteDwg(doc, &encoded); err != nil {
		t.Fatalf("WriteDwg 失败: %v", err)
	}
	got, err := drawing.Parse(encoded.Bytes())
	if err != nil {
		t.Fatalf("回读 DWG 失败: %v", err)
	}
	assertEntityExtrusions(t, got, want)
}

// assertEntityExtrusions 按内部实体类型提取挤出方向并与期望值逐项比较。
func assertEntityExtrusions(t *testing.T, doc *drawing.Document, wants map[string]entity.Point3) {
	t.Helper()
	got := make(map[string]entity.Point3)
	for _, value := range doc.ModelSpace {
		base := entity.EntityBase(value)
		name := ""
		var extrusion entity.Point3
		switch e := value.(type) {
		case *entity.EntLine:
			name = "LINE"
			extrusion = extraExtrusion(base)
		case *entity.EntCircle:
			name = "CIRCLE"
			extrusion = extraExtrusion(base)
		case *entity.EntArc:
			name = "ARC"
			extrusion = extraExtrusion(base)
		case *entity.EntPoint:
			name = "POINT"
			extrusion = extraExtrusion(base)
		case *entity.EntEllipse:
			name = "ELLIPSE"
			extrusion = e.Extrusion
		case *entity.EntLwPolyline:
			name = "LWPOLYLINE"
			extrusion = e.Extrusion
		case *entity.EntPolyline2d:
			name = "POLYLINE_2D"
			extrusion = e.Extrusion
		}
		if name != "" {
			got[name] = extrusion
		}
	}
	if len(got) != len(wants) {
		t.Fatalf("含方向实体数 = %d, want %d; got=%+v", len(got), len(wants), got)
	}
	for name, want := range wants {
		if extrusion, ok := got[name]; !ok || extrusion != want {
			t.Errorf("%s extrusion = %+v, present=%t, want %+v", name, extrusion, ok, want)
		}
	}
}

// extraExtrusion 从公共扩展字段读取 LINE、CIRCLE、ARC、POINT 的挤出方向。
func extraExtrusion(base *entity.BaseEntity) entity.Point3 {
	if base == nil || base.Extra == nil {
		return entity.Point3{}
	}
	values, ok := base.Extra["extrusion"].([]float64)
	if !ok || len(values) != 3 {
		return entity.Point3{}
	}
	return entity.Point3{X: values[0], Y: values[1], Z: values[2]}
}
