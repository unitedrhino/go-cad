// export.go 实现 CAD 文档到 GeoJSON FeatureCollection 的二维几何导出、块递归展开与坐标契约校验。
package geojson

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
)

// CoordinateMode 表示输出坐标的语义模式。
type CoordinateMode string

const (
	// CoordinateModeWGS84 表示经过调用方转换后输出 RFC 7946 经度、纬度。
	CoordinateModeWGS84 CoordinateMode = "wgs84"
	// CoordinateModeCAD 表示显式输出 CAD 本地二维平面坐标，不符合 RFC 7946 地理坐标语义。
	CoordinateModeCAD CoordinateMode = "cad-local"
)

// CoordinateTransform 将 CAD 平面坐标转换为 WGS 84 经度、纬度。
type CoordinateTransform func(x, y float64) (longitude, latitude float64, err error)

// Options 配置 GeoJSON 导出坐标、曲线精度和遍历上限。
type Options struct {
	Mode                  CoordinateMode      // 输出坐标语义，必须显式选择。
	Transform             CoordinateTransform // WGS 84 模式下的 CAD 到经纬度转换函数。
	CurveTolerance        float64             // 曲线最大弦高误差，使用 CAD 图纸单位。
	MaxVerticesPerFeature int                 // 单个要素的最大离散顶点数，0 使用默认值。
	MaxTotalVertices      int                 // 全部输出要素累计最大坐标数，0 使用默认值。
	MaxDepth              int                 // INSERT 最大递归深度，0 使用默认值。
	MaxEntities           int                 // 模型空间最大遍历实体数，0 使用默认值。
}

// Diagnostic 描述未导出或无法完整展开的图元。
type Diagnostic struct {
	Code    string `json:"code"`             // 稳定的机器可读诊断代码。
	Handle  string `json:"handle,omitempty"` // 源图元句柄的十六进制字符串。
	Type    string `json:"type"`             // 源图元类型。
	Message string `json:"message"`          // 面向调用方的原因说明。
}

// Stats 汇总导出、整实体跳过数量及不完整几何诊断。
type Stats struct {
	Complete             bool           `json:"complete"`                        // 是否所有实体几何均完整表示且块展开未截断。
	Exported             map[string]int `json:"exported"`                        // 按源实体类型统计导出数量。
	Skipped              map[string]int `json:"skipped"`                         // 按源实体类型及 DOCUMENT 聚合统计跳过数量。
	Diagnostics          []Diagnostic   `json:"diagnostics,omitempty"`           // 可供程序消费的跳过与展开诊断。
	DiagnosticsTruncated bool           `json:"diagnostics_truncated,omitempty"` // 诊断条目是否达到数量上限。
	DiagnosticsSummary   map[string]int `json:"diagnostics_summary,omitempty"`   // 按诊断代码计数，含超过上限被省略的条目，始终覆盖全部原因。
}

// featureCollection 是 RFC 7946 FeatureCollection 的内部表示，不写入旧式 crs 字段。
type featureCollection struct {
	Type     string    `json:"type"`
	Features []feature `json:"features"`
}

// feature 是一个具有源句柄、图层与块实例路径属性的 GeoJSON Feature。
type feature struct {
	Type       string     `json:"type"`
	ID         string     `json:"id"`
	Geometry   geometry   `json:"geometry"`
	Properties properties `json:"properties"`
}

// geometry 保存 GeoJSON Point 或 LineString 的二维坐标。
type geometry struct {
	Type        string `json:"type"`
	Coordinates any    `json:"coordinates"`
}

// properties 保存源实体标识及其图层、实例路径。
type properties struct {
	EntityType   string   `json:"entity_type"`
	SourceHandle string   `json:"source_handle,omitempty"`
	SourceIndex  uint64   `json:"source_index,omitempty"`
	Layer        string   `json:"layer"`
	LayerHandle  string   `json:"layer_handle,omitempty"`
	BlockPath    []string `json:"block_path,omitempty"`
}

// point2 是实体局部或 CAD 坐标中的二维点。
type point2 struct {
	x float64
	y float64
}

// affine 表示可组合的完整二维仿射变换，支持非均匀缩放下的嵌套旋转与剪切。
type affine struct {
	a float64
	b float64
	c float64
	d float64
	e float64
	f float64
}

// geometryIssue 表示可诊断的图元级几何限制；partial=true 时仅部分几何被省略，实体仍可导出。
type geometryIssue struct {
	code    string
	message string
	partial bool // true 表示可导出其余几何，但结果不完整
}

// curveIssue 表示曲线离散精度或顶点预算无法满足的情况。
type curveIssue struct {
	code    string
	message string
}

// Error 返回曲线离散限制的诊断文本。
func (e *curveIssue) Error() string { return e.message }

// builder 维护导出状态、块递归路径、预算与生成的 GeoJSON 要素。
type builder struct {
	doc           *drawing.Document
	options       Options
	stats         Stats
	features      []feature
	visited       int
	totalVertices int
	sourceIndex   uint64
	stopped       bool
	blockStack    map[uint64]bool
	featureIndex  uint64
}

const diagnosticLimit = 1000

// Write 写出 CAD 文档模型空间的 GeoJSON FeatureCollection。
// 不支持的实体、部分省略的几何、解析失败和不完整块展开会写入 Stats.Diagnostics 并将 Complete 置为 false；
// 输入、坐标转换或 GeoJSON 编码错误通过 error 返回。Stats.Complete 必须由调用方检查。
func Write(doc *drawing.Document, w io.Writer, options Options) (Stats, error) {
	if doc == nil {
		return Stats{}, errors.New("geojson: 文档为空")
	}
	if w == nil {
		return Stats{}, errors.New("geojson: 输出 writer 为空")
	}
	if err := normalizeOptions(&options); err != nil {
		return Stats{}, err
	}
	b := &builder{
		doc:        doc,
		options:    options,
		stats:      Stats{Complete: true, Exported: make(map[string]int), Skipped: make(map[string]int), DiagnosticsSummary: make(map[string]int)},
		features:   make([]feature, 0),
		blockStack: make(map[uint64]bool),
	}
	identity := affine{a: 1, d: 1}
	for _, ent := range doc.ModelSpace {
		if err := b.visit(ent, identity, nil, 0, 0); err != nil {
			return b.stats, err
		}
		if b.stopped {
			break
		}
	}
	b.recordDocumentSkippedObjects()
	b.recordParserSkippedEntities()
	payload, err := json.Marshal(featureCollection{Type: "FeatureCollection", Features: b.features})
	if err != nil {
		return b.stats, fmt.Errorf("geojson: 编码 FeatureCollection 失败: %w", err)
	}
	payload = append(payload, '\n')
	if _, err = w.Write(payload); err != nil {
		return b.stats, fmt.Errorf("geojson: 写出失败: %w", err)
	}
	return b.stats, nil
}

