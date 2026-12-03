package render

import (
	"math"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestTessLwPolylineClosedSmallScaleBulge 验证显式闭合状态会渲染末段且不按固定弦长阈值丢弃小弧。
func TestTessLwPolylineClosedSmallScaleBulge(t *testing.T) {
	polyline := &entity.EntLwPolyline{
		Closed:   true,
		Vertices: []entity.Point2{{}, {X: 1e-13}, {Y: 1e-13}},
		Bulges:   []float64{0, 0, 1},
	}
	strokes := drawing.TessLwPolyline(polyline, drawing.IdentityXform())
	if len(strokes) < 4 {
		t.Fatalf("闭合小尺度 bulge 未渲染为弧: strokes=%d", len(strokes))
	}
	last := strokes[len(strokes)-1]
	if math.Hypot(last.X2, last.Y2) > 1e-27 {
		t.Fatalf("显式闭合末段未回到首点: %+v", last)
	}
}
