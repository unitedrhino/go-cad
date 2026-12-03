package geojson

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
	"github.com/unitedrhino/go-cad/internal/object"
)

type decodedFeatureCollection struct {
	Type     string `json:"type"`
	Features []struct {
		ID       string `json:"id"`
		Geometry struct {
			Type        string          `json:"type"`
			Coordinates json.RawMessage `json:"coordinates"`
		} `json:"geometry"`
		Properties struct {
			EntityType   string   `json:"entity_type"`
			SourceHandle string   `json:"source_handle"`
			SourceIndex  uint64   `json:"source_index"`
			Layer        string   `json:"layer"`
			LayerHandle  string   `json:"layer_handle"`
			BlockPath    []string `json:"block_path"`
		} `json:"properties"`
	} `json:"features"`
}

// TestWritePointLineAndCoordinateModes 验证点线属性、句柄图层、坐标模式与 RFC 7946 输出结构。
func TestWritePointLineAndCoordinateModes(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{
			&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 0xA, Layer: 0x20}, Location: entity.Point3{X: 12.5, Y: 7}},
			&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 0xB, Layer: 0x20}, Start: entity.Point3{X: 1, Y: 2}, End: entity.Point3{X: 3, Y: 4}},
		},
		LayerColors: map[uint64]drawing.LayerColor{0x20: {Name: "pipes"}},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeWGS84, Transform: identityTransform})
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Complete || stats.Exported["POINT"] != 1 || stats.Exported["LINE"] != 1 {
		t.Fatalf("导出统计不符: %+v", stats)
	}
	decoded := decodeFeatures(t, output.Bytes())
	if decoded.Type != "FeatureCollection" || len(decoded.Features) != 2 {
		t.Fatalf("GeoJSON 顶层结构不符: %+v", decoded)
	}
	if decoded.Features[0].Properties.SourceHandle != "a" || decoded.Features[0].Properties.Layer != "pipes" || decoded.Features[0].Properties.LayerHandle != "20" {
		t.Fatalf("Feature 源属性不符: %+v", decoded.Features[0].Properties)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["crs"]; ok {
		t.Fatal("RFC 7946 输出不应包含旧式 crs 字段")
	}
	if _, err := Write(doc, &bytes.Buffer{}, Options{Mode: CoordinateModeWGS84}); err == nil {
		t.Fatal("WGS 84 模式未显式提供转换函数时应失败")
	}
	if _, err := Write(doc, &bytes.Buffer{}, Options{}); err == nil {
		t.Fatal("未显式选择坐标模式时应失败")
	}
	var local bytes.Buffer
	if _, err := Write(doc, &local, Options{Mode: CoordinateModeCAD}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(local.Bytes(), []byte(`"coordinates":[12.5,7]`)) {
		t.Fatalf("CAD 本地坐标被意外转换: %s", local.String())
	}
}

// TestWriteClosedBulgeAndCurveBudget 验证闭合 bulge 多段线回到起点并报告无法满足的曲线顶点预算。
func TestWriteClosedBulgeAndCurveBudget(t *testing.T) {
	doc := &drawing.Document{ModelSpace: []any{
		&entity.EntLwPolyline{
			BaseEntity: entity.BaseEntity{Handle: 1},
			Closed:     true,
			Vertices:   []entity.Point2{{X: 0, Y: 0}, {X: 4, Y: 0}, {X: 4, Y: 4}},
			Bulges:     []float64{0, 0, 1},
		},
	}}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.01})
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Complete {
		t.Fatalf("有效闭合 bulge 多段线不应产生诊断: %+v", stats)
	}
	decoded := decodeFeatures(t, output.Bytes())
	var points [][2]float64
	if err := json.Unmarshal(decoded.Features[0].Geometry.Coordinates, &points); err != nil {
		t.Fatal(err)
	}
	if len(points) < 10 || points[0] != points[len(points)-1] {
		t.Fatalf("闭合曲线顶点或首尾闭合不符: %d 点，首尾=%v/%v", len(points), points[0], points[len(points)-1])
	}
	circle := &drawing.Document{ModelSpace: []any{&entity.EntCircle{BaseEntity: entity.BaseEntity{Handle: 2}, Radius: 1}}}
	stats, err = Write(circle, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.0001, MaxVerticesPerFeature: 4})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Complete || stats.Skipped["CIRCLE"] != 1 || len(stats.Diagnostics) == 0 || stats.Diagnostics[0].Code != "vertex_limit_exceeded" {
		t.Fatalf("顶点预算不足未形成诊断: %+v", stats)
	}
	largeCircle := &drawing.Document{ModelSpace: []any{&entity.EntCircle{BaseEntity: entity.BaseEntity{Handle: 3}, Radius: 1e300}}}
	stats, err = Write(largeCircle, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD, CurveTolerance: 1e-9, MaxVerticesPerFeature: 4})
	if err != nil || stats.Complete || stats.Diagnostics[0].Code != "vertex_limit_exceeded" {
		t.Fatalf("极端曲线半径未按顶点上限诊断: stats=%+v err=%v", stats, err)
	}
}