// normalizeOptions 校验坐标契约并填入有界的缺省精度和遍历预算。
func normalizeOptions(options *Options) error {
	switch options.Mode {
	case CoordinateModeWGS84:
		if options.Transform == nil {
			return errors.New("geojson: WGS 84 模式必须显式提供 CAD 坐标转换函数")
		}
	case CoordinateModeCAD:
		if options.Transform != nil {
			return errors.New("geojson: CAD 本地坐标模式不能配置地理坐标转换函数")
		}
	default:
		return errors.New("geojson: 必须显式选择 wgs84 或 cad-local 坐标模式")
	}
	if options.CurveTolerance < 0 || !finite(options.CurveTolerance) {
		return errors.New("geojson: 曲线精度必须是有限的非负值")
	}
	if options.CurveTolerance == 0 {
		options.CurveTolerance = 0.1
	}
	if options.MaxVerticesPerFeature == 0 {
		options.MaxVerticesPerFeature = 50000
	}
	if options.MaxTotalVertices == 0 {
		options.MaxTotalVertices = 1000000
	}
	if options.MaxDepth == 0 {
		options.MaxDepth = 16
	}
	if options.MaxEntities == 0 {
		options.MaxEntities = 1000000
	}
	if options.MaxVerticesPerFeature < 2 || options.MaxTotalVertices < 1 || options.MaxDepth < 1 || options.MaxEntities < 1 {
		return errors.New("geojson: 单要素/总顶点、递归深度和实体预算必须为正数")
	}
	return nil
}

// visit 递归处理单个实体、展开可验证的 INSERT 并生成支持范围内的 Feature。
func (b *builder) visit(ent any, transform affine, path []string, depth int, inheritedLayer uint64) error {
	if b.stopped {
		return nil
	}
	if b.visited >= b.options.MaxEntities {
		b.stopped = true
		b.stats.Complete = false
		b.addDiagnostic("entity_budget_exceeded", "DOCUMENT", 0, fmt.Sprintf("实体遍历预算 %d 已耗尽", b.options.MaxEntities))
		return nil
	}
	b.visited++
	b.sourceIndex++
	base := entity.EntityBase(ent)
	typeName := entityTypeName(ent, base)
	switch ent.(type) {
	case *entity.EntBlockLike:
		return nil
	case *entity.EntAttrib:
		if strings.EqualFold(typeName, "ATTDEF") {
			return nil
		}
	}
	if insert, ok := ent.(*entity.EntInsert); ok {
		return b.visitInsert(insert, base, typeName, transform, path, depth, inheritedLayer)
	}
	effectiveOptions := b.options
	if usesCurveTolerance(ent) {
		transformScale := transform.maxScale()
		if !finite(transformScale) || transformScale <= 0 {
			b.recordSkip(typeName, "curve_tolerance_unrepresentable", base, "块缩放无法换算为有限的源曲线精度")
			return nil
		}
		effectiveOptions.CurveTolerance /= transformScale
		if !finite(effectiveOptions.CurveTolerance) || effectiveOptions.CurveTolerance <= 0 {
			b.recordSkip(typeName, "curve_tolerance_unrepresentable", base, "曲线精度无法表示为当前块实例的源坐标精度")
			return nil
		}
	}
	kind, points, issue, err := sourceGeometry(ent, b.doc, effectiveOptions)
	if err != nil {
		return fmt.Errorf("geojson: %s handle=%s: %w", typeName, handleString(base), err)
	}
	if issue != nil {
		if !issue.partial {
			b.recordSkip(typeName, issue.code, base, issue.message)
			return nil
		}
		b.stats.Complete = false
		b.addDiagnostic(issue.code, typeName, baseHandle(base), issue.message)
	}
	if len(points) > b.options.MaxTotalVertices-b.totalVertices {
		b.recordSkip(typeName, "total_vertex_budget_exceeded", base, fmt.Sprintf("总顶点预算 %d 已耗尽", b.options.MaxTotalVertices))
		b.stopped = true
		return nil
	}
	coords, err := b.outputCoordinates(points, transform, kind == "LineString")
	if err != nil {
		return fmt.Errorf("geojson: %s handle=%s: %w", typeName, handleString(base), err)
	}
	b.featureIndex++
	props := b.properties(base, typeName, path, inheritedLayer)
	b.features = append(b.features, feature{
		Type: "Feature",
		ID:   fmt.Sprintf("feature-%08d", b.featureIndex),
		Geometry: geometry{
			Type:        kind,
			Coordinates: coords,
		},
		Properties: props,
	})
	b.stats.Exported[typeName]++
	b.totalVertices += len(points)
	return nil
}

// visitInsert 校验并展开块实例，拒绝循环、缺失元数据、阵列插入与非平面变换。
func (b *builder) visitInsert(insert *entity.EntInsert, base *entity.BaseEntity, typeName string, parent affine, path []string, depth int, inheritedLayer uint64) error {
	if strings.EqualFold(typeName, "MINSERT") {
		b.recordSkip(typeName, "array_insert_unsupported", base, "MINSERT 的阵列行列数与间距未展开；为兼容现有渲染语义，仅保留基准实例，GeoJSON 拒绝输出不完整结果")
		return nil
	}
	if depth >= b.options.MaxDepth {
		b.recordSkip(typeName, "max_depth_exceeded", base, fmt.Sprintf("块递归深度达到上限 %d", b.options.MaxDepth))
		return nil
	}
	if b.blockStack[insert.BlockHeader] {
		b.recordSkip(typeName, "block_cycle", base, fmt.Sprintf("块定义句柄 %s 存在递归环", strconv.FormatUint(insert.BlockHeader, 16)))
		return nil
	}
	children, ok := b.doc.Blocks[insert.BlockHeader]
	if !ok {
		if header := b.doc.InternalObjs[insert.BlockHeader]; header != nil && header.Name == "BLOCK_HEADER" {
			children, ok = nil, true
		}
	}
	if !ok {
		b.recordSkip(typeName, "missing_block", base, fmt.Sprintf("找不到块定义句柄 %s", strconv.FormatUint(insert.BlockHeader, 16)))
		return nil
	}
	blockBase, blockName, ok := blockMetadata(b.doc, insert.BlockHeader)
	if !ok {
		b.recordSkip(typeName, "missing_block_metadata", base, fmt.Sprintf("块定义句柄 %s 缺少可验证的名称或基点", strconv.FormatUint(insert.BlockHeader, 16)))
		return nil
	}
	if !isDefaultExtrusion(insert.Extrusion) {
		b.recordSkip(typeName, "non_planar_insert", base, "INSERT 挤出方向不是默认 XY 平面，无法可靠转换")
		return nil
	}
	if !finite(insert.Position.X) || !finite(insert.Position.Y) || !finite(insert.Position.Z) ||
		!finite(insert.Scale.X) || !finite(insert.Scale.Y) || !finite(insert.Scale.Z) || !finite(insert.Rotation) {
		return fmt.Errorf("插入点、缩放或旋转含非有限数值")
	}
	if insert.Scale.X == 0 || insert.Scale.Y == 0 {
		b.recordSkip(typeName, "degenerate_insert", base, "INSERT 使用零 XY 缩放，无法形成有效二维几何")
		return nil
	}
	local := insertTransform(insert, blockBase)
	combined := parent.compose(local)
	layer := resolvedLayer(b.doc, base, inheritedLayer)
	instance := blockName + "@" + handleString(base)
	if base == nil || base.Handle == 0 {
		instance = fmt.Sprintf("%s@source-%d", blockName, b.sourceIndex)
	}
	childPath := append(append([]string(nil), path...), instance)
	b.recordBlockParserSkippedEntities(insert.BlockHeader, base, blockName)
	b.blockStack[insert.BlockHeader] = true
	for _, child := range children {
		if err := b.visit(child, combined, childPath, depth+1, layer); err != nil {
			delete(b.blockStack, insert.BlockHeader)
			return err
		}
		if b.stopped {
			break
		}
	}
	if !b.stopped {
		for _, handle := range insert.Attribs {
			if attrib, exists := b.doc.Attribs[handle]; exists {
				if err := b.visit(attrib, combined, childPath, depth+1, layer); err != nil {
					delete(b.blockStack, insert.BlockHeader)
					return err
				}
			}
		}
	}
	delete(b.blockStack, insert.BlockHeader)
	b.stats.Exported[typeName]++
	return nil
}

