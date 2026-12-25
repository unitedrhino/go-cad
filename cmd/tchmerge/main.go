// tchmerge 轻量提取 DWG 中的天正自定义对象（TCH_*）文本，并合并进 caddocling 的 manifest.json。
//
// 背景：go-cad 的解析器把 TCH_* 自定义类归为 UNKNOWN_OBJ（内部对象），不进入模型空间、
// 不参与渲染、也不进入文本清单。本工具直接读这些对象的原始位流（document.InternalObjects()
// 的 ObjGeneric.HeadRawBits），解出其中的文字与插入点，作为补充条目并入 manifest。
//
// 结构参考 ACadSharp 的 issue/1131_tarch-tch-custom-entities 分支，并对新版天正数据做了适配：
//   - 对象 = [内联字段（坐标等）][字符串流][句柄流]
//   - 字符串流：bit-short 长度 + UTF-16LE 字符；长字符串（>255 字符）长度按低字节在前存放
//   - 坐标：内联的 3 个 bit-double（Y, Z, X）；TCH_ELEVATION 为两个紧邻的 raw double（Y, X）
//
// 已实测的类：TCH_TEXT / TCH_MTEXT / TCH_DRAWINGNAME / TCH_SHEET / TCH_ELEVATION / TCH_MULTILEADER。
// 其余 TCH_* 类（天正注册表里的 TCH_DIMENSION2 / TCH_OPENING / TCH_RUPTURE / TCH_DRAWINGINDEX /
// TCH_ARROW / TCH_AXIS_LABEL / TCH_WALL / TCH_COLUMN / TCH_LINESTAIR / TCH_SYMB_SECTION /
// TCH_HANDRAIL / TCH_EQUIPMENT / TCH_BLOCK_INSERT / TCH_RECTSTAIR / TCH_MODI / TCH_RADIUSDIM /
// TCH_RECT 等）按同一套字符串流格式做通用尝试：能解出内容文字的自动收录，几何类或结构不同的
// 跳过并在摘要里计数。
// 说明：数字型属性（字高、比例等）在新版天正对象里经过另一层混淆，目前未解码；height 记 0。
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"

	cad "github.com/unitedrhino/go-cad"
)

type bitReader struct {
	bits string
	pos  int
}

func (r *bitReader) readBits(n int) (uint64, bool) {
	if n < 0 || r.pos+n > len(r.bits) {
		return 0, false
	}
	var v uint64
	for i := 0; i < n; i++ {
		v <<= 1
		if r.bits[r.pos+i] == '1' {
			v |= 1
		}
	}
	r.pos += n
	return v, true
}

// readBitShort 与 ACadSharp TchStreamReader.ReadBitShort 对应；code=0 的 16 位值按低字节在前读取
// （长字符串长度 489 / 1663 实测如此）。
func (r *bitReader) readBitShort() (int, bool) {
	code, ok := r.readBits(2)
	if !ok {
		return 0, false
	}
	switch code {
	case 0:
		lo, ok1 := r.readBits(8)
		hi, ok2 := r.readBits(8)
		if !ok1 || !ok2 {
			return 0, false
		}
		return int(lo | hi<<8), true
	case 1:
		v, ok := r.readBits(8)
		return int(v), ok
	case 2:
		return 0, true
	default:
		return 256, true
	}
}

func (r *bitReader) readU16Chars(n int) ([]uint16, bool) {
	if n < 0 || r.pos+n*16 > len(r.bits) {
		return nil, false
	}
	out := make([]uint16, n)
	for i := 0; i < n; i++ {
		lo, _ := r.readBits(8)
		hi, _ := r.readBits(8)
		out[i] = uint16(lo | hi<<8)
	}
	return out, true
}

func charsToString(v []uint16) string {
	var b strings.Builder
	b.Grow(len(v))
	for _, c := range v {
		b.WriteRune(rune(c))
	}
	return b.String()
}

