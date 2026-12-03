// geojson_spline_parse_test.go 验证 JSON/DXF 中的有理 SPLINE 经解析后可导出为 GeoJSON 曲线。
package cad

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/unitedrhino/go-cad/internal/entity"
)

// TestWriteGeoJSONRationalSplineFromJSON 验证 ParseJSON 保留 rational 标志与权重，并导出正确的有理四分之一圆。
func TestWriteGeoJSONRationalSplineFromJSON(t *testing.T) {
	doc, err := ParseJSON([]byte(`{
		"OBJECTS": [{
			"entity": "SPLINE", "handle": [0, 1, 16], "scenario": 1, "degree": 2,
			"rational": 1, "knots": [0, 0, 0, 1, 1, 1],
			"control_points": [[1, 0, 0], [1, 1, 0], [0, 1, 0]],
			"weights": [1, 0.7071067811865476, 1]
		}]
	}`))
	if err != nil {
		t.Fatalf("ParseJSON 失败: %v", err)
	}
	spline := parsedRationalSpline(t, doc)
	if !spline.Rational {
		t.Fatal("ParseJSON 丢失 SPLINE rational 标志")
	}
	if len(spline.Weights) != 3 || math.Abs(spline.Weights[1]-math.Sqrt(0.5)) > 1e-12 {
		t.Fatalf("ParseJSON SPLINE 权重不符: %v", spline.Weights)
	}
	assertGeoJSONQuarterCircle(t, doc)
}

// TestWriteGeoJSONRationalSplineFromDXF 验证 ParseDXF 读取 70 rational 标志与重复 41 权重组码，并导出正确的有理四分之一圆。
func TestWriteGeoJSONRationalSplineFromDXF(t *testing.T) {
	source := []byte("0\nSECTION\n2\nHEADER\n9\n$ACADVER\n1\nAC1015\n0\nENDSEC\n" +
		"0\nSECTION\n2\nENTITIES\n" +
		"0\nSPLINE\n5\n10\n100\nAcDbEntity\n8\n0\n100\nAcDbSpline\n" +
		"210\n0\n220\n0\n230\n1\n70\n4\n71\n2\n72\n6\n73\n3\n74\n0\n" +
		"40\n0\n40\n0\n40\n0\n40\n1\n40\n1\n40\n1\n" +
		"41\n1\n41\n0.7071067811865476\n41\n1\n" +
		"10\n1\n20\n0\n30\n0\n10\n1\n20\n1\n30\n0\n10\n0\n20\n1\n30\n0\n" +
		"0\nENDSEC\n0\nEOF\n")
	doc, err := ParseDXF(source)
	if err != nil {
		t.Fatalf("ParseDXF 失败: %v", err)
	}
	spline := parsedRationalSpline(t, doc)
	if !spline.Rational {
		t.Fatal("ParseDXF 丢失 SPLINE rational 标志")
	}
	if len(spline.Weights) != 3 || math.Abs(spline.Weights[1]-math.Sqrt(0.5)) > 1e-12 {
		t.Fatalf("ParseDXF 未保留 SPLINE 41 组码权重: %v", spline.Weights)
	}
	assertGeoJSONQuarterCircle(t, doc)
}

// parsedRationalSpline 返回文档模型空间内唯一的样条实体。
func parsedRationalSpline(t *testing.T, doc *Document) *entity.EntSpline {
	t.Helper()
	if len(doc.ModelSpace) != 1 {
		t.Fatalf("模型空间实体数 = %d, want 1", len(doc.ModelSpace))
	}
	spline, ok := doc.ModelSpace[0].(*entity.EntSpline)
	if !ok {
		t.Fatalf("模型空间实体类型 = %T, want *entity.EntSpline", doc.ModelSpace[0])
	}
	return spline
}

// assertGeoJSONQuarterCircle 验证 WriteGeoJSON 成功输出位于单位圆上的有理四分之一圆折线。
func assertGeoJSONQuarterCircle(t *testing.T, doc *Document) {
	t.Helper()
	var output bytes.Buffer
	stats, err := WriteGeoJSON(doc, &output, GeoJSONOptions{
		Mode:           GeoJSONModeCAD,
		CurveTolerance: 0.005,
	})
	if err != nil {
		t.Fatalf("WriteGeoJSON 失败: %v", err)
	}
	if !stats.Complete || stats.Exported["SPLINE"] != 1 {
		t.Fatalf("有理 SPLINE 未完整导出: %+v", stats)
	}
	var result struct {
		Features []struct {
			Geometry struct {
				Type        string       `json:"type"`
				Coordinates [][2]float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatalf("GeoJSON 解码失败: %v", err)
	}
	if len(result.Features) != 1 || result.Features[0].Geometry.Type != "LineString" {
		t.Fatalf("GeoJSON Feature 结构不符: %+v", result.Features)
	}
	coordinates := result.Features[0].Geometry.Coordinates
	if len(coordinates) < 3 {
		t.Fatalf("有理四分之一圆未按精度离散: %v", coordinates)
	}
	if math.Abs(coordinates[0][0]-1) > 1e-12 || math.Abs(coordinates[0][1]) > 1e-12 ||
		math.Abs(coordinates[len(coordinates)-1][0]) > 1e-12 || math.Abs(coordinates[len(coordinates)-1][1]-1) > 1e-12 {
		t.Fatalf("四分之一圆端点不符: %v", coordinates)
	}
	for i, point := range coordinates {
		if math.Abs(math.Hypot(point[0], point[1])-1) > 1e-8 {
			t.Fatalf("第 %d 个输出点偏离预期有理单位圆: %v", i, point)
		}
	}
}