// recordDocumentSkippedObjects 汇总 Document.Skipped 报告但未保留实体类型的解析失败对象。
func (b *builder) recordDocumentSkippedObjects() {
	count := b.doc.Skipped()
	if count <= 0 {
		return
	}
	b.stats.Complete = false
	b.stats.Skipped["DOCUMENT"] += count
	b.addDiagnostic("parser_decode_failure", "DOCUMENT", 0, fmt.Sprintf("Document.Skipped() 报告了 %d 个解析阶段跳过对象，未保留逐项实体类型", count))
}

// recordParserSkippedEntities 汇总 DXF 解析器在模型空间跳过且未进入实体模型的类型计数。
func (b *builder) recordParserSkippedEntities() {
	types := make([]string, 0, len(b.doc.UnsupportedEntityCounts))
	for typ := range b.doc.UnsupportedEntityCounts {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		count := b.doc.UnsupportedEntityCounts[typ]
		if count <= 0 {
			continue
		}
		b.stats.Complete = false
		b.stats.Skipped[typ] += count
		b.addDiagnostic("parser_unsupported_entity", typ, 0, fmt.Sprintf("DXF 解析器跳过了 %d 个此类型的模型空间实体", count))
	}
}

// recordBlockParserSkippedEntities 仅在块实例被引用时汇总其解析器跳过的子图元。
func (b *builder) recordBlockParserSkippedEntities(blockHandle uint64, insert *entity.BaseEntity, blockName string) {
	counts := b.doc.UnsupportedBlockEntityCounts[blockHandle]
	types := make([]string, 0, len(counts))
	for typ := range counts {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		count := counts[typ]
		if count <= 0 {
			continue
		}
		b.stats.Complete = false
		b.stats.Skipped[typ] += count
		b.addDiagnostic("parser_unsupported_block_entity", typ, baseHandle(insert), fmt.Sprintf("被引用块 %s 内解析器跳过了 %d 个此类型实体", blockName, count))
	}
}

// outputCoordinates 应用块变换与用户坐标转换，并校验有限值、WGS 84 范围及日期变更线。
func (b *builder) outputCoordinates(points []point2, transform affine, line bool) (any, error) {
	coords := make([][2]float64, 0, len(points))
	for _, source := range points {
		if !finite(source.x) || !finite(source.y) {
			return nil, errors.New("源坐标含 NaN 或无穷值")
		}
		p := transform.apply(source)
		if !finite(p.x) || !finite(p.y) {
			return nil, errors.New("块仿射变换产生非有限坐标")
		}
		if b.options.Mode == CoordinateModeWGS84 {
			longitude, latitude, err := b.options.Transform(p.x, p.y)
			if err != nil {
				return nil, fmt.Errorf("坐标转换失败: %w", err)
			}
			p = point2{x: longitude, y: latitude}
			if !finite(p.x) || !finite(p.y) {
				return nil, errors.New("坐标转换产生 NaN 或无穷值")
			}
			if p.x < -180 || p.x > 180 || p.y < -90 || p.y > 90 {
				return nil, fmt.Errorf("WGS 84 坐标越界: 经度=%g 纬度=%g", p.x, p.y)
			}
		}
		coords = append(coords, [2]float64{p.x, p.y})
	}
	if line && b.options.Mode == CoordinateModeWGS84 {
		for i := 1; i < len(coords); i++ {
			if math.Abs(coords[i][0]-coords[i-1][0]) > 180 {
				return nil, errors.New("几何跨越日期变更线，当前导出器不支持拆分")
			}
		}
	}
	if line {
		if len(coords) < 2 {
			return nil, errors.New("LineString 至少需要两个坐标")
		}
		return coords, nil
	}
	if len(coords) != 1 {
		return nil, errors.New("Point 必须且只能有一个坐标")
	}
	return coords[0], nil
}

// properties 生成源实体属性并按 CAD 图层 0 继承块实例图层。
func (b *builder) properties(base *entity.BaseEntity, typeName string, path []string, inheritedLayer uint64) properties {
	var handle uint64
	if base != nil {
		handle = base.Handle
	}
	layer := resolvedLayer(b.doc, base, inheritedLayer)
	layerName := fmt.Sprintf("LAYER_%X", layer)
	if layer == 0 {
		layerName = "0"
	}
	if color, ok := b.doc.LayerColors[layer]; ok && color.Name != "" {
		layerName = color.Name
	}
	p := properties{
		EntityType: typeName,
		Layer:      layerName,
		BlockPath:  append([]string(nil), path...),
	}
	if handle != 0 {
		p.SourceHandle = strconv.FormatUint(handle, 16)
	} else {
		p.SourceIndex = b.sourceIndex
	}
	if layer != 0 {
		p.LayerHandle = strconv.FormatUint(layer, 16)
	}
	return p
}

// recordSkip 汇总图元跳过原因并记录有限数量的诊断条目。
func (b *builder) recordSkip(typeName, code string, base *entity.BaseEntity, message string) {
	b.stats.Complete = false
	b.stats.Skipped[typeName]++
	b.addDiagnostic(code, typeName, baseHandle(base), message)
}

// addDiagnostic 追加诊断，超过上限时只标记截断而不继续增长内存；
// 原因计数不受上限影响，保证 DiagnosticsSummary 覆盖全部诊断。
func (b *builder) addDiagnostic(code, typeName string, handle uint64, message string) {
	b.stats.DiagnosticsSummary[code]++
	if len(b.stats.Diagnostics) >= diagnosticLimit {
		b.stats.DiagnosticsTruncated = true
		return
	}
	diagnostic := Diagnostic{Code: code, Type: typeName, Message: message}
	if handle != 0 {
		diagnostic.Handle = strconv.FormatUint(handle, 16)
	}
	b.stats.Diagnostics = append(b.stats.Diagnostics, diagnostic)
}