// readRawDouble 从 pos 起按小端读 8 字节 IEEE754 双精度。
func readRawDouble(bits string, pos int) (float64, bool) {
	if pos < 0 || pos+64 > len(bits) {
		return 0, false
	}
	var buf [8]byte
	for i := 0; i < 8; i++ {
		var b byte
		for j := 0; j < 8; j++ {
			b <<= 1
			if bits[pos+i*8+j] == '1' {
				b |= 1
			}
		}
		buf[i] = b
	}
	v := math.Float64frombits(
		uint64(buf[0]) | uint64(buf[1])<<8 | uint64(buf[2])<<16 | uint64(buf[3])<<24 |
			uint64(buf[4])<<32 | uint64(buf[5])<<40 | uint64(buf[6])<<48 | uint64(buf[7])<<56)
	return v, !math.IsNaN(v) && !math.IsInf(v, 0)
}

// readBitDouble 读 DWG 的 bit-double：00=原始双精度，01=1.0，其余=0.0。
func readBitDouble(bits string, pos int) (float64, int, bool) {
	if pos < 0 || pos+2 > len(bits) {
		return 0, pos, false
	}
	code := int(bits[pos]-'0')<<1 | int(bits[pos+1]-'0')
	switch code {
	case 0:
		v, ok := readRawDouble(bits, pos+2)
		if !ok {
			return 0, pos, false
		}
		return v, pos + 66, true
	case 1:
		return 1.0, pos + 2, true
	default:
		return 0.0, pos + 2, true
	}
}

type streamEntry struct {
	bitPos int
	chars  []uint16
}

// findStreamStart 扫描对象位流前部，寻找字符串流开头（类 GUID，形如 {XXXXXXXX-...}，长度 38）。
func findStreamStart(bits string) int {
	limit := len(bits) - 80
	if limit > 3000 {
		limit = 3000
	}
	for s := 0; s < limit; s++ {
		r := bitReader{bits: bits, pos: s}
		n, ok := r.readBitShort()
		if !ok || n != 38 {
			continue
		}
		chars, ok := r.readU16Chars(38)
		if !ok || chars[0] != '{' || chars[37] != '}' {
			continue
		}
		// 再试读若干条，确认确是字符串流而非巧合
		probe := bitReader{bits: bits, pos: r.pos}
		good := false
		for k := 0; k < 8; k++ {
			m, ok := probe.readBitShort()
			if !ok {
				break
			}
			if m == 0 {
				good = k >= 3
				continue
			}
			if m > 4096 || probe.pos+m*16 > len(bits) {
				break
			}
			if _, ok := probe.readU16Chars(m); !ok {
				break
			}
			good = k >= 2
		}
		if good {
			return s
		}
	}
	return -1
}

// parseStream 从 start 起顺序读字符串流；长度 0 的条目是分隔项，跳过继续。
func parseStream(bits string, start int) []streamEntry {
	r := bitReader{bits: bits, pos: start}
	var out []streamEntry
	empties := 0
	for r.pos+2 <= len(bits) {
		p0 := r.pos
		n, ok := r.readBitShort()
		if !ok {
			break
		}
		if n == 0 {
			empties++
			if empties > 20000 {
				break
			}
			continue
		}
		if n < 0 || n > 4096 {
			break
		}
		chars, ok := r.readU16Chars(n)
		if !ok {
			break
		}
		out = append(out, streamEntry{bitPos: p0, chars: chars})
		if len(out) > 100000 {
			break
		}
	}
	return out
}

func isPlainText(chars []uint16) bool {
	if len(chars) == 0 {
		return false
	}
	for _, c := range chars {
		if c == 9 || c == 10 || c == 13 {
			continue
		}
		if c < 0x20 || c == 0x7F {
			return false
		}
		if c >= 0xD800 && c <= 0xDFFF {
			return false
		}
		r := rune(c)
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cc, r) ||
			unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) {
			return false
		}
	}
	return true
}

