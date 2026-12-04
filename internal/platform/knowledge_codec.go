package platform

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

var knowledgeCSVFields = []string{"id", "project_id", "task_id", "category", "topic", "title", "content", "created_at", "baiz_csv_encoding"}

func csvSafe(value string) string {
	// CSV readers normalize embedded CRLF; encode CR and backslashes reversibly.
	value = strings.NewReplacer("\\", "\\\\", "\r", "\\r").Replace(value)
	trimmed := strings.TrimLeftFunc(value, unicode.IsSpace)
	if strings.HasPrefix(value, "'") || strings.ContainsAny(value[:min(1, len(value))], "\t\r\n") || (trimmed != "" && strings.ContainsAny(trimmed[:1], "=+-@")) {
		return "'" + value
	}
	return value
}
func exportKnowledge(items []Knowledge, format string) ([]byte, string, error) {
	if format != "json" && format != "csv" && format != "zip" {
		return nil, "", bad("导出格式必须为 csv、json 或 zip")
	}
	var raw []byte
	var e error
	if format == "csv" {
		var buf bytes.Buffer
		buf.WriteString("\xef\xbb\xbf")
		writer := csv.NewWriter(&buf)

		writer.Write(knowledgeCSVFields)
		for _, k := range items {
			row := []string{k.ID, k.ProjectID, k.TaskID, k.Category, k.Topic, k.Title, k.Content, k.CreatedAt}
			for i := range row {
				row[i] = csvSafe(row[i])
			}
			writer.Write(append(row, "apostrophe-backslash-v1"))
		}
		writer.Flush()
		e = writer.Error()
		raw = buf.Bytes()
	} else {
		raw, e = json.MarshalIndent(knowledgeBundle{Format: "baiz-knowledge", Version: 1, Items: items}, "", "  ")
	}
	if e != nil {
		return nil, "", e
	}
	if len(raw) > knowledgeBytesLimit {
		return nil, "", bad("导出内容超过 32 MiB，请分批选择")
	}
	switch format {
	case "csv":
		return raw, "text/csv; charset=utf-8", nil
	case "json":
		return raw, "application/json; charset=utf-8", nil
	default:
		var buf bytes.Buffer
		writer := zip.NewWriter(&buf)
		file, e := writer.Create("knowledge.json")
		if e != nil {
			return nil, "", e
		}
		if _, e = file.Write(raw); e != nil {
			return nil, "", e
		}
		if e = writer.Close(); e != nil {
			return nil, "", e
		}
		return buf.Bytes(), "application/zip", nil
	}
}
func parseKnowledgeJSON(raw []byte) ([]Knowledge, error) {
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if !utf8.Valid(raw) {
		return nil, bad("JSON 必须使用 UTF-8 编码")
	}
	var items []Knowledge
	if len(raw) > 0 && raw[0] == '[' {
		if e := json.Unmarshal(raw, &items); e != nil {
			return nil, bad("JSON 条目数组格式无效")
		}
	} else {
		var envelope struct {
			Format    string      `json:"format"`
			Version   int         `json:"version"`
			Items     []Knowledge `json:"items"`
			Knowledge []Knowledge `json:"knowledge"`
			Title     string      `json:"title"`
		}
		if e := json.Unmarshal(raw, &envelope); e != nil {
			return nil, bad("JSON 格式无效")
		}
		if envelope.Format != "" && envelope.Format != "baiz-knowledge" {
			return nil, bad("不支持此知识 JSON 格式")
		}
		if envelope.Version != 0 && envelope.Version != 1 {
			return nil, bad("不支持此知识 JSON 版本")
		}
		switch {
		case envelope.Items != nil:
			items = envelope.Items
		case envelope.Knowledge != nil:
			items = envelope.Knowledge
		case envelope.Title != "":
			var k Knowledge
			if e := json.Unmarshal(raw, &k); e != nil {
				return nil, bad("JSON 知识字段格式无效")
			}
			items = []Knowledge{k}
		default:
			return nil, bad("JSON 需包含 items 数组或知识标题与内容")
		}
	}
	if len(items) > knowledgeBatchLimit {
		return nil, bad("每批最多导入 1000 条知识")
	}
	return items, nil
}
func parseKnowledgeCSV(raw []byte) ([]Knowledge, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(raw) {
		return nil, bad("CSV 必须使用 UTF-8 编码")
	}
	reader := csv.NewReader(bytes.NewReader(raw))
	headers, e := reader.Read()
	if e != nil {
		return nil, bad("CSV 缺少有效表头")
	}
	aliases := map[string]string{"标题": "title", "内容": "content", "正文": "content", "分类": "category", "主题": "topic", "创建时间": "created_at", "来源项目": "project_id", "来源任务": "task_id"}
	columns := map[string]int{}
	for i, name := range headers {
		name = strings.ToLower(strings.TrimSpace(name))
		if v, ok := aliases[name]; ok {
			name = v
		}
		if _, ok := columns[name]; ok {
			return nil, bad("CSV 存在重复列名")
		}
		columns[name] = i
	}
	if _, ok := columns["title"]; !ok {
		return nil, bad("CSV 缺少 title（标题）列")
	}
	if _, ok := columns["content"]; !ok {
		return nil, bad("CSV 缺少 content（内容）列")
	}
	items := []Knowledge{}
	for line := 2; ; line++ {
		row, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, bad(fmt.Sprintf("CSV 第 %d 条记录格式无效", line))
		}
		get := func(name string) string {
			if i, ok := columns[name]; ok && i < len(row) {
				return row[i]
			}
			return ""
		}
		decode := func(name string) string {
			value := get(name)
			if get("baiz_csv_encoding") == "apostrophe-backslash-v1" {
				value = strings.NewReplacer("\\\\", "\\", "\\r", "\r").Replace(strings.TrimPrefix(value, "'"))
			} else if get("baiz_csv_encoding") == "apostrophe-v1" {
				value = strings.TrimPrefix(value, "'")
			}
			return value
		}
		k := Knowledge{ID: decode("id"), ProjectID: decode("project_id"), TaskID: decode("task_id"), Category: decode("category"), Topic: decode("topic"), Title: decode("title"), Content: decode("content"), CreatedAt: decode("created_at")}
		items = append(items, k)
		if len(items) > knowledgeBatchLimit {
			return nil, bad("每批最多导入 1000 条知识")
		}
	}
	return items, nil
}
func parseKnowledgeFile(name string, raw []byte, budget *int) ([]Knowledge, error) {
	extension := strings.ToLower(path.Ext(name))
	if extension == ".zip" {
		reader, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if e != nil {
			return nil, bad("ZIP 文件无效")
		}
		if len(reader.File) > knowledgeBatchLimit {
			return nil, bad("ZIP 文件数量超过 1000")
		}
		items := []Knowledge{}
		for _, file := range reader.File {
			if file.FileInfo().IsDir() {
				continue
			}
			if path.IsAbs(file.Name) || strings.Contains(file.Name, "\\") || path.Clean(file.Name) != file.Name || strings.HasPrefix(file.Name, "../") || file.Mode()&os.ModeSymlink != 0 {
				return nil, bad("ZIP 含无效路径或符号链接")
			}
			ext := strings.ToLower(path.Ext(file.Name))
			if ext != ".json" && ext != ".csv" {
				return nil, bad("ZIP 内只支持 JSON 和 CSV 文件")
			}
			if file.UncompressedSize64 > uint64(max(0, *budget)) {
				return nil, bad("ZIP 解压内容超过 32 MiB")
			}
			f, e := file.Open()
			if e != nil {
				return nil, bad("ZIP 条目无法读取")
			}
			data, e := io.ReadAll(io.LimitReader(f, int64(*budget)+1))
			f.Close()
			if e != nil || len(data) > *budget {
				return nil, bad("ZIP 条目损坏或超过解压限制")
			}
			rows, e := parseKnowledgeFile(file.Name, data, budget)
			if e != nil {
				return nil, e
			}
			items = append(items, rows...)
			if len(items) > knowledgeBatchLimit {
				return nil, bad("每批最多导入 1000 条知识")
			}
		}
		return items, nil
	}
	*budget -= len(raw)
	if *budget < 0 {
		return nil, bad("导入总内容超过 32 MiB")
	}
	switch extension {
	case ".json":
		return parseKnowledgeJSON(raw)
	case ".csv":
		return parseKnowledgeCSV(raw)
	default:
		return nil, bad("仅支持 .csv、.json、.zip 文件")
	}
}
