---
name: go-cad
description: 免安装 Go 的 DWG/DXF 图纸处理工具（内置 Windows x64 可执行文件）。用于把 DWG/DXF 图纸渲染为 PNG/SVG/PDF、按图框智能拆图、提取图纸文字与图框清单（manifest）、导出 GeoJSON，以及提取天正自定义对象（TCH_TEXT / TCH_MTEXT / TCH_SHEET / TCH_ELEVATION / TCH_MULTILEADER）里的文字并合并进 manifest。当用户需要查看/转换/渲染 CAD 图纸、从 DWG 提取文字或图名、拆图出图、图纸转地理数据时使用。
---

# go-cad（Windows 免安装版）

本目录自带四个独立的可执行文件。不需要安装 Go，不依赖任何第三方程序。所有程序都是纯 Go 编译的单文件 exe，拷到任意 Windows x64 机器上就能跑。文本提取和 GeoJSON 不依赖字体；PNG/SVG/PDF 的中文渲染依赖可用 CJK 字体（当前 CLI 在 Windows 上不自动探测中文字体，渲染图里的中文可能缺失，提取文字请以 manifest 为准）。

## 可执行文件

路径相对本 SKILL.md 所在目录，即 `<skill目录>\bin\windows-amd64\<程序>.exe`：

| 程序 | 用途 |
|---|---|
| `dwg2png.exe` | 图纸转 PNG / SVG / 矢量 PDF；`-sheets` 按图框智能拆图 |
| `caddocling.exe` | 输出结构化 manifest.json（图框 + 全部文字 + 图片清单）+ 每图框一张图 |
| `dwg2geojson.exe` | 导出二维几何为 GeoJSON（点 / 线） |
| `tchmerge.exe` | 提取天正自定义对象（TCH_*）里的文字和插入点，合并进 caddocling 的 manifest.json |

支持的输入：DWG R9～R2018、DXF ASCII（`.dxf`）和二进制（`.dxfb`）。

## 怎么选程序

| 需求 | 用什么 |
|---|---|
| 看一眼图纸 / 给用户出预览图 | `dwg2png.exe 输入.dwg -o out.png`（宽图或含多张图框时加 `-sheets`） |
| 打印 / 交付 | `dwg2png.exe 输入.dwg -o out.pdf`，多图框用 `-sheets -o out.pdf`（单个多页 PDF，书签是图名） |
| 喂给大模型 / 知识库 / 要全部文字（普通图元） | `caddocling.exe 输入.dwg -o 输出目录`（manifest.json 里有 `texts` 全量文字） |
| 图纸来自天正（含天正文字、表格、标高、引出标注） | 先 `caddocling.exe`，再 `tchmerge.exe -input 输入.dwg -manifest 输出目录\manifest.json` |
| 要矢量图元或 GIS 数据 | `dwg2geojson.exe -input 输入.dwg -output out.geojson -cad-local` |

## dwg2png

```
dwg2png.exe <输入.dwg|.dxf|.dxfb> [-o 输出路径] [-width 像素] [-sheets]
```

- 输出格式由 `-o` 扩展名决定：`.svg` 矢量、`.pdf` 矢量、其余走 PNG。缺省输出是输入同名 `.png`。
- `-width` 缺省 0 表示自动：整图 2048；`-sheets` 单图幅 4096。
- `-sheets` + PNG/SVG：每个图框输出一个文件，命名 `<输入名>-<序号>-<图名>.png`。
- `-sheets` + PDF：输出单个多页 PDF，首页整图全览，之后每图框一页，书签树就是图名列表。
- 选项和输入文件的先后顺序无所谓，`dwg2png.exe 输入.dwg -o out.png` 这种写法可用。
- 成功时 stdout 打印 `输入 -> 输出（N 字节）`。

## caddocling

```
caddocling.exe <输入.dwg|.dxf|.dxfb> [-o 输出目录] [-width 像素] [-no-full-image] [-format png|svg]
```

- `-o` 缺省为输入同目录下的 `<源文件名>_caddocling/`。
- 产物：`manifest.json`、每图框一张图、一张整图预览（`-no-full-image` 可跳过，无图框图纸仍会强制出图）。
- 最后一行 stdout 是 manifest.json 的绝对路径。读取这个文件获取结构化结果。
- manifest 主要字段：`dwg_version`、`sheets[]`（`index`、`name`、`image`、`width`、`text_count` 等）、`full_image`、`texts[]`（`text`、`x`、`y`、`height`、`rotation`、`layer`、`sheet`；`sheet=0` 表示不属于任何图框）。

## tchmerge（天正自定义对象文本提取）

```
tchmerge.exe -input 输入.dwg [-manifest manifest.json] [-output tch.json]
```

