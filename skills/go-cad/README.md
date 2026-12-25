# go-cad Windows 免安装技能包

原仓库 [jiange1236/go-cad](https://github.com/jiange1236/go-cad)（上游 [unitedrhino/go-cad](https://github.com/unitedrhino/go-cad)）的现成可执行文件 + Agent Skill 说明。仓库原有源码文件零改动；只新增 `cmd/tchmerge/`（天正对象文本提取工具源码）和本 `skills/` 目录。

## 内容

```
go-cad/
├─ SKILL.md                      Agent 读取的使用说明（Agent Skills 标准格式）
├─ README.md                     本文件
└─ bin/windows-amd64/
   ├─ dwg2png.exe                DWG/DXF → PNG / SVG / PDF，-sheets 智能拆图
   ├─ caddocling.exe             输出 manifest.json（图框 + 文字 + 图片清单）
   ├─ dwg2geojson.exe            导出 GeoJSON
   └─ tchmerge.exe               提取天正自定义对象（TCH_*）的文字和插入点，
                                 合并进 caddocling 的 manifest.json
                                 （已实测 6 类；其余 TCH_* 通用尝试）
```

## 给 Agent 使用

把整个 `go-cad` 文件夹复制到对应 Agent 的 skills 目录，重新开会话即可：

- WorkBuddy：`C:\Users\<用户名>\.workbuddy\skills\go-cad\`
- Claude Code：`C:\Users\<用户名>\.claude\skills\go-cad\`
- 其他支持 Agent Skills 的工具：`C:\Users\<用户名>\.agents\skills\go-cad\`

之后直接对 Agent 说「用 go-cad 把这张图纸转成 PDF」或「提取这张 DWG 里的所有文字」即可，Agent 会按 SKILL.md 调用对应的 exe。

## 直接命令行使用

```bat
bin\windows-amd64\dwg2png.exe 图纸.dwg -o out.png
bin\windows-amd64\dwg2png.exe 图纸.dwg -o out.svg
bin\windows-amd64\dwg2png.exe 图纸.dwg -o out.pdf
bin\windows-amd64\dwg2png.exe 图纸.dwg -sheets -o sheets.pdf
bin\windows-amd64\caddocling.exe 图纸.dwg -o 输出目录
bin\windows-amd64\tchmerge.exe -input 图纸.dwg -manifest 输出目录\manifest.json
bin\windows-amd64\tchmerge.exe -input 图纸.dwg -output tch.json
bin\windows-amd64\dwg2geojson.exe -input 图纸.dwg -output out.geojson -cad-local
```

天正图纸推荐顺序：先 `caddocling` 生成 manifest 和图，再 `tchmerge -manifest` 把天正自定义对象里的文字补进 manifest（可重复执行，不会重复追加）。

详细参数与限制见 `SKILL.md`。

## 构建信息

- 源码：原仓库主分支 `37ad047`（`feat(geojson): 新增 GeoJSON 导出与 dwg2geojson CLI`），另新增 `cmd/tchmerge/main.go`
- 工具链：Go 1.25.4，`GOOS=windows GOARCH=amd64`
- 参数：`go build -trimpath -ldflags="-s -w" -o ... ./cmd/<name>`
- 平台限制：仅 Windows x64；其他平台在源码仓库用 Go 1.25 执行 `go build ./cmd/...` 自行编译
- 天正提取参考：ACadSharp 分支 `issue/1131_tarch-tch-custom-entities` 的 TchText/TchObjectReader/TgDataEncrypt 结构；新版天正数据适配了长字符串长度编码（低字节在前）与坐标位流布局
- 许可：Apache-2.0，同原仓库
