package geojson

import (
	"bytes"
	"testing"

	"github.com/unitedrhino/go-cad/internal/drawing"
	"github.com/unitedrhino/go-cad/internal/entity"
	"github.com/unitedrhino/go-cad/internal/object"
)

// TestWriteIgnoresBlockStructureMarkers 验证无几何的 BLOCK/ENDBLK/SEQEND 标记不会被报告为跳过。
func TestWriteIgnoresBlockStructureMarkers(t *testing.T) {
	doc := &drawing.Document{ModelSpace: []any{
		&entity.EntBlockLike{BaseEntity: entity.BaseEntity{Handle: 1, TypeName: "BLOCK"}, Name: "blk"},
		&entity.EntBlockLike{BaseEntity: entity.BaseEntity{Handle: 2, TypeName: "ENDBLK"}},
		&entity.EntBlockLike{BaseEntity: entity.BaseEntity{Handle: 3, TypeName: "SEQEND"}},
	}}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Complete || len(stats.Skipped) != 0 || len(stats.Diagnostics) != 0 || len(stats.Exported) != 0 {
		t.Fatalf("无几何结构标记不应改变导出统计: %+v", stats)
	}
	if features := decodeFeatures(t, output.Bytes()).Features; len(features) != 0 {
		t.Fatalf("结构标记不应生成几何: %+v", features)
	}
}

// TestWriteLayerZeroNameInNestedInsertInheritsLayer 验证非零句柄且名称为 0 的嵌套块图层继承顶层 INSERT 图层。
func TestWriteLayerZeroNameInNestedInsertInheritsLayer(t *testing.T) {
	doc := &drawing.Document{
		ModelSpace: []any{&entity.EntInsert{
			BaseEntity: entity.BaseEntity{Handle: 0x10, Layer: 0x22, TypeName: "INSERT"},
			Scale:      entity.Point3{X: 1, Y: 1, Z: 1}, BlockHeader: 1,
		}},
		Blocks: map[uint64][]any{
			1: {&entity.EntInsert{
				BaseEntity: entity.BaseEntity{Handle: 0x11, Layer: 0x30, TypeName: "INSERT"},
				Position:   entity.Point3{X: 10}, Scale: entity.Point3{X: 1, Y: 1, Z: 1}, BlockHeader: 2,
			}},
			2: {
				&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 0x12, Layer: 0x31, TypeName: "LINE"}, Start: entity.Point3{}, End: entity.Point3{X: 1}},
				&entity.EntPoint{BaseEntity: entity.BaseEntity{Handle: 0x13, Layer: 0x31, TypeName: "POINT"}, Location: entity.Point3{X: 2}},
			},
		},
		InternalObjs: map[uint64]*object.ObjGeneric{
			1: blockObject("outer", []float64{0, 0, 0}),
			2: blockObject("inner", []float64{0, 0, 0}),
		},
		LayerColors: map[uint64]drawing.LayerColor{
			0x22: {Name: "frame"},
			0x30: {Name: "0"},
			0x31: {Name: "0"},
		},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatal(err)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	if !stats.Complete || len(features) != 2 {
		t.Fatalf("嵌套图层 0 块导出结果不符: stats=%+v features=%d", stats, len(features))
	}
	for _, feature := range features {
		if feature.Properties.Layer != "frame" || feature.Properties.LayerHandle != "22" || len(feature.Properties.BlockPath) != 2 {
			t.Fatalf("非零句柄的图层 0 未继承顶层 INSERT 图层: %+v", feature.Properties)
		}
	}
}

// TestWriteAttdefDefinitionIsNotReportedAsSkipped 验证 ATTDEF 定义不会与实际 ATTRIB 值混淆。
func TestWriteAttdefDefinitionIsNotReportedAsSkipped(t *testing.T) {
	attrib := &entity.EntAttrib{BaseEntity: entity.BaseEntity{Handle: 0x30, TypeName: "ATTRIB"}, Text: "value", Tag: "TAG1", Insertion: entity.Point3{X: 1, Y: 1}}
	insert := &entity.EntInsert{
		BaseEntity: entity.BaseEntity{Handle: 0x10, TypeName: "INSERT"},
		Scale:      entity.Point3{X: 1, Y: 1, Z: 1}, BlockHeader: 1, Attribs: []uint64{attrib.Handle},
	}
	doc := &drawing.Document{
		ModelSpace: []any{insert},
		Blocks: map[uint64][]any{1: {
			&entity.EntAttrib{BaseEntity: entity.BaseEntity{Handle: 0x20, TypeName: "ATTDEF"}, Text: "default", Tag: "TAG1", Insertion: entity.Point3{X: 1, Y: 1}},
			&entity.EntLine{BaseEntity: entity.BaseEntity{Handle: 0x21, TypeName: "LINE"}, Start: entity.Point3{}, End: entity.Point3{X: 2}},
		}},
		InternalObjs: map[uint64]*object.ObjGeneric{1: blockObject("attrs", []float64{0, 0, 0})},
		Attribs:      map[uint64]*entity.EntAttrib{attrib.Handle: attrib},
	}
	var output bytes.Buffer
	stats, err := Write(doc, &output, Options{Mode: CoordinateModeCAD})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Complete || stats.Skipped["ATTDEF"] != 0 || stats.Skipped["ATTRIB"] != 1 || stats.Exported["LINE"] != 1 {
		t.Fatalf("ATTDEF 定义与 ATTRIB 实例统计不符: %+v", stats)
	}
	features := decodeFeatures(t, output.Bytes()).Features
	if len(features) != 1 || features[0].Properties.EntityType != "LINE" {
		t.Fatalf("ATTDEF/ATTRIB 不应生成几何 Feature: %+v", features)
	}
}
