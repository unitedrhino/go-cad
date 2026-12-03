package drawing

import (
	"testing"

	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestParseJSONPreservesEntityExtrusion 验证 ParseJSON 保留曲线与多段线的非默认挤出方向。
func TestParseJSONPreservesEntityExtrusion(t *testing.T) {
	source := []byte(`{"FILEHEADER":{"version":"AC1015"},"OBJECTS":[
		{"entity":"LINE","handle":[0,1,1],"start":[0,0,0],"end":[1,1,0],"extrusion":[1,0,0]},
		{"entity":"CIRCLE","handle":[0,1,2],"center":[0,0,0],"radius":2,"extrusion":[0,1,0]},
		{"entity":"ARC","handle":[0,1,3],"center":[0,0,0],"radius":2,"start_angle":0,"end_angle":1,"extrusion":[0,0,-1]},
		{"entity":"POINT","handle":[0,1,4],"location":[1,2,0],"extrusion":[-1,0,0]},
		{"entity":"ELLIPSE","handle":[0,1,5],"center":[0,0,0],"sm_axis":[2,0,0],"axis_ratio":0.5,"start_angle":0,"end_angle":6.28,"extrusion":[0,-1,0]},
		{"entity":"LWPOLYLINE","handle":[0,1,6],"flag":0,"points":[[0,0],[1,0]],"extrusion":[0,0,-1]}
	]}`)
	doc, err := ParseJSON(source)
	if err != nil {
		t.Fatalf("ParseJSON() error = %v", err)
	}
	if len(doc.ModelSpace) != 6 {
		t.Fatalf("模型空间实体数 = %d, want 6", len(doc.ModelSpace))
	}
	byHandle := make(map[uint64]any, len(doc.ModelSpace))
	for _, ent := range doc.ModelSpace {
		byHandle[entity.EntityBase(ent).Handle] = ent
	}
	wants := map[uint64]entity.Point3{
		1: {X: 1},
		2: {Y: 1},
		3: {Z: -1},
		4: {X: -1},
		5: {Y: -1},
		6: {Z: -1},
	}
	for handle, want := range wants {
		got := byHandle[handle]
		if got == nil {
			t.Errorf("handle %d 实体缺失", handle)
			continue
		}
		var extrusion entity.Point3
		switch e := got.(type) {
		case *entity.EntLine, *entity.EntCircle, *entity.EntArc, *entity.EntPoint:
			base := entity.EntityBase(e)
			values, ok := base.Extra["extrusion"].([]float64)
			if !ok || len(values) != 3 {
				t.Errorf("handle %d extrusion 扩展字段无效: %#v", handle, base.Extra["extrusion"])
				continue
			}
			extrusion = entity.Point3{X: values[0], Y: values[1], Z: values[2]}
		case *entity.EntEllipse:
			extrusion = e.Extrusion
		case *entity.EntLwPolyline:
			extrusion = e.Extrusion
		default:
			t.Errorf("handle %d 实体类型错误: %T", handle, got)
			continue
		}
		if extrusion != want {
			t.Errorf("handle %d extrusion = %+v, want %+v", handle, extrusion, want)
		}
	}
}