// sourceGeometry 将受支持的实体转换为 Point 或 CAD 平面坐标序列。
func sourceGeometry(ent any, doc *drawing.Document, options Options) (string, []point2, *geometryIssue, error) {
	switch e := ent.(type) {
	case *entity.EntPoint:
		if !baseExtrusionIsDefault(&e.BaseEntity) {
			return "", nil, issue("non_default_ocs", "POINT 挤出方向不是默认 XY 平面"), nil
		}
		if !finite3(e.Location) {
			return "", nil, nil, errors.New("POINT 坐标含非有限数值")
		}
		return "Point", []point2{{e.Location.X, e.Location.Y}}, nil, nil
	case *entity.EntLine:
		if !baseExtrusionIsDefault(&e.BaseEntity) {
			return "", nil, issue("non_default_ocs", "LINE 挤出方向不是默认 XY 平面"), nil
		}
		if !finite3(e.Start) || !finite3(e.End) {
			return "", nil, nil, errors.New("LINE 坐标含非有限数值")
		}
		if !samePlane(e.Start.Z, e.End.Z) {
			return "", nil, issue("non_planar", "LINE 两端不在同一 XY 平行平面"), nil
		}
		return "LineString", []point2{{e.Start.X, e.Start.Y}, {e.End.X, e.End.Y}}, nil, nil
	case *entity.EntLwPolyline:
		return lwPolylineGeometry(e, options)
	case *entity.EntPolyline2d:
		return polyline2dGeometry(e, doc, options)
	case *entity.EntCircle:
		if !baseExtrusionIsDefault(&e.BaseEntity) {
			return "", nil, issue("non_default_ocs", "CIRCLE 挤出方向不是默认 XY 平面"), nil
		}
		if !finite3(e.Center) || !finite(e.Radius) || e.Radius <= 0 {
			return "", nil, nil, errors.New("CIRCLE 坐标或半径无效")
		}
		points, curveErr := sampleEllipse(e.Center.X, e.Center.Y, e.Radius, e.Radius, 0, 2*math.Pi, options)
		if curveErr != nil {
			return curveIssueResult(curveErr)
		}
		return "LineString", points, nil, nil
	case *entity.EntArc:
		if !baseExtrusionIsDefault(&e.BaseEntity) {
			return "", nil, issue("non_default_ocs", "ARC 挤出方向不是默认 XY 平面"), nil
		}
		if !finite3(e.Center) || !finite(e.Radius) || e.Radius <= 0 || !finite(e.AngleStart) || !finite(e.AngleEnd) {
			return "", nil, nil, errors.New("ARC 坐标、半径或角度无效")
		}
		span := positiveSpan(e.AngleStart, e.AngleEnd)
		if span == 0 {
			return "", nil, issue("empty_curve", "ARC 起止角相同，无法构造有效线段"), nil
		}
		points, curveErr := sampleEllipse(e.Center.X, e.Center.Y, e.Radius, e.Radius, e.AngleStart, e.AngleStart+span, options)
		if curveErr != nil {
			return curveIssueResult(curveErr)
		}
		return "LineString", points, nil, nil
	case *entity.EntEllipse:
		if !isDefaultExtrusion(e.Extrusion) {
			return "", nil, issue("non_default_ocs", "ELLIPSE 挤出方向不是默认 XY 平面"), nil
		}
		major := math.Hypot(e.MajorAxis.X, e.MajorAxis.Y)
		if !finite3(e.Center) || !finite3(e.MajorAxis) || !finite(e.Ratio) || e.Ratio <= 0 || major <= 0 || !samePlane(e.MajorAxis.Z, 0) || !finite(e.StartAng) || !finite(e.EndAng) {
			return "", nil, issue("unsupported_ellipse", "ELLIPSE 不是有效的二维椭圆"), nil
		}
		span := positiveSpan(e.StartAng, e.EndAng)
		if span == 0 {
			span = 2 * math.Pi
		}
		points, curveErr := sampleParametric(func(angle float64) entity.Point3 {
			cosMajor, sinMajor := e.MajorAxis.X/major, e.MajorAxis.Y/major
			rx := major * math.Cos(angle)
			ry := major * e.Ratio * math.Sin(angle)
			return entity.Point3{
				X: e.Center.X + rx*cosMajor - ry*sinMajor,
				Y: e.Center.Y + rx*sinMajor + ry*cosMajor,
				Z: e.Center.Z,
			}
		}, e.StartAng, e.StartAng+span, major*math.Max(e.Ratio, 1/e.Ratio), options)
		if curveErr != nil {
			return curveIssueResult(curveErr)
		}
		return "LineString", points, nil, nil
	case *entity.EntSpline:
		points, curveErr := splineGeometry(e, options)
		if curveErr != nil {
			var sampleErr *curveIssue
			if errors.As(curveErr, &sampleErr) {
				return "", nil, issue(sampleErr.code, sampleErr.message), nil
			}
			return "", nil, nil, curveErr
		}
		return "LineString", points, nil, nil
	default:
		return "", nil, issue("unsupported_entity", "首版仅导出二维点、线与线性化曲线"), nil
	}
}

// lwPolylineGeometry 根据闭合标志、顶点与 bulge 生成二维 LineString。
func lwPolylineGeometry(e *entity.EntLwPolyline, options Options) (string, []point2, *geometryIssue, error) {
	if !isDefaultExtrusion(e.Extrusion) {
		return "", nil, issue("non_default_ocs", "LWPOLYLINE 挤出方向不是默认 XY 平面"), nil
	}
	if len(e.Vertices) < 2 {
		return "", nil, issue("invalid_polyline", "LWPOLYLINE 少于两个顶点"), nil
	}
	for _, p := range e.Vertices {
		if !finite(p.X) || !finite(p.Y) {
			return "", nil, nil, errors.New("LWPOLYLINE 顶点含非有限数值")
		}
	}
	closed := e.IsClosed()
	n := len(e.Vertices)
	repeatedEndpoint := samePoint2(e.Vertices[0], e.Vertices[n-1])
	segments := n - 1
	if closed && !repeatedEndpoint {
		segments = n
	}
	points := make([]point2, 0, n+8)
	points = append(points, point2{e.Vertices[0].X, e.Vertices[0].Y})
	omittedDegenerateBulges := 0
	if closed && repeatedEndpoint && n-1 < len(e.Bulges) {
		terminalBulge := e.Bulges[n-1]
		if !finite(terminalBulge) {
			return "", nil, nil, errors.New("LWPOLYLINE bulge 含非有限数值")
		}
		if terminalBulge != 0 {
			omittedDegenerateBulges++
		}
	}
	for i := 0; i < segments; i++ {
		j := (i + 1) % n
		start := e.Vertices[i]
		end := e.Vertices[j]
		bulge := 0.0
		if i < len(e.Bulges) {
			bulge = e.Bulges[i]
		}
		if !finite(bulge) {
			return "", nil, nil, errors.New("LWPOLYLINE bulge 含非有限数值")
		}
		if bulge == 0 {
			points = append(points, point2{end.X, end.Y})
		} else {
			if start.X == end.X && start.Y == end.Y {
				omittedDegenerateBulges++
				continue
			}
			arc, curveErr := sampleBulge(start, end, bulge, options)
			if curveErr != nil {
				var sampleErr *curveIssue
				if errors.As(curveErr, &sampleErr) {
					return "", nil, issue(sampleErr.code, sampleErr.message), nil
				}
				return "", nil, nil, curveErr
			}
			points = append(points, arc[1:]...)
		}
		if len(points) > options.MaxVerticesPerFeature {
			return "", nil, issue("vertex_limit_exceeded", fmt.Sprintf("LWPOLYLINE 需要超过 %d 个顶点", options.MaxVerticesPerFeature)), nil
		}
	}
	if len(points) < 2 {
		if omittedDegenerateBulges > 0 {
			return "", nil, issue("invalid_bulge_segment", "LWPOLYLINE 仅包含起止点重合的非零 bulge 段，无法形成线几何"), nil
		}
		return "", nil, issue("invalid_polyline", "LWPOLYLINE 无法形成至少两个坐标的线几何"), nil
	}
	if !validPlanar(points) {
		return "", nil, nil, errors.New("LWPOLYLINE 离散结果含非有限坐标")
	}
	if omittedDegenerateBulges > 0 {
		return "LineString", points, &geometryIssue{
			code:    "degenerate_bulge_segment_omitted",
			message: fmt.Sprintf("忽略了 %d 个起止顶点完全重合、无法定义圆弧的非零 bulge 段；其余多段线几何已导出", omittedDegenerateBulges),
			partial: true,
		}, nil
	}
	return "LineString", points, nil, nil
}