- 轻量方案：go-cad 不解析天正自定义类（`TCH_*`），这些对象在解析结果里是 `UNKNOWN_OBJ`，不会进入 manifest 或渲染。tchmerge 直接读这些对象的原始位流，把能还原的文字与插入点补进 manifest。
- 已实测类：`TCH_TEXT`（天正单行文字）、`TCH_MTEXT`（天正多行文字）、`TCH_DRAWINGNAME`（图名标注）、`TCH_SHEET`（天正表格）、`TCH_ELEVATION`（标高）、`TCH_MULTILEADER`（引出标注）。
- 其它 `TCH_*` 类通用尝试：天正注册表里的 `TCH_DIMENSION2`、`TCH_OPENING`、`TCH_RUPTURE`、`TCH_DRAWINGINDEX`、`TCH_ARROW`、`TCH_AXIS_LABEL`、`TCH_WALL`、`TCH_COLUMN`、`TCH_LINESTAIR`、`TCH_SYMB_SECTION`、`TCH_HANDRAIL`、`TCH_EQUIPMENT`、`TCH_BLOCK_INSERT`、`TCH_RECTSTAIR`、`TCH_MODI`、`TCH_RADIUSDIM`、`TCH_RECT` 等按同一套字符串流格式尝试提取：解出文字就收录，纯几何类或结构不同的对象在 stdout 里以「跳过无文本/未识别 <类名> ×N」提示。`TCH_DBCONFIG` 忽略。
- `-manifest`：读取 caddocling 产出的 manifest.json，把天正条目追加到 `texts` 末尾并原地写回。可重复执行：每次先剔除旧的 `source="tianzheng"` 条目再追加，不会产生重复。
- `-output`：可选，把提取结果另存为独立 JSON（每项含 `tch_handle`、`tch_class`、`text`、`parts`、`x`/`y`、`points`）。
- 不加 `-manifest`/`-output` 时只在 stdout 打印摘要。
- 追加的 manifest 条目格式：原有字段 `text`、`x`、`y`、`height`（固定 0）、`rotation`（0）、`layer`（空串）、`sheet`（0），另加 `source: "tianzheng"`、`tch_class`、`tch_handle`（十六进制）、多段文本时带 `tch_parts` 数组。
- 提取口径：
  - `TCH_TEXT` / `TCH_MTEXT` / `TCH_DRAWINGNAME`：正文全文，保留原始换行（`\r\n` 统一成 `\n`）。
  - `TCH_SHEET`：表头与各单元格文字，按出现顺序每项一行合并进 `text`；不含表格线。
  - `TCH_MULTILEADER`：上行 / 下行文字按顺序换行合入 `text`。
  - `TCH_ELEVATION`：数值原样字符串（如 `307.55870`，图纸显示按精度取整的 `307.559`），x/y 为标高符号位置。
  - 位置取对象内联字段的插入点，`points` 保留多控制点（引出标注一般 2 个）。
- 限制：轻量版只提取文字和插入点，不解码字高、字宽、旋转角、图层、颜色，也不绘制天正表格线、标高三形、引线等几何；数字型属性在新版天正里经过另一层混淆，暂未解码。找不到插入点的条目 x/y 写 0 并带 `tch_no_position: true`。除已实测 6 类外，其它 TCH_* 的字段顺序/文本规则尚未用真实样本核对，若出现把属性串当正文或位置不准，请提供样例图纸再调。

## dwg2geojson

```
dwg2geojson.exe -input 输入.dwg -output out.geojson (-cad-local | -wgs84) [-curve-tolerance 0.1] [-max-vertices 50000] [-max-total-vertices 1000000]
```

- 不接受位置参数，必须用 `-input` 和 `-output`，且两者不能指向同一文件。
- `-cad-local` 与 `-wgs84` 必须且只能选一个。`-wgs84` 只做经纬度范围校验，不做坐标投影；输入坐标本身不是 WGS 84 时用 `-cad-local`。
- 导出 POINT、LINE、LWPOLYLINE、二维 POLYLINE、CIRCLE、ARC、ELLIPSE 和三次以内的夹持 SPLINE（可递归展开普通 INSERT）。文字、填充、三维实体等不导出，跳过原因写入 stderr 诊断。
- 退出码 0 表示完整导出；退出码非 0 表示已写出可用的部分结果但存在跳过项，需要看 stderr 的原因汇总。

## 注意事项

- 只附带 Windows x64 可执行文件。macOS/Linux 请在源码仓库里用 Go 1.25 执行 `go build ./cmd/...`。
- PDF 里的文字已转成矢量轮廓，不能选中复制。需要可复制文字时用 SVG 输出，或者读 caddocling manifest 的 `texts`。
- 3DSOLID、REGION 等 ACIS 实体不解码；pre-R13 图纸只能读不能写。
- 大图纸耗时以秒到几十秒计（4MB 图纸 PNG@2048 约 4 秒）。执行命令时给足超时，建议 120 秒以上。
- stderr 里的「文字清晰达标率低于 60%」之类是渲染质量警告，程序仍然成功，产物可用。
- 失败时看 stderr 的中文报错，退出码非 0。
- 批量处理多张图纸就循环调用。程序不读取配置文件，不写注册表，不联网。