// isCipherLike 判断条目是否是数字密文（成对字符编码的十进制数），避免把 "xvxxxvxy" 这类
// 密文当作文本内容。判定：长度 >= 8、偶数、字符集中在不超过 26 宽的窗口内，且存在某个异或值
// 可把字符对还原成纯数字字符串。
func isCipherLike(chars []uint16) bool {
	if len(chars) < 8 || len(chars)%2 != 0 {
		return false
	}
	mn, mx := chars[0], chars[0]
	for _, c := range chars {
		if c < mn {
			mn = c
		}
		if c > mx {
			mx = c
		}
	}
	if mn < 0x20 || mx-mn > 25 {
		return false
	}
	for xor := 0; xor < 256; xor++ {
		ok := true
		hasDigit := false
		for i := 0; i < len(chars) && ok; i += 2 {
			val := (int(chars[i])-int(mn))*26 + (int(chars[i+1]) - int(mn))
			ch := (val ^ xor) & 0xFF
			if ch >= 0x80 {
				ok = false
				break
			}
			c := byte(ch)
			switch {
			case c == '+' || c == '-' || c == '.':
			case c >= '0' && c <= '9':
				hasDigit = true
			default:
				ok = false
			}
		}
		if ok && hasDigit {
			return true
		}
	}
	return false
}

var (
	guidRe    = regexp.MustCompile(`^\{[0-9A-Fa-f-]{36}\}$`)
	dataMapRe = regexp.MustCompile(`^T20d\d+$`)
	numberRe  = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
)

func isNoiseText(s string) bool {
	if s == "" {
		return true
	}
	if guidRe.MatchString(s) || dataMapRe.MatchString(s) || strings.HasPrefix(s, "TDBXDATAMAP") {
		return true
	}
	return false
}

// extractContent 从字符串流里取内容文本：只接受数据表结束标记（TDBXDATAMAP_BLOCK_END_）之后的条目，
// 借此排除数据表前部的属性字符串（如 "标高注释在右侧"）。
func extractContent(entries []streamEntry) []string {
	start := 0
	for i, e := range entries {
		if strings.HasPrefix(charsToString(e.chars), "TDBXDATAMAP_BLOCK_END_") {
			start = i + 1
			break
		}
	}
	var parts []string
	for i := start; i < len(entries); i++ {
		chars := entries[i].chars
		if !isPlainText(chars) || isCipherLike(chars) {
			continue
		}
		t := charsToString(chars)
		if isNoiseText(t) {
			continue
		}
		t = strings.ReplaceAll(t, "\r\n", "\n")
		t = strings.ReplaceAll(t, "\r", "\n")
		if strings.TrimSpace(t) == "" {
			continue
		}
		parts = append(parts, t)
	}
	return parts
}

type point struct {
	X float64
	Y float64
}

// generalPoints 在内联区扫描 (Y, Z, X) 三个 bit-double 组成的插入点。
func generalPoints(bits string, streamStart int) []point {
	var pts []point
	limit := streamStart - 120
	if limit > 2500 {
		limit = 2500
	}
	for p := 0; p < limit; p++ {
		if bits[p] != '0' || bits[p+1] != '0' {
			continue
		}
		y, ok := readRawDouble(bits, p+2)
		if !ok || math.Abs(y) <= 1000 || math.Abs(y) >= 1e8 {
			continue
		}
		z, q1, ok := readBitDouble(bits, p+66)
		if !ok || math.Abs(z) > 1e-6 {
			continue
		}
		x, _, ok := readBitDouble(bits, q1)
		if !ok || math.Abs(x) <= 1000 || math.Abs(x) >= 1e8 {
			continue
		}
		pts = append(pts, point{X: x, Y: y})
	}
	return pts
}

// elevationPoints 标高对象内联区存的是两个相邻 raw double（Y 在前、X 在后）。
func elevationPoints(bits string, streamStart int) []point {
	limit := streamStart - 126
	if limit > 2500 {
		limit = 2500
	}
	plausible := func(v float64) bool {
		if v == 0 {
			return true
		}
		a := math.Abs(v)
		return a >= 1000 && a < 1e8
	}
	for p := 0; p < limit; p++ {
		y, ok1 := readRawDouble(bits, p)
		x, ok2 := readRawDouble(bits, p+64)
		if !ok1 || !ok2 || !plausible(y) || !plausible(x) {
			continue
		}
		if y == 0 && x == 0 {
			continue
		}
		// 取偏移最小的合法候选：后续偏移会错位重复命中同一对双精度数
		return []point{{X: x, Y: y}}
	}
	return nil
}

type tchObject struct {
	Handle string
	Class  string
	Parts  []string
	Text   string
	Points []point
	X, Y   float64
	HasPos bool
}