// polyline2dGeometry 根据 owner 句柄聚合二维 POLYLINE 顶点与 bulge。
func polyline2dGeometry(e *entity.EntPolyline2d, doc *drawing.Document, options Options) (string, []point2, *geometryIssue, error) {
	if !isDefaultExtrusion(e.Extrusion) {
		return "", nil, issue("non_default_ocs", "POLYLINE 二维挤出方向不是默认 XY 平面"), nil
	}
	if len(e.OwnedHandles) < 2 {
		return "", nil, issue("invalid_polyline", "POLYLINE 二维顶点不足或未能聚合"), nil
	}
	vertices := make([]entity.EntVertex2d, 0, len(e.OwnedHandles))
	for _, handle := range e.OwnedHandles {
		value, ok := doc.ByHandle[handle]
		vertex, valid := value.(*entity.EntVertex2d)
		if !ok || !valid {
			return "", nil, issue("missing_polyline_vertex", fmt.Sprintf("POLYLINE 二维顶点句柄 %s 缺失", strconv.FormatUint(handle, 16))), nil
		}
		if !finite3(vertex.Position) {
			return "", nil, nil, errors.New("POLYLINE 二维顶点含非有限坐标")
		}
		vertices = append(vertices, *vertex)
	}
	first := entity.Point2{X: vertices[0].Position.X, Y: vertices[0].Position.Y}
	last := entity.Point2{X: vertices[len(vertices)-1].Position.X, Y: vertices[len(vertices)-1].Position.Y}
	repeatedEndpoint := samePoint2(first, last)
	closed := e.Flags&1 != 0 || repeatedEndpoint
	segments := len(vertices) - 1
	if closed && !repeatedEndpoint {
		segments++
	}
	points := make([]point2, 0, len(vertices)+8)
	points = append(points, point2{vertices[0].Position.X, vertices[0].Position.Y})
	omittedDegenerateBulges := 0
	if closed && repeatedEndpoint && vertices[len(vertices)-1].Bulge != 0 {
		if !finite(vertices[len(vertices)-1].Bulge) {
			return "", nil, nil, errors.New("POLYLINE 二维 bulge 含非有限数值")
		}
		omittedDegenerateBulges++
	}
	for i := 0; i < segments; i++ {
		j := (i + 1) % len(vertices)
		start := vertices[i]
		end := vertices[j]
		if !samePlane(start.Position.Z, end.Position.Z) {
			return "", nil, issue("non_planar", "POLYLINE 二维顶点不在同一 XY 平行平面"), nil
		}
		if start.Bulge == 0 {
			points = append(points, point2{end.Position.X, end.Position.Y})
		} else {
			arc, curveErr := sampleBulge(entity.Point2{X: start.Position.X, Y: start.Position.Y}, entity.Point2{X: end.Position.X, Y: end.Position.Y}, start.Bulge, options)
			if curveErr != nil {
				var sampleErr *curveIssue
				if errors.As(curveErr, &sampleErr) {
					return "", nil, issue(sampleErr.code, sampleErr.message), nil
				}
				return "", nil, nil, curveErr
			}
			points = append(points, arc[1:]...)
		}
		if len(points) > options.MaxVerticesPerFeature {
			return "", nil, issue("vertex_limit_exceeded", fmt.Sprintf("POLYLINE 二维需要超过 %d 个顶点", options.MaxVerticesPerFeature)), nil
		}
	}
	if omittedDegenerateBulges > 0 {
		return "LineString", points, &geometryIssue{
			code:    "degenerate_bulge_segment_omitted",
			message: fmt.Sprintf("忽略了 %d 个起止顶点完全重合、无法定义圆弧的非零 bulge 段；其余多段线几何已导出", omittedDegenerateBulges),
			partial: true,
		}, nil
	}
	return "LineString", points, nil, nil
}

// sampleBulge 按源坐标中的 bulge 圆弧及弦高误差离散一段多段线。
func sampleBulge(start, end entity.Point2, bulge float64, options Options) ([]point2, error) {
	chord := math.Hypot(end.X-start.X, end.Y-start.Y)
	if chord == 0 {
		return nil, &curveIssue{code: "invalid_bulge_segment", message: "bulge 段的起止点重合"}
	}
	theta := 4 * math.Atan(bulge)
	radius := chord * (1 + bulge*bulge) / (4 * math.Abs(bulge))
	if !finite(theta) || !finite(radius) || radius <= 0 {
		return nil, errors.New("bulge 段半径或角度无效")
	}
	segments, err := segmentCount(radius, math.Abs(theta), options)
	if err != nil {
		return nil, err
	}
	offset := chord * (1 - bulge*bulge) / (4 * bulge)
	nx, ny := -(end.Y-start.Y)/chord, (end.X-start.X)/chord
	cx := (start.X+end.X)/2 + nx*offset
	cy := (start.Y+end.Y)/2 + ny*offset
	startAngle := math.Atan2(start.Y-cy, start.X-cx)
	points := make([]point2, segments+1)
	for i := 0; i <= segments; i++ {
		angle := startAngle + theta*float64(i)/float64(segments)
		points[i] = point2{cx + radius*math.Cos(angle), cy + radius*math.Sin(angle)}
	}
	points[0], points[len(points)-1] = point2{start.X, start.Y}, point2{end.X, end.Y}
	return points, nil
}

// sampleEllipse 按最大曲率半径、角度范围与弦高误差离散椭圆或圆弧。
func sampleEllipse(cx, cy, radiusX, radiusY, start, end float64, options Options) ([]point2, error) {
	maxRadius := math.Max(radiusX, radiusY)
	return sampleParametric(func(angle float64) entity.Point3 {
		return entity.Point3{X: cx + radiusX*math.Cos(angle), Y: cy + radiusY*math.Sin(angle)}
	}, start, end, maxRadius, options)
}

// sampleParametric 对参数曲线按保守曲率半径估算的弦高误差离散。
func sampleParametric(pointAt func(float64) entity.Point3, start, end, maxRadius float64, options Options) ([]point2, error) {
	span := math.Abs(end - start)
	if !finite(span) || !finite(maxRadius) || maxRadius <= 0 {
		return nil, errors.New("曲线范围或半径无效")
	}
	segments, err := segmentCount(maxRadius, span, options)
	if err != nil {
		return nil, err
	}
	points := make([]point2, segments+1)
	for i := 0; i <= segments; i++ {
		p := pointAt(start + (end-start)*float64(i)/float64(segments))
		if !finite3(p) {
			return nil, errors.New("曲线离散产生非有限坐标")
		}
		points[i] = point2{p.X, p.Y}
	}
	return points, nil
}

// segmentCount 根据最大允许弦高误差计算离散线段数并执行顶点上限检查。
func segmentCount(radius, span float64, options Options) (int, error) {
	if radius <= 0 || !finite(radius) || !finite(span) {
		return 0, errors.New("曲线半径或角度无效")
	}
	tolerance := options.CurveTolerance
	maxAngle := math.Pi
	ratio := tolerance / radius
	if ratio < 1 {
		maxAngle = 4 * math.Asin(math.Sqrt(ratio/2))
	}
	if maxAngle <= 0 || !finite(maxAngle) {
		return 0, &curveIssue{code: "vertex_limit_exceeded", message: "曲线精度超出可表示的离散范围"}
	}
	required := math.Ceil(span / maxAngle)
	if !finite(required) || required+1 > float64(options.MaxVerticesPerFeature) {
		return 0, &curveIssue{code: "vertex_limit_exceeded", message: fmt.Sprintf("曲线要求的弦高误差需要超过 %d 个顶点", options.MaxVerticesPerFeature)}
	}
	segments := int(required)
	if segments < 1 {
		segments = 1
	}
	return segments, nil
}

// hasControlSpline 判断 SPLINE 是否具备次数、控制点和长度严格匹配的节点向量。
func hasControlSpline(spline *entity.EntSpline) bool {
	degree := int(spline.Degree)
	return len(spline.ControlPoints) >= 2 && degree >= 1 && degree < len(spline.ControlPoints) && len(spline.Knots) == len(spline.ControlPoints)+degree+1
}