// TestWriteScaledCurveToleranceAndTotalBudget 验证块缩放后的弦高误差与累计顶点预算。
func TestWriteScaledCurveToleranceAndTotalBudget(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntInsert{
			BaseEntity: entity.BaseEntity{Handle: 1},
			Position:   entity.Point3{}, Scale: entity.Point3{X: 100, Y: 100, Z: 1}, BlockHeader: 2,
		}},
		Blocks:       map[uint64][]any{2: {&entity.EntCircle{BaseEntity: entity.BaseEntity{Handle: 3}, Radius: 1}}},
		InternalObjs: map[uint64]*object.ObjGeneric{2: blockObject("scaled", []float64{0, 0, 0})},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.1})
	if err != nil || !stats.Complete {
		t.Fatalf("缩放圆导出失败: stats=%+v err=%v", stats, err)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	var coords [][2]float64
	if err := json.Unmarshal(features[0].Geometry.Coordinates, &coords); err != nil {
		t.Fatal(err)
	}
	maxSagitta := 100 * (1 - math.Cos(math.Pi/float64(len(coords)-1)))
	if maxSagitta > 0.1+1e-9 {
		t.Fatalf("块缩放后弦高误差超过选项: vertices=%d sagitta=%g", len(coords), maxSagitta)
	}
	points := &drawing.Document{ModelSpace: []any{
		&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 4}, Location: entity.Point3{X: 1}},
		&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 5}, Location: entity.Point3{X: 2}},
		&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 6}, Location: entity.Point3{X: 3}},
	}}
	var partial bytes.Buffer
	stats, err = Write(points, &partial, Options{Mode: CoordinateModeCAD, MaxTotalVertices: 2})
	if err != nil || stats.Complete || stats.Skipped["POINT"] != 1 || stats.Diagnostics[len(stats.Diagnostics)-1].Code != "total_vertex_budget_exceeded" {
		t.Fatalf("总顶点预算未阻止后续要素: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, partial.Bytes())
	if len(decoded.Features) != 2 {
		t.Fatalf("总顶点预算后输出要素数不符: %d", len(decoded.Features))
	}
}

// TestWriteSplineRejectsDiscontinuityAndHighDegree 验证断裂节点与高阶样条不会被误连或声称精度合格。
func TestWriteSplineRejectsDiscontinuityAndHighDegree(t *testing.T) {
	discontinuous := &entity.EntSpline{
		BaseEntity:    entity.BaseEntity{Handle: 1},
		Scenario:      1,
		Degree:        1,
		ControlPoints: []entity.Point3{{X: 0}, {X: 1}, {X: 5, Y: 5}, {X: 6, Y: 5}},
		Knots:         []float64{0, 0, 1, 1, 2, 2},
	}
	highDegree := &entity.EntSpline{
		BaseEntity:    entity.BaseEntity{Handle: 2},
		Scenario:      1,
		Degree:        4,
		ControlPoints: []entity.Point3{{}, {X: 1}, {X: 2}, {X: 3}, {X: 4}},
		Knots:         []float64{0, 0, 0, 0, 0, 1, 1, 1, 1, 1},
	}
	doc := &drawing.Document{ModelSpace: []any{discontinuous, highDegree}}
	stats, err := Write(doc, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["SPLINE"] != 2 {
		t.Fatalf("不可靠 SPLINE 应诊断跳过: stats=%+v err=%v", stats, err)
	}
	codes := map[string]bool{}
	for _, diagnostic := range stats.Diagnostics {
		codes[diagnostic.Code] = true
	}
	if !codes["discontinuous_spline"] || !codes["spline_degree_unsupported"] {
		t.Fatalf("SPLINE 异常缺少诊断代码: %+v", stats.Diagnostics)
	}
}

// TestWriteBulgeUsesSourceCoordinates 验证 bulge 先在源坐标离散，再只应用一次块仿射变换。
func TestWriteBulgeUsesSourceCoordinates(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntInsert{
			BaseEntity: entity.BaseEntity{Handle: 0x10},
			Position:   entity.Point3{X: 10, Y: 20}, Scale: entity.Point3{X: 2, Y: 3, Z: 1}, Rotation: math.Pi / 2, BlockHeader: 1,
		}},
		Blocks: map[uint64][]any{1: {&entity.EntLwPolyline{
			BaseEntity: entity.BaseEntity{Handle: 0x11},
			Vertices:   []entity.Point2{{X: 0, Y: 0}, {X: 1, Y: 0}},
			Bulges:     []float64{1, 0},
		}}},
		InternalObjs: map[uint64]*object.ObjGeneric{1: blockObject("arc", []float64{0, 0, 0})},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.01})
	if err != nil || !stats.Complete {
		t.Fatalf("块内 bulge 导出失败: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	var points [][2]float64
	if err := json.Unmarshal(decoded.Features[0].Geometry.Coordinates, &points); err != nil {
		t.Fatal(err)
	}
	if points[0] != [2]float64{10, 20} || points[len(points)-1] != [2]float64{10, 22} || points[len(points)/2] != [2]float64{11.5, 21} {
		t.Fatalf("bulge 仿射变换不符: %v", points)
	}
}

// TestWriteNonDefaultOCS 验证无法可靠投影的 OCS/挤出方向明确跳过。
func TestWriteNonDefaultOCS(t *testing.T) {
	doc := &drawing.Document{ModelSpace: []any{
		&entity.EntCircle{BaseEntity: entity.BaseEntity{Handle: 1, Extra: map[string]any{"extrusion": []float64{1, 0, 0}}}, Center: entity.Point3{}, Radius: 2},
	}}
	stats, err := Write(doc, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["CIRCLE"] != 1 || stats.Diagnostics[0].Code != "non_default_ocs" {
		t.Fatalf("非默认 OCS 未被报告: stats=%+v err=%v", stats, err)
	}
}

// TestWriteSplineControlAndFitModes 验证控制点 SPLINE 离散并明确诊断拟合点 SPLINE。
func TestWriteSplineControlAndFitModes(t *testing.T) {
	control := &drawing.Document{ModelSpace: []any{&entity.EntSpline{
		BaseEntity:    entity.BaseEntity{Handle: 1},
		Scenario:      1,
		Degree:        1,
		ControlPoints: []entity.Point3{{X: 0, Y: 0}, {X: 10, Y: 0}},
		Knots:         []float64{0, 0, 1, 1},
	}}}
	var output bytes.Buffer
	stats, err := Write(control, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.01})
	if err != nil || !stats.Complete {
		t.Fatalf("控制点 SPLINE 导出失败: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	var points [][2]float64
	if err := json.Unmarshal(decoded.Features[0].Geometry.Coordinates, &points); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(points, [][2]float64{{0, 0}, {10, 0}}) {
		t.Fatalf("直线控制点 SPLINE 不符: %v", points)
	}
	fitWithControl := &drawing.Document{ModelSpace: []any{&entity.EntSpline{
		BaseEntity:    entity.BaseEntity{Handle: 2},
		Scenario:      2,
		Degree:        1,
		ControlPoints: []entity.Point3{{X: 0, Y: 0}, {X: 10, Y: 0}},
		Knots:         []float64{0, 0, 1, 1},
		FitPoints:     []entity.Point3{{X: 100, Y: 100}, {X: 200, Y: 200}},
	}}}
	var fitOutput bytes.Buffer
	stats, err = Write(fitWithControl, &fitOutput, Options{Mode: CoordinateModeCAD})
	if err != nil || !stats.Complete {
		t.Fatalf("完整控制表示的拟合标志 SPLINE 应使用控制曲线: stats=%+v err=%v", stats, err)
	}
	fit := &drawing.Document{ModelSpace: []any{&entity.EntSpline{
		BaseEntity: entity.BaseEntity{Handle: 2},
		Scenario:   2,
		FitPoints:  []entity.Point3{{X: 0, Y: 0}, {X: 1, Y: 2}, {X: 3, Y: 0}},
	}}}
	stats, err = Write(fit, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["SPLINE"] != 1 || stats.Diagnostics[0].Code != "fit_spline_unsupported" {
		t.Fatalf("拟合点 SPLINE 未被明确诊断: stats=%+v err=%v", stats, err)
	}
}

// TestWriteSplineProvesRationalCurveTolerance 验证控制多边形上界能拒绝漏过采样点的超差并限制有理圆弧误差。
func TestWriteSplineProvesRationalCurveTolerance(t *testing.T) {
	assertTolerance := func(name string, coordinates [][2]float64, pointAt func(float64) [2]float64, tolerance float64) {
		t.Helper()
		maxDeviation := 0.0
		for sample := 0; sample <= 20000; sample++ {
			point := pointAt(float64(sample) / 20000)
			nearest := math.Inf(1)
			for i := 1; i < len(coordinates); i++ {
				start, end := coordinates[i-1], coordinates[i]
				dx, dy := end[0]-start[0], end[1]-start[1]
				length2 := dx*dx + dy*dy
				fraction := 0.0
				if length2 > 0 {
					fraction = ((point[0]-start[0])*dx + (point[1]-start[1])*dy) / length2
					fraction = math.Max(0, math.Min(1, fraction))
				}
				nearest = math.Min(nearest, math.Hypot(point[0]-(start[0]+fraction*dx), point[1]-(start[1]+fraction*dy)))
			}
			maxDeviation = math.Max(maxDeviation, nearest)
		}
		if maxDeviation > tolerance+1e-8 {
			t.Fatalf("%s 离散误差超出容差: deviation=%g tolerance=%g vertices=%d", name, maxDeviation, tolerance, len(coordinates))
		}
	}
	writeSpline := func(spline *entity.EntSpline, tolerance float64) [][2]float64 {
		t.Helper()
		var output bytes.Buffer
		stats, err := Write(&drawing.Document{ModelSpace: []any{spline}}, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: tolerance})
		if err != nil || !stats.Complete {
			t.Fatalf("有理 SPLINE 导出失败: stats=%+v err=%v", stats, err)
		}
		features := decodeFeatures(t, output.Bytes()).Features
		if len(features) != 1 {
			t.Fatalf("有理 SPLINE Feature 数量不符: %d", len(features))
		}
		var coordinates [][2]float64
		if err := json.Unmarshal(features[0].Geometry.Coordinates, &coordinates); err != nil {
			t.Fatal(err)
		}
		return coordinates
	}
	cubic := &entity.EntSpline{
		BaseEntity: entity.BaseEntity{Handle: 1},
		Scenario:   1,
		Degree:     3,
		Rational:   true,
		Weights:    []float64{1, 1, 1, 1},
		ControlPoints: []entity.Point3{
			{X: 0, Y: 0}, {X: 1.0 / 3, Y: -5.0 / 3}, {X: 2.0 / 3, Y: 5.0 / 3}, {X: 1, Y: 0},
		},
		Knots: []float64{0, 0, 0, 0, 1, 1, 1, 1},
	}
	cubicTolerance := 0.475
	cubicCoordinates := writeSpline(cubic, cubicTolerance)
	if len(cubicCoordinates) <= 2 {
		t.Fatalf("四分点抽样会漏过最大偏差的 SPLINE 未被细分: %v", cubicCoordinates)
	}
	assertTolerance("三次有理 SPLINE", cubicCoordinates, func(parameter float64) [2]float64 {
		return [2]float64{parameter, 10 * parameter * (1 - parameter) * (parameter - 0.5)}
	}, cubicTolerance)

	weight := math.Sqrt(0.5)
	quarterCircle := &entity.EntSpline{
		BaseEntity: entity.BaseEntity{Handle: 2},
		Scenario:   1,
		Degree:     2,
		Rational:   true,
		Weights:    []float64{1, weight, 1},
		ControlPoints: []entity.Point3{
			{X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1},
		},
		Knots: []float64{0, 0, 0, 1, 1, 1},
	}
	circleTolerance := 0.01
	circleCoordinates := writeSpline(quarterCircle, circleTolerance)
	assertTolerance("有理四分之一圆", circleCoordinates, func(parameter float64) [2]float64 {
		complement := 1 - parameter
		denominator := complement*complement + 2*weight*complement*parameter + parameter*parameter
		return [2]float64{
			(complement*complement + 2*weight*complement*parameter) / denominator,
			(2*weight*complement*parameter + parameter*parameter) / denominator,
		}
	}, circleTolerance)

	multiSpan := &entity.EntSpline{
		BaseEntity:    entity.BaseEntity{Handle: 3},
		Scenario:      1,
		Degree:        2,
		ControlPoints: []entity.Point3{{X: 0}, {X: 1, Y: 2}, {X: 2, Y: -1}, {X: 3}},
		Knots:         []float64{0, 0, 0, 0.5, 1, 1, 1},
	}
	multiTolerance := 0.02
	multiCoordinates := writeSpline(multiSpan, multiTolerance)
	middle := entity.Point3{X: 1.5, Y: 0.5}
	quadratic := func(start, control, end entity.Point3, parameter float64) [2]float64 {
		complement := 1 - parameter
		return [2]float64{
			complement*complement*start.X + 2*complement*parameter*control.X + parameter*parameter*end.X,
			complement*complement*start.Y + 2*complement*parameter*control.Y + parameter*parameter*end.Y,
		}
	}
	assertTolerance("多节点样条", multiCoordinates, func(parameter float64) [2]float64 {
		if parameter <= 0.5 {
			return quadratic(multiSpan.ControlPoints[0], multiSpan.ControlPoints[1], middle, 2*parameter)
		}
		return quadratic(middle, multiSpan.ControlPoints[2], multiSpan.ControlPoints[3], 2*parameter-1)
	}, multiTolerance)
}

// TestWriteSplineSkipsUnprovableControlData 验证非正权重及非夹持节点向量会保守跳过。
func TestWriteSplineSkipsUnprovableControlData(t *testing.T) {
	unprovable := []struct {
		name   string
		want   string
		spline *entity.EntSpline
	}{
		{
			name: "非正权重",
			want: "spline_weights_unsupported",
			spline: &entity.EntSpline{
				BaseEntity: entity.BaseEntity{Handle: 1}, Scenario: 1, Degree: 2, Rational: true,
				ControlPoints: []entity.Point3{{X: 1}, {X: 1, Y: 1}, {Y: 1}},
				Weights:       []float64{1, 0, 1}, Knots: []float64{0, 0, 0, 1, 1, 1},
			},
		},
		{
			name: "非夹持节点",
			want: "spline_knot_vector_unsupported",
			spline: &entity.EntSpline{
				BaseEntity: entity.BaseEntity{Handle: 2}, Scenario: 1, Degree: 2,
				ControlPoints: []entity.Point3{{}, {X: 1, Y: 1}, {X: 2}},
				Knots:         []float64{0, 0, 0.5, 1, 1, 1},
			},
		},
	}
	for _, test := range unprovable {
		t.Run(test.name, func(t *testing.T) {
			stats, err := Write(&drawing.Document{ModelSpace: []any{test.spline}}, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
			if err != nil || stats.Complete || stats.Skipped["SPLINE"] != 1 || len(stats.Diagnostics) != 1 || stats.Diagnostics[0].Code != test.want {
				t.Fatalf("无法证明容差的 SPLINE 未保守诊断: stats=%+v err=%v", stats, err)
			}
		})
	}
}

// TestWriteNestedInsertAffineAndLayerInheritance 验证非零块基点、嵌套旋转/非均匀缩放与图层 0 继承。
func TestWriteNestedInsertAffineAndLayerInheritance(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntInsert{
			BaseEntity: entity.BaseEntity{Handle: 0x10, Layer: 0x22},
			Position:   entity.Point3{X: 100, Y: 200}, Scale: entity.Point3{X: 2, Y: 3, Z: 0}, Rotation: math.Pi / 2, BlockHeader: 1,
		}},
		Blocks: map[uint64][]any{
			1: {&entity.EntInsert{
				BaseEntity: entity.BaseEntity{Handle: 0x11},
				Position:   entity.Point3{X: 5, Y: 6}, Scale: entity.Point3{X: 1, Y: 2, Z: 1}, Rotation: math.Pi / 2, BlockHeader: 2,
			}},
			2: {&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 0x4D}, Start: entity.Point3{X: 2, Y: 3}, End: entity.Point3{X: 3, Y: 3}}},
		},
		InternalObjs: map[uint64]*object.ObjGeneric{
			1: blockObject("outer", []float64{10, 20, 0}),
			2: blockObject("inner", []float64{1, 1, 0}),
		},
		LayerColors: map[uint64]drawing.LayerColor{0x22: {Name: "frame"}},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	if !stats.Complete || len(decoded.Features) != 1 || stats.Exported["INSERT"] != 2 {
		t.Fatalf("嵌套 INSERT 展开结果不符: stats=%+v features=%d", stats, len(decoded.Features))
	}
	var points [][2]float64
	if err := json.Unmarshal(decoded.Features[0].Geometry.Coordinates, &points); err != nil {
		t.Fatal(err)
	}
	want := [][2]float64{{139, 182}, {136, 182}}
	if !reflect.DeepEqual(points, want) {
		t.Fatalf("嵌套仿射变换错误: got=%v want=%v", points, want)
	}
	props := decoded.Features[0].Properties
	if props.SourceHandle != "4d" || props.Layer != "frame" || len(props.BlockPath) != 2 {
		t.Fatalf("块实例属性不符: %+v", props)
	}
}

// TestWriteInsertFailuresAndTraversalBudget 验证块循环、缺失块、MINSERT 与遍历预算不会被误报为完整。
func TestWriteInsertFailuresAndTraversalBudget(t *testing.T) {
	block := &entity.EntInsert{BaseEntity: entity.BaseEntity{Handle: 2, TypeName: "INSERT"}, Scale: entity.Point3{X: 1, Y: 1, Z: 1}, BlockHeader: 1}
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntInsert{BaseEntity: entity.BaseEntity{Handle: 1}, Scale: entity.Point3{X: 1, Y: 1, Z: 1}, BlockHeader: 1}},

		Blocks: map[uint64][]any{1: {block}},
		InternalObjs: map[uint64]*object.ObjGeneric{
			1: blockObject("loop", []float64{0, 0, 0}),
		},
	}
	stats, err := Write(doc, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Complete || stats.Skipped["INSERT"] != 1 || stats.Diagnostics[0].Code != "block_cycle" {
		t.Fatalf("块循环未被诊断: %+v", stats)
	}
	missing := &drawing.Document{ModelSpace: []any{&entity.EntInsert{BaseEntity: entity.BaseEntity{Handle: 3}, BlockHeader: 99}}}
	stats, err = Write(missing, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Diagnostics[0].Code != "missing_block" {
		t.Fatalf("缺失块未被诊断: stats=%+v err=%v", stats, err)
	}
	array := &drawing.Document{ModelSpace: []any{&entity.EntInsert{BaseEntity: entity.BaseEntity{Handle: 4, TypeName: "MINSERT"}, BlockHeader: 1}}}
	stats, err = Write(array, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Diagnostics[0].Code != "array_insert_unsupported" {
		t.Fatalf("MINSERT 未被诊断: stats=%+v err=%v", stats, err)
	}
	ocsInsert := &drawing.Document{
		ModelSpace:   []any{&entity.EntInsert{BaseEntity: entity.BaseEntity{Handle: 40}, Scale: entity.Point3{X: 1, Y: 1, Z: 1}, Extrusion: entity.Point3{X: 1}, BlockHeader: 1}},
		Blocks:       map[uint64][]any{1: {}},
		InternalObjs: map[uint64]*object.ObjGeneric{1: blockObject("ocs", []float64{0, 0, 0})},
	}
	stats, err = Write(ocsInsert, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Diagnostics[0].Code != "non_planar_insert" {
		t.Fatalf("INSERT 非默认 extrusion 未被诊断: stats=%+v err=%v", stats, err)
	}
	budget := &drawing.Document{ModelSpace: []any{
		&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 5}, Start: entity.Point3{}, End: entity.Point3{X: 1}},
		&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 6}, Start: entity.Point3{}, End: entity.Point3{X: 2}},
	}}
	stats, err = Write(budget, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD, MaxEntities: 1})
	if err != nil || stats.Complete || stats.Diagnostics[0].Code != "entity_budget_exceeded" || stats.Exported["LINE"] != 1 {
		t.Fatalf("遍历预算未被诊断: stats=%+v err=%v", stats, err)
	}
}