func (o *tchObject) finalize() {
	o.Text = strings.Join(o.Parts, "\n")
	if len(o.Points) > 0 {
		// 取最靠近字符串流的一个候选（最后一个字段）作为主位置
		last := o.Points[len(o.Points)-1]
		o.X, o.Y = last.X, last.Y
		o.HasPos = true
	}
}

func extractDWG(data []byte) ([]tchObject, map[string]int, error) {
	doc, err := cad.Parse(data)
	if err != nil {
		return nil, nil, err
	}
	objs := doc.InternalObjects()
	var handles []uint64
	for h, g := range objs {
		if g == nil || !g.Unknown {
			continue
		}
		if strings.HasPrefix(g.OrigClass, "TCH_") && g.OrigClass != "TCH_DBCONFIG" {
			handles = append(handles, h)
		}
	}
	sort.Slice(handles, func(i, j int) bool { return handles[i] < handles[j] })

	skipped := map[string]int{}
	var out []tchObject
	for _, h := range handles {
		g := objs[h]
		cls := g.OrigClass
		bits := g.HeadRawBits
		obj := tchObject{Handle: fmt.Sprintf("%x", h), Class: cls}
		streamStart := findStreamStart(bits)
		if streamStart < 0 {
			skipped[cls]++
			continue
		}
		entries := parseStream(bits, streamStart)
		parts := extractContent(entries)
		if cls == "TCH_ELEVATION" {
			var nums []string
			for _, s := range parts {
				if numberRe.MatchString(strings.TrimSpace(s)) {
					nums = append(nums, strings.TrimSpace(s))
				}
			}
			if len(nums) > 0 {
				parts = nums
			}
		}
		if len(parts) == 0 {
			// 纯几何类（墙、柱、楼梯、箭头等）或无文本对象
			skipped[cls]++
			continue
		}
		obj.Parts = parts
		var pts []point
		if cls == "TCH_ELEVATION" {
			pts = elevationPoints(bits, streamStart)
		} else {
			pts = generalPoints(bits, streamStart)
		}
		obj.Points = pts
		obj.finalize()
		out = append(out, obj)
	}
	return out, skipped, nil
}

// ---- manifest 合并 ----

type manifestText struct {
	Text          string   `json:"text"`
	X             float64  `json:"x"`
	Y             float64  `json:"y"`
	Height        float64  `json:"height"`
	Rotation      float64  `json:"rotation"`
	Layer         string   `json:"layer"`
	Sheet         int      `json:"sheet"`
	Source        string   `json:"source"`
	TchClass      string   `json:"tch_class"`
	TchHandle     string   `json:"tch_handle"`
	TchParts      []string `json:"tch_parts,omitempty"`
	TchNoPosition bool     `json:"tch_no_position,omitempty"`
}

type manifestDoc struct {
	SchemaVersion json.RawMessage   `json:"schema_version,omitempty"`
	Generator     json.RawMessage   `json:"generator,omitempty"`
	Source        json.RawMessage   `json:"source,omitempty"`
	DwgVersion    json.RawMessage   `json:"dwg_version,omitempty"`
	Sheets        json.RawMessage   `json:"sheets,omitempty"`
	FullImage     json.RawMessage   `json:"full_image,omitempty"`
	Texts         []json.RawMessage `json:"texts"`
}

func marshalNoEscape(v any, indent bool) ([]byte, error) {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimRight(sb.String(), "\n")), nil
}

func mergeManifest(path string, objs []tchObject) (added int, replaced int, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	var doc manifestDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, 0, fmt.Errorf("解析 manifest %s: %w", path, err)
	}
	kept := make([]json.RawMessage, 0, len(doc.Texts)+len(objs))
	for _, t := range doc.Texts {
		var meta struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(t, &meta) == nil && meta.Source == "tianzheng" {
			replaced++
			continue
		}
		kept = append(kept, t)
	}
	for _, o := range objs {
		if o.Text == "" {
			continue
		}
		entry := manifestText{
			Text:          o.Text,
			X:             o.X,
			Y:             o.Y,
			Height:        0,
			Rotation:      0,
			Layer:         "",
			Sheet:         0,
			Source:        "tianzheng",
			TchClass:      o.Class,
			TchHandle:     o.Handle,
			TchNoPosition: !o.HasPos,
		}
		if len(o.Parts) > 1 || (len(o.Parts) == 1 && o.Parts[0] != o.Text) {
			entry.TchParts = o.Parts
		}
		b, err := marshalNoEscape(entry, false)
		if err != nil {
			return 0, replaced, err
		}
		kept = append(kept, json.RawMessage(b))
		added++
	}
	doc.Texts = kept
	out, err := marshalNoEscape(doc, true)
	if err != nil {
		return 0, replaced, err
	}
	out = append(out, '\n')
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return 0, replaced, err
	}
	return added, replaced, nil
}