// homogeneousPoint 保存三维坐标乘权重后的齐次分量及权重。
type homogeneousPoint [4]float64

// splineBezierSpan 保存一个非零节点区间对应的有理 Bezier 控制点。
type splineBezierSpan struct {
	controls []homogeneousPoint
}

// splineGeometry 仅在正权重有理 Bezier 控制多边形可为每段提供误差上界时导出 SPLINE。
func splineGeometry(spline *entity.EntSpline, options Options) ([]point2, error) {
	if spline.Degree > 3 {
		return nil, &curveIssue{code: "spline_degree_unsupported", message: "高于三次的 SPLINE 无法用当前控制多边形上界限制最大误差"}
	}
	if spline.Scenario == 2 && !hasControlSpline(spline) {
		return nil, &curveIssue{code: "fit_spline_unsupported", message: "SPLINE 拟合点模式未保留完整控制曲线与切线语义，无法保证离散误差"}
	}
	if !hasControlSpline(spline) {
		return nil, &curveIssue{code: "invalid_spline", message: "SPLINE 控制点、次数或节点向量不完整"}
	}
	for i, knot := range spline.Knots {
		if !finite(knot) || (i > 0 && knot < spline.Knots[i-1]) {
			return nil, &curveIssue{code: "invalid_spline_knots", message: "SPLINE 节点向量含非有限值或逆序区间"}
		}
	}
	degree := int(spline.Degree)
	for i := 0; i < len(spline.Knots); {
		end := i + 1
		for end < len(spline.Knots) && spline.Knots[end] == spline.Knots[i] {
			end++
		}
		if end-i > degree+1 {
			return nil, &curveIssue{code: "invalid_spline_knots", message: "SPLINE 节点重数超过次数上限"}
		}
		i = end
	}
	start, end := spline.Knots[degree], spline.Knots[len(spline.ControlPoints)]
	if !finite(start) || !finite(end) || end <= start {
		return nil, &curveIssue{code: "invalid_spline_knots", message: "SPLINE 有效节点范围为空或无效"}
	}
	for i := 0; i <= degree; i++ {
		if spline.Knots[i] != start || spline.Knots[len(spline.Knots)-1-i] != end {
			return nil, &curveIssue{code: "spline_knot_vector_unsupported", message: "SPLINE 非夹持端点节点向量当前无法建立严格的 Bezier 误差上界"}
		}
	}
	if len(spline.Weights) != 0 && len(spline.Weights) != len(spline.ControlPoints) {
		return nil, &curveIssue{code: "invalid_spline_weights", message: "SPLINE 权重数量与控制点数量不一致"}
	}
	if spline.Rational && len(spline.Weights) != len(spline.ControlPoints) {
		return nil, &curveIssue{code: "invalid_spline_weights", message: "有理 SPLINE 缺少完整控制点权重"}
	}
	controls := make([]homogeneousPoint, len(spline.ControlPoints))
	for i, point := range spline.ControlPoints {
		if !finite3(point) {
			return nil, errors.New("SPLINE 控制点含非有限坐标")
		}
		weight := 1.0
		if len(spline.Weights) != 0 {
			weight = spline.Weights[i]
		}
		if !finite(weight) || weight <= 0 {
			return nil, &curveIssue{code: "spline_weights_unsupported", message: "SPLINE 权重不是有限正数，无法使用凸包上界保证最大误差"}
		}
		controls[i] = homogeneousPoint{point.X * weight, point.Y * weight, point.Z * weight, weight}
		if !finiteHomogeneous(controls[i]) {
			return nil, &curveIssue{code: "spline_weights_unsupported", message: "SPLINE 齐次控制点超出有限数值范围，无法保证最大误差"}
		}
	}
	spans, err := splineBezierDecomposition(controls, spline.Knots, degree)
	if err != nil {
		return nil, &curveIssue{code: "spline_tolerance_unverified", message: "SPLINE 无法转换为可验证的 Bezier 段，已保守跳过"}
	}
	points3 := make([]entity.Point3, 0, options.MaxVerticesPerFeature)
	for _, span := range spans {
		bezier := span.controls
		startPoint, err := homogeneousToPoint(bezier[0])
		if err != nil {
			return nil, &curveIssue{code: "spline_tolerance_unverified", message: "SPLINE Bezier 控制点无法安全归一化，已保守跳过"}
		}
		if len(points3) == 0 {
			points3 = append(points3, startPoint)
		} else if !samePoint3(points3[len(points3)-1], startPoint) {
			return nil, &curveIssue{code: "discontinuous_spline", message: "SPLINE 相邻节点区间不连续，不能安全连接为单一 LineString"}
		}
		if err := flattenSplineBezier(bezier, options.CurveTolerance, options.MaxVerticesPerFeature, 0, &points3); err != nil {
			return nil, err
		}
	}
	if len(points3) < 2 {
		return nil, &curveIssue{code: "invalid_spline", message: "SPLINE 未生成有效曲线段"}
	}
	baseZ := points3[0].Z
	points := make([]point2, len(points3))
	for i, point := range points3 {
		if !finite3(point) {
			return nil, errors.New("SPLINE 离散结果含非有限坐标")
		}
		if !samePlane(baseZ, point.Z) {
			return nil, &curveIssue{code: "non_planar", message: "SPLINE 控制曲线不在同一 XY 平行平面"}
		}
		points[i] = point2{point.X, point.Y}
	}
	return points, nil
}

// splineBezierDecomposition 逐节点区间重建齐次 Bezier 控制点，避免逐节点插入复制整条控制网。
// 每个非零节点区间内的齐次曲线次数不超过 degree，degree+1 个不同参数值即可唯一确定 Bernstein 控制点。
func splineBezierDecomposition(controls []homogeneousPoint, knots []float64, degree int) ([]splineBezierSpan, error) {
	spans := make([]splineBezierSpan, 0, len(controls)-degree)
	for span := degree; span < len(controls); span++ {
		start, end := knots[span], knots[span+1]
		if end <= start {
			continue
		}
		samples := make([]homogeneousPoint, degree+1)
		previousParameter := start
		for i := range samples {
			fraction := float64(i) / float64(degree)
			parameter := start + (end-start)*fraction
			if i > 0 && parameter <= previousParameter {
				return nil, errors.New("SPLINE 节点跨度不足以区分 Bezier 插值参数")
			}
			sample, err := deBoorHomogeneous(controls, knots, degree, span, parameter)
			if err != nil {
				return nil, err
			}
			samples[i] = sample
			previousParameter = parameter
		}
		bezier, err := bezierControlsFromSamples(samples, degree)
		if err != nil {
			return nil, err
		}
		for _, control := range bezier {
			if !finiteHomogeneous(control) || control[3] <= 0 {
				return nil, errors.New("SPLINE Bezier 控制点不满足正权重凸包条件")
			}
		}
		spans = append(spans, splineBezierSpan{controls: bezier})
	}
	if len(spans) == 0 {
		return nil, errors.New("SPLINE 没有非零节点区间")
	}
	return spans, nil
}

// deBoorHomogeneous 在指定节点区间内求值未归一化的齐次 B 样条。
func deBoorHomogeneous(controls []homogeneousPoint, knots []float64, degree, span int, parameter float64) (homogeneousPoint, error) {
	if degree < 1 || span < degree || span >= len(controls) || !finite(parameter) {
		return homogeneousPoint{}, errors.New("SPLINE 次数、节点区间或参数无效")
	}
	points := append([]homogeneousPoint(nil), controls[span-degree:span+1]...)
	for order := 1; order <= degree; order++ {
		for j := degree; j >= order; j-- {
			index := span - degree + j
			endIndex := index + degree - order + 1
			if index < 0 || endIndex >= len(knots) {
				return homogeneousPoint{}, errors.New("SPLINE 节点向量索引无效")
			}
			alpha := 0.0
			if denominator := knots[endIndex] - knots[index]; denominator != 0 {
				alpha = (parameter - knots[index]) / denominator
			}
			if !finite(alpha) || alpha < 0 || alpha > 1 {
				return homogeneousPoint{}, errors.New("SPLINE 齐次求值比例无效")
			}
			for component := range points[j] {
				points[j][component] = (1-alpha)*points[j-1][component] + alpha*points[j][component]
			}
			if !finiteHomogeneous(points[j]) {
				return homogeneousPoint{}, errors.New("SPLINE 齐次求值产生非有限数值")
			}
		}
	}
	return points[degree], nil
}

// bezierControlsFromSamples 将齐次多项式在等距参数的次数加一组值还原为 Bernstein 控制点。
func bezierControlsFromSamples(samples []homogeneousPoint, degree int) ([]homogeneousPoint, error) {
	size := degree + 1
	matrix := make([][]float64, size)
	for row, sample := range samples {
		matrix[row] = make([]float64, size+4)
		parameter := float64(row) / float64(degree)
		for column := 0; column < size; column++ {
			matrix[row][column] = bernsteinBasis(degree, column, parameter)
		}
		for component, value := range sample {
			matrix[row][size+component] = value
		}
	}
	for pivot := 0; pivot < size; pivot++ {
		best := pivot
		for row := pivot + 1; row < size; row++ {
			if math.Abs(matrix[row][pivot]) > math.Abs(matrix[best][pivot]) {
				best = row
			}
		}
		if !finite(matrix[best][pivot]) || matrix[best][pivot] == 0 {
			return nil, errors.New("SPLINE Bernstein 控制点插值矩阵奇异")
		}
		matrix[pivot], matrix[best] = matrix[best], matrix[pivot]
		divisor := matrix[pivot][pivot]
		for column := pivot; column < size+4; column++ {
			matrix[pivot][column] /= divisor
		}
		for row := 0; row < size; row++ {
			if row == pivot {
				continue
			}
			factor := matrix[row][pivot]
			for column := pivot; column < size+4; column++ {
				matrix[row][column] -= factor * matrix[pivot][column]
			}
		}
	}
	controls := make([]homogeneousPoint, size)
	for i := range controls {
		for component := range controls[i] {
			controls[i][component] = matrix[i][size+component]
		}
		if !finiteHomogeneous(controls[i]) {
			return nil, errors.New("SPLINE Bernstein 控制点插值产生非有限数值")
		}
	}
	return controls, nil
}

// bernsteinBasis 计算次数不超过三次的 Bernstein 基函数值。
func bernsteinBasis(degree, index int, parameter float64) float64 {
	coefficients := [4][4]float64{{1}, {1, 1}, {1, 2, 1}, {1, 3, 3, 1}}
	return coefficients[degree][index] * math.Pow(parameter, float64(index)) * math.Pow(1-parameter, float64(degree-index))
}

// flattenSplineBezier 以正权重有理 Bezier 控制点凸包到弦段的距离作为最大偏差上界递归细分。
// 距离弦段不超过容差的凸集包含全部控制点，因此也包含该 Bezier 段的任意曲线上点。
func flattenSplineBezier(controls []homogeneousPoint, tolerance float64, maxVertices, depth int, out *[]entity.Point3) error {
	if len(*out) >= maxVertices {
		return &curveIssue{code: "vertex_limit_exceeded", message: fmt.Sprintf("SPLINE 离散需要超过 %d 个顶点", maxVertices)}
	}
	points := make([]entity.Point3, len(controls))
	deviation := 0.0
	for i, control := range controls {
		point, err := homogeneousToPoint(control)
		if err != nil {
			return &curveIssue{code: "spline_tolerance_unverified", message: "SPLINE Bezier 控制点无法安全归一化，已保守跳过"}
		}
		points[i] = point
	}
	for _, point := range points {
		deviation = math.Max(deviation, distanceToChord(point, points[0], points[len(points)-1]))
	}
	if deviation <= tolerance {
		*out = append(*out, points[len(points)-1])
		return nil
	}
	if depth >= 24 {
		return &curveIssue{code: "curve_tolerance_unmet", message: "SPLINE 控制多边形上界在递归细分上限内仍未满足曲线精度"}
	}
	left, right := splitSplineBezier(controls)
	if err := flattenSplineBezier(left, tolerance, maxVertices, depth+1, out); err != nil {
		return err
	}
	return flattenSplineBezier(right, tolerance, maxVertices, depth+1, out)
}

// splitSplineBezier 使用齐次 de Casteljau 递推在参数中点拆分有理 Bezier 控制多边形。
func splitSplineBezier(controls []homogeneousPoint) ([]homogeneousPoint, []homogeneousPoint) {
	left := make([]homogeneousPoint, len(controls))
	right := make([]homogeneousPoint, len(controls))
	work := append([]homogeneousPoint(nil), controls...)
	left[0], right[len(right)-1] = work[0], work[len(work)-1]
	for level := 1; level < len(controls); level++ {
		for i := 0; i < len(controls)-level; i++ {
			for component := range work[i] {
				work[i][component] = (work[i][component] + work[i+1][component]) / 2
			}
		}
		left[level] = work[0]
		right[len(right)-level-1] = work[len(controls)-level-1]
	}
	return left, right
}

// homogeneousToPoint 将正权重齐次控制点归一化为三维点。
func homogeneousToPoint(control homogeneousPoint) (entity.Point3, error) {
	if !finiteHomogeneous(control) || control[3] <= 0 {
		return entity.Point3{}, errors.New("SPLINE 齐次控制点权重无效")
	}
	point := entity.Point3{X: control[0] / control[3], Y: control[1] / control[3], Z: control[2] / control[3]}
	if !finite3(point) {
		return entity.Point3{}, errors.New("SPLINE 齐次控制点归一化产生非有限坐标")
	}
	return point, nil
}

// finiteHomogeneous 检查齐次控制点的所有分量是否有限。
func finiteHomogeneous(point homogeneousPoint) bool {
	for _, value := range point {
		if !finite(value) {
			return false
		}
	}
	return true
}

// distanceToChord 计算三维控制点到端点线段的距离。
func distanceToChord(point, start, end entity.Point3) float64 {
	dx, dy, dz := end.X-start.X, end.Y-start.Y, end.Z-start.Z
	length2 := dx*dx + dy*dy + dz*dz
	if length2 == 0 {
		return math.Sqrt(math.Pow(point.X-start.X, 2) + math.Pow(point.Y-start.Y, 2) + math.Pow(point.Z-start.Z, 2))
	}
	t := ((point.X-start.X)*dx + (point.Y-start.Y)*dy + (point.Z-start.Z)*dz) / length2
	t = math.Max(0, math.Min(1, t))
	qx, qy, qz := start.X+t*dx, start.Y+t*dy, start.Z+t*dz
	return math.Sqrt(math.Pow(point.X-qx, 2) + math.Pow(point.Y-qy, 2) + math.Pow(point.Z-qz, 2))
}

// blockMetadata 从 BLOCK_HEADER 对象中读取可信的二维基点与块名。
func blockMetadata(doc *drawing.Document, handle uint64) (point2, string, bool) {
	generic := doc.InternalObjs[handle]
	if generic == nil {
		return point2{}, "", false
	}
	name, _ := generic.Field("name").(string)
	base, ok := numericPoint(generic.Field("base_pt"))
	if !ok || name == "" {
		return point2{}, "", false
	}
	return point2{x: base[0], y: base[1]}, name, true
}

// numericPoint 解析 ObjGeneric 中的三维数值数组。
func numericPoint(value any) ([3]float64, bool) {
	var out [3]float64
	switch values := value.(type) {
	case []float64:
		if len(values) != 3 {
			return out, false
		}
		copy(out[:], values)
	case []any:
		if len(values) != 3 {
			return out, false
		}
		for i, item := range values {
			number, ok := item.(float64)
			if !ok {
				return out, false
			}
			out[i] = number
		}
	default:
		return out, false
	}
	return out, finite(out[0]) && finite(out[1]) && finite(out[2])
}

// insertTransform 构造先减块基点、再缩放旋转、最后平移的完整二维仿射矩阵。
func insertTransform(insert *entity.EntInsert, base point2) affine {
	cosine, sine := math.Cos(insert.Rotation), math.Sin(insert.Rotation)
	a, b := cosine*insert.Scale.X, sine*insert.Scale.X
	c, d := -sine*insert.Scale.Y, cosine*insert.Scale.Y
	return affine{
		a: a, b: b, c: c, d: d,
		e: insert.Position.X - a*base.x - c*base.y,
		f: insert.Position.Y - b*base.x - d*base.y,
	}
}

// maxScale 计算二维仿射线性部分的最大奇异值，用于收紧块内曲线离散误差。
func (t affine) maxScale() float64 {
	scale := math.Max(math.Max(math.Abs(t.a), math.Abs(t.b)), math.Max(math.Abs(t.c), math.Abs(t.d)))
	if scale == 0 {
		return 0
	}
	a, b, c, d := t.a/scale, t.b/scale, t.c/scale, t.d/scale
	left, right, cross := a*a+b*b, c*c+d*d, a*c+b*d
	lambda := (left + right + math.Hypot(left-right, 2*cross)) / 2
	return scale * math.Sqrt(lambda)
}

// apply 将二维仿射变换应用到一个点。
func (t affine) apply(point point2) point2 {
	return point2{x: t.a*point.x + t.c*point.y + t.e, y: t.b*point.x + t.d*point.y + t.f}
}

// compose 返回先应用 child、再应用当前矩阵的复合变换。
func (t affine) compose(child affine) affine {
	return affine{
		a: t.a*child.a + t.c*child.b,
		b: t.b*child.a + t.d*child.b,
		c: t.a*child.c + t.c*child.d,
		d: t.b*child.c + t.d*child.d,
		e: t.a*child.e + t.c*child.f + t.e,
		f: t.b*child.e + t.d*child.f + t.f,
	}
}

// baseExtrusionIsDefault 从 DWG/DXF 实体的公共扩展字段检查默认 OCS 法向。
func baseExtrusionIsDefault(base *entity.BaseEntity) bool {
	if base == nil || base.Extra == nil {
		return true
	}
	value, ok := base.Extra["extrusion"]
	if !ok {
		return true
	}
	normal, ok := numericPoint(value)
	return ok && isDefaultExtrusion(entity.Point3{X: normal[0], Y: normal[1], Z: normal[2]})
}

// isDefaultExtrusion 判断实体是否位于默认 XY 平面，兼容 DXF 中未显式写出的默认向量。
func isDefaultExtrusion(normal entity.Point3) bool {
	if normal == (entity.Point3{}) {
		return true
	}
	return finite3(normal) && math.Abs(normal.X) <= 1e-9 && math.Abs(normal.Y) <= 1e-9 && math.Abs(normal.Z-1) <= 1e-9
}

// usesCurveTolerance 判断源几何是否需要将弦高误差按块缩放换算。
func usesCurveTolerance(ent any) bool {
	switch ent.(type) {
	case *entity.EntLwPolyline, *entity.EntPolyline2d, *entity.EntCircle, *entity.EntArc, *entity.EntEllipse, *entity.EntSpline:
		return true
	default:
		return false
	}
}

// entityTypeName 读取解析模型提供的实体名，并为手工构造或未知实体补充类型名。
func entityTypeName(ent any, base *entity.BaseEntity) string {
	if base != nil && base.TypeName != "" {
		return base.TypeName
	}
	switch ent.(type) {
	case *entity.EntPoint:
		return "POINT"
	case *entity.EntLine:
		return "LINE"
	case *entity.EntLwPolyline:
		return "LWPOLYLINE"
	case *entity.EntPolyline2d:
		return "POLYLINE_2D"
	case *entity.EntCircle:
		return "CIRCLE"
	case *entity.EntArc:
		return "ARC"
	case *entity.EntEllipse:
		return "ELLIPSE"
	case *entity.EntSpline:
		return "SPLINE"
	case *entity.EntInsert:
		return "INSERT"
	default:
		return "UNKNOWN"
	}
}

// resolvedLayer 使块内图层 0（含非零句柄的同名图层）继承所在 INSERT 的有效图层。
func resolvedLayer(doc *drawing.Document, base *entity.BaseEntity, inherited uint64) uint64 {
	if base == nil || base.Layer == 0 {
		return inherited
	}
	if layer, ok := doc.LayerColors[base.Layer]; ok && strings.EqualFold(strings.TrimSpace(layer.Name), "0") {
		return inherited
	}
	return base.Layer
}

// handleString 返回 CAD 句柄的小写十六进制字符串。
func handleString(base *entity.BaseEntity) string {
	if base == nil || base.Handle == 0 {
		return ""
	}
	return strconv.FormatUint(base.Handle, 16)
}

// baseHandle 返回实体公共字段中的源句柄。
func baseHandle(base *entity.BaseEntity) uint64 {
	if base == nil {
		return 0
	}
	return base.Handle
}

// curveIssueResult 将可恢复的曲线离散限制转成统一的实体几何结果。
func curveIssueResult(err error) (string, []point2, *geometryIssue, error) {
	var sampleErr *curveIssue
	if errors.As(err, &sampleErr) {
		return "", nil, issue(sampleErr.code, sampleErr.message), nil
	}
	return "", nil, nil, err
}

// issue 构造图元级可诊断限制。
func issue(code, message string) *geometryIssue {
	return &geometryIssue{code: code, message: message}
}

// positiveSpan 将角度差归一化到正向的 [0, 2π] 范围。
func positiveSpan(start, end float64) float64 {
	span := math.Mod(end-start, 2*math.Pi)
	if span < 0 {
		span += 2 * math.Pi
	}
	return span
}

// samePoint2 判断两个二维点是否精确重合，避免尺度相关容差吞掉真实短边。
func samePoint2(a, b entity.Point2) bool {
	return a.X == b.X && a.Y == b.Y
}

// samePoint3 判断两个三维样条采样点是否连续。
func samePoint3(a, b entity.Point3) bool {
	return samePlane(a.X, b.X) && samePlane(a.Y, b.Y) && samePlane(a.Z, b.Z)
}

// samePlane 判断两个 Z 值是否可视为同一平面。
func samePlane(a, b float64) bool {
	return finite(a) && finite(b) && math.Abs(a-b) <= 1e-9*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

// validPlanar 检查二维曲线采样结果均为有限坐标。
func validPlanar(points []point2) bool {
	for _, p := range points {
		if !finite(p.x) || !finite(p.y) {
			return false
		}
	}
	return true
}

// finite3 检查三维点中的每个分量是否有限。
func finite3(point entity.Point3) bool {
	return finite(point.X) && finite(point.Y) && finite(point.Z)
}

// finite 判断浮点数是否为有限数。
func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