// TestWriteRejectsInvalidGeographicCoordinates 验证经纬度范围、日期变更线与转换错误直接失败。
func TestWriteRejectsInvalidGeographicCoordinates(t *testing.T) {
	point := &drawing.Document{ModelSpace: []any{&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 1}, Location: entity.Point3{X: 181, Y: 2}}}}
	if _, err := Write(point, &bytes.Buffer{}, Options{Mode: CoordinateModeWGS84, Transform: identityTransform}); err == nil {
		t.Fatal("越界经度没有失败")
	}
	line := &drawing.Document{ModelSpace: []any{&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 2}, Start: entity.Point3{X: 179}, End: entity.Point3{X: -179}}}}
	if _, err := Write(line, &bytes.Buffer{}, Options{Mode: CoordinateModeWGS84, Transform: identityTransform}); err == nil {
		t.Fatal("跨日期变更线没有失败")
	}
	if _, err := Write(point, &bytes.Buffer{}, Options{Mode: CoordinateModeWGS84, Transform: func(float64, float64) (float64, float64, error) {
		return 0, 0, errors.New("projection failed")
	}}); err == nil {
		t.Fatal("转换函数错误没有向调用方返回")
	}
}

// TestWriteParserSkippedEntities 验证 DXF 解析阶段跳过的实体类型也进入导出诊断。
func TestWriteParserSkippedEntities(t *testing.T) {
	doc := &drawing.Document{UnsupportedEntityCounts: map[string]int{"ACAD_PROXY": 2}}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["ACAD_PROXY"] != 2 || stats.Diagnostics[0].Code != "parser_unsupported_entity" {
		t.Fatalf("解析器跳过的实体未计入诊断: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	if decoded.Features == nil || len(decoded.Features) != 0 {
		t.Fatalf("空 FeatureCollection 的 features 必须是数组: %+v", decoded)
	}
}

// TestWriteDocumentSkippedParseFailures 验证 Document.Skipped 使 GeoJSON 完整性与诊断反映解析失败。
func TestWriteDocumentSkippedParseFailures(t *testing.T) {
	doc, err := drawing.ParseJSON([]byte(`{"OBJECTS":[{"entity":"NOT_A_REAL_ENTITY"},{"bad":true},42]}`))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Skipped() != 3 {
		t.Fatalf("解析跳过数不符: %d", doc.Skipped())
	}
	stats, err := Write(doc, &bytes.Buffer{}, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["DOCUMENT"] != doc.Skipped() {
		t.Fatalf("解析失败未反映到 GeoJSON 完整性: stats=%+v err=%v", stats, err)
	}
	if len(stats.Diagnostics) != 1 || stats.Diagnostics[0].Code != "parser_decode_failure" || stats.Diagnostics[0].Type != "DOCUMENT" {
		t.Fatalf("解析失败诊断不符: %+v", stats.Diagnostics)
	}
}

// TestWriteSkipUnknownAndWriterError 验证未知实体诊断、缺失句柄回退索引与 writer 错误传播。
func TestWriteSkipUnknownAndWriterError(t *testing.T) {
	doc := &drawing.Document{ModelSpace: []any{
		&entity.EntPoint{BaseEntity: entity.BaseEntity{}, Location: entity.Point3{X: 1, Y: 2}},
		&entity.EntText{BaseEntity: entity.BaseEntity{TypeName: "TEXT"}, Text: "note"},
	}}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Skipped["TEXT"] != 1 {
		t.Fatalf("未知实体跳过状态不符: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	if len(decoded.Features) != 1 || decoded.Features[0].Properties.SourceIndex == 0 || decoded.Features[0].Properties.SourceHandle != "" {
		t.Fatalf("缺失句柄回退索引不符: %+v", decoded.Features)
	}
	if _, err := Write(&drawing.Document{}, failingWriter{}, Options{Mode: CoordinateModeCAD}); err == nil {
		t.Fatal("writer 错误未返回")
	}
}

// TestPolyline2dClosedFlagAndBulge 验证二维 POLYLINE 闭合位与顶点 bulge 离散。
func TestPolyline2dClosedFlagAndBulge(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntPolyline2d{BaseEntity: entity.BaseEntity{Handle: 1}, Flags: 1, OwnedHandles: []uint64{2, 3, 4}}},
		ByHandle: map[uint64]any{
			2: &entity.EntVertex2d{BaseEntity: entity.BaseEntity{Handle: 2}, Position: entity.Point3{X: 0, Y: 0}},
			3: &entity.EntVertex2d{BaseEntity: entity.BaseEntity{Handle: 3}, Position: entity.Point3{X: 2, Y: 0}, Bulge: 0.5},
			4: &entity.EntVertex2d{BaseEntity: entity.BaseEntity{Handle: 4}, Position: entity.Point3{X: 2, Y: 2}},
		},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: 0.05})
	if err != nil || !stats.Complete {
		t.Fatalf("POLYLINE 二维导出失败: stats=%+v err=%v", stats, err)
	}
	decoded := decodeFeatures(t, output.Bytes())
	var points [][2]float64
	if err := json.Unmarshal(decoded.Features[0].Geometry.Coordinates, &points); err != nil {
		t.Fatal(err)
	}
	if len(points) < 5 || points[0] != points[len(points)-1] {
		t.Fatalf("闭合 POLYLINE 或 bulge 离散不符: %v", points)
	}
}