func describe(objs []tchObject, skipped map[string]int) []string {
	var lines []string
	counts := map[string]int{}
	for _, o := range objs {
		counts[o.Class]++
	}
	classes := make([]string, 0, len(counts))
	for k := range counts {
		classes = append(classes, k)
	}
	sort.Strings(classes)
	var parts []string
	for _, c := range classes {
		parts = append(parts, fmt.Sprintf("%s %d", c, counts[c]))
	}
	lines = append(lines, fmt.Sprintf("天正对象 %d 个：%s", len(objs), strings.Join(parts, "、")))
	for _, o := range objs {
		preview := strings.ReplaceAll(o.Text, "\n", " / ")
		if r := []rune(preview); len(r) > 48 {
			preview = string(r[:48]) + "…"
		}
		pos := "-"
		if o.HasPos {
			pos = fmt.Sprintf("(%.3f, %.3f)", o.X, o.Y)
		}
		lines = append(lines, fmt.Sprintf("  %-16s 0x%-6s %s %s", o.Class, o.Handle, pos, preview))
	}
	if len(skipped) > 0 {
		var ks []string
		for k := range skipped {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			lines = append(lines, fmt.Sprintf("  跳过无文本/未识别 %s ×%d", k, skipped[k]))
		}
	}
	return lines
}

func main() {
	input := flag.String("input", "", "输入 DWG 文件")
	manifest := flag.String("manifest", "", "要合并的 caddocling manifest.json（原地更新，可重复执行）")
	output := flag.String("output", "", "可选：把提取结果另存为 JSON 文件")
	flag.Parse()

	if *input == "" {
		fmt.Fprintln(os.Stderr, "用法: tchmerge -input <drawing.dwg> [-manifest <manifest.json>] [-output <tch.json>]")
		os.Exit(1)
	}
	data, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tchmerge:", err)
		os.Exit(1)
	}
	objs, skipped, err := extractDWG(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tchmerge:", err)
		os.Exit(1)
	}
	out := bufio.NewWriter(os.Stdout)
	fmt.Fprintf(out, "输入: %s\n", *input)
	var lines []string
	lines = describe(objs, skipped)
	for _, l := range lines {
		fmt.Fprintln(out, l)
	}
	if *output != "" {
		type jsonObj struct {
			Handle string       `json:"tch_handle"`
			Class  string       `json:"tch_class"`
			Text   string       `json:"text"`
			Parts  []string     `json:"parts,omitempty"`
			X      *float64     `json:"x,omitempty"`
			Y      *float64     `json:"y,omitempty"`
			Points [][2]float64 `json:"points,omitempty"`
		}
		var arr []jsonObj
		for _, o := range objs {
			jo := jsonObj{Handle: o.Handle, Class: o.Class, Text: o.Text, Parts: o.Parts}
			if o.HasPos {
				x, y := o.X, o.Y
				jo.X, jo.Y = &x, &y
			}
			for _, p := range o.Points {
				jo.Points = append(jo.Points, [2]float64{p.X, p.Y})
			}
			arr = append(arr, jo)
		}
		b, err := marshalNoEscape(arr, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tchmerge:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*output, append(b, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "tchmerge:", err)
			os.Exit(1)
		}
		fmt.Fprintf(out, "天正对象 JSON -> %s\n", *output)
	}

	if *manifest != "" {
		added, replaced, err := mergeManifest(*manifest, objs)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tchmerge:", err)
			os.Exit(1)
		}
		fmt.Fprintf(out, "manifest 合并: 追加 %d 条天正文本（替换旧天正条目 %d 条）-> %s\n", added, replaced, *manifest)
	}
	out.Flush()
}