// TestWriteClosedLwPolylineClosingBulgePrecision 验证 LWPOLYLINE 的闭合边会输出，并符合 bulge 弧的弦高精度。
func TestWriteClosedLwPolylineClosingBulgePrecision(t *testing.T) {
	bulge := math.Tan(math.Pi / 8)
	start := entity.Point2{X: 4, Y: 4}
	end := entity.Point2{}
	polyline := &entity.EntLwPolyline{
		BaseEntity: entity.BaseEntity{Handle: 0x200},
		Closed:     true,
		Vertices:   []entity.Point2{{}, {X: 4}, {X: 4, Y: 4}},
		Bulges:     []float64{0, 0, bulge},
	}
	const tolerance = 0.01
	var output bytes.Buffer
	stats, err := Write(&drawing.Document{ModelSpace: []any{polyline}}, &output, Options{Mode: CoordinateModeCAD, CurveTolerance: tolerance})
	if err != nil || !stats.Complete || stats.Exported["LWPOLYLINE"] != 1 {
		t.Fatalf("闭合 bulge LWPOLYLINE 导出失败: stats=%+v err=%v", stats, err)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	var coordinates [][2]float64
	if len(features) != 1 || json.Unmarshal(features[0].Geometry.Coordinates, &coordinates) != nil {
		t.Fatalf("闭合多段线 GeoJSON 不符: %+v", features)
	}
	if len(coordinates) < 5 || coordinates[0] != coordinates[len(coordinates)-1] {
		t.Fatalf("闭合边未写到首点: %v", coordinates)
	}

	chord := math.Hypot(start.X-end.X, start.Y-end.Y)
	theta := 4 * math.Atan(bulge)
	radius := chord * (1 + bulge*bulge) / (4 * math.Abs(bulge))
	offset := chord * (1 - bulge*bulge) / (4 * bulge)
	nx, ny := -(end.Y-start.Y)/chord, (end.X-start.X)/chord
	cx := (start.X+end.X)/2 + nx*offset
	cy := (start.Y+end.Y)/2 + ny*offset
	startAngle := math.Atan2(start.Y-cy, start.X-cx)
	maxDeviation := 0.0
	for sample := 0; sample <= 2000; sample++ {
		angle := startAngle + theta*float64(sample)/2000
		x, y := cx+radius*math.Cos(angle), cy+radius*math.Sin(angle)
		nearest := math.Inf(1)
		for i := 3; i < len(coordinates); i++ {
			a, b := coordinates[i-1], coordinates[i]
			dx, dy := b[0]-a[0], b[1]-a[1]
			length2 := dx*dx + dy*dy
			fraction := ((x-a[0])*dx + (y-a[1])*dy) / length2
			fraction = math.Max(0, math.Min(1, fraction))
			nearest = math.Min(nearest, math.Hypot(x-(a[0]+fraction*dx), y-(a[1]+fraction*dy)))
		}
		maxDeviation = math.Max(maxDeviation, nearest)
	}
	if maxDeviation > tolerance+1e-8 {
		t.Fatalf("闭合 bulge 弧离散误差超过精度: deviation=%g tolerance=%g", maxDeviation, tolerance)
	}
}

// TestWriteOmitsOnlyDegenerateBulgeSegments 验证仅精确重合端点的非零 bulge 段被省略，其余实体几何仍导出并带诊断。
func TestWriteOmitsOnlyDegenerateBulgeSegments(t *testing.T) {
	polylines := []*entity.EntLwPolyline{
		{BaseEntity: entity.BaseEntity{Handle: 0x1}, Vertices: []entity.Point2{{}, {}, {X: 2}, {X: 2, Y: 2}}, Bulges: []float64{0.5, 0, 0, 0}},
		{BaseEntity: entity.BaseEntity{Handle: 0x2}, Vertices: []entity.Point2{{}, {X: 2}, {X: 2}, {X: 4}}, Bulges: []float64{0, -0.25, 0, 0}},
		{BaseEntity: entity.BaseEntity{Handle: 0x3}, Vertices: []entity.Point2{{}, {X: 2}, {X: 4}, {X: 4}}, Bulges: []float64{0, 0, 0.75, 0}},
	}
	entities := make([]any, len(polylines))
	for i, polyline := range polylines {
		entities[i] = polyline
	}
	var output bytes.Buffer
	stats, err := Write(&drawing.Document{ModelSpace: entities}, &output, Options{Mode: CoordinateModeCAD})
	if err != nil || stats.Complete || stats.Exported["LWPOLYLINE"] != 3 || stats.Skipped["LWPOLYLINE"] != 0 {
		t.Fatalf("退化 bulge 应仅产生部分几何诊断: stats=%+v err=%v", stats, err)
	}
	if stats.DiagnosticsSummary["degenerate_bulge_segment_omitted"] != 3 || len(stats.DiagnosticsSummary) != 1 {
		t.Fatalf("退化段原因计数不符: summary=%+v", stats.DiagnosticsSummary)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	if len(features) != 3 || len(stats.Diagnostics) != 3 {
		t.Fatalf("其余多段线未导出或退化段诊断数量不符: features=%d diagnostics=%+v", len(features), stats.Diagnostics)
	}
	for i, diagnostic := range stats.Diagnostics {
		if diagnostic.Code != "degenerate_bulge_segment_omitted" || diagnostic.Handle != features[i].Properties.SourceHandle {
			t.Fatalf("退化段诊断与要素不匹配: diagnostic=%+v feature=%+v", diagnostic, features[i])
		}
		var coordinates [][2]float64
		if err := json.Unmarshal(features[i].Geometry.Coordinates, &coordinates); err != nil || len(coordinates) < 2 {
			t.Fatalf("退化段以外的线几何未保留: coordinates=%v err=%v", coordinates, err)
		}
	}
}

// TestWriteDiagnosticsSummaryCountsBeyondLimit 验证诊断超过上限被省略时，按原因计数仍覆盖全部条目且 JSON 契约向后兼容。
func TestWriteDiagnosticsSummaryCountsBeyondLimit(t *testing.T) {
	doc := &drawing.Document{ModelSpace: make([]any, 1200)}
	for i := range doc.ModelSpace {
		doc.ModelSpace[i] = &entity.EntLwPolyline{
			BaseEntity: entity.BaseEntity{Handle: uint64(i + 1)},
			Vertices:   []entity.Point2{{}, {}, {X: 2}, {X: 2, Y: 2}},
			Bulges:     []float64{0.5, 0, 0, 0},
		}
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil || !stats.DiagnosticsTruncated {
		t.Fatalf("超限诊断未标记截断: stats=%+v err=%v", stats, err)
	}
	if len(stats.Diagnostics) != diagnosticLimit {
		t.Fatalf("诊断条目上限不符: %d", len(stats.Diagnostics))
	}
	if stats.DiagnosticsSummary["degenerate_bulge_segment_omitted"] != 1200 || len(stats.DiagnosticsSummary) != 1 {
		t.Fatalf("原因计数未覆盖超过上限的条目: summary=%+v", stats.DiagnosticsSummary)
	}
	var wire struct {
		Diagnostics          []Diagnostic   `json:"diagnostics"`
		DiagnosticsTruncated bool           `json:"diagnostics_truncated"`
		Summary              map[string]int `json:"diagnostics_summary"`
	}
	encoded, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if !wire.DiagnosticsTruncated || len(wire.Summary) != 1 || wire.Summary["degenerate_bulge_segment_omitted"] != 1200 {
		t.Fatalf("Stats 序列化的原因计数不符: truncated=%t summary=%+v", wire.DiagnosticsTruncated, wire.Summary)
	}
}

// decodeFeatures 解析导出数据并在失败时终止当前测试。
func decodeFeatures(t *testing.T, data []byte) decodedFeatureCollection {
	t.Helper()
	var decoded decodedFeatureCollection
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("解析 GeoJSON: %v\n%s", err, data)
	}
	return decoded
}

// identityTransform 返回不改坐标的 WGS 84 声明转换器。
func identityTransform(x, y float64) (float64, float64, error) { return x, y, nil }

// blockObject 构造包含名称和非零基点的块头对象。
func blockObject(name string, base []float64) *object.ObjGeneric {
	return &object.ObjGeneric{Name: "BLOCK_HEADER", Fields: []object.ObjField{{Key: "name", Val: name}, {Key: "base_pt", Val: base}}}
}

type failingWriter struct{}

// Write 返回固定错误以验证导出 API 的 writer 错误传递。
func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }
