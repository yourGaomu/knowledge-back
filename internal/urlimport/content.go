package urlimport

import (
	"archive/zip"
	"bytes"
	"io"
	"mime"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

func fileInfo(disposition, contentType, urlPath string) (string, string) {
	// 1. 用响应 MIME 和受支持的原件扩展名识别格式。文件名只用于显示和选择解析器。
	_, params, _ := mime.ParseMediaType(disposition)
	name := path.Base(strings.ReplaceAll(params["filename"], "\\", "/"))
	if !ingest.SupportedFilename(name) {
		name = path.Base(urlPath)
	}
	ext := ""
	if ingest.SupportedFilename(name) {
		ext = strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	}
	switch contentType {
	case "application/pdf":
		ext = "pdf"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		ext = "docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		ext = "xlsx"
	case "text/markdown", "text/x-markdown":
		ext = "md"
	case "text/plain":
		if ext == "" {
			ext = "txt"
		}
	case "", "application/octet-stream", "application/download", "application/force-download", "text/html", "application/xhtml+xml":
		// 缺少明确类型时仅使用受支持的文件名。HTML 由独立分支处理。
	default:
		return "", ""
	}
	if ext == "" {
		return "", ""
	}
	if !ingest.SupportedFilename(name) || !strings.EqualFold(path.Ext(name), "."+ext) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		name = "document." + ext
	}
	return name, ext
}

func fileContent(body []byte, filename, ext, encoding string) (governance.URLFetchedContent, error) {
	var empty governance.URLFetchedContent
	// 1. 在写入对象存储前核验 PDF/Office 签名和基本结构。Office 内容留给既有解析器受限解包。
	switch ext {
	case "pdf":
		if !bytes.HasPrefix(body, []byte("%PDF-")) {
			return empty, governance.ErrFileFormat
		}
	case "docx":
		if !officePackage(body, "word/document.xml") {
			return empty, governance.ErrFileFormat
		}
	case "xlsx":
		if !officePackage(body, "xl/workbook.xml") {
			return empty, governance.ErrFileFormat
		}
	case "txt", "md":
		if !utf8.Valid(body) || (encoding != "" && !strings.EqualFold(encoding, "utf-8") && !strings.EqualFold(encoding, "us-ascii")) {
			decoder, _ := charset.Lookup(encoding)
			if decoder == nil {
				return empty, governance.ErrFileFormat
			}
			converted, err := io.ReadAll(io.LimitReader(decoder.NewDecoder().Reader(bytes.NewReader(body)), ingest.MaxFileBytes+1))
			if err != nil {
				return empty, governance.ErrFileFormat
			}
			if len(converted) > ingest.MaxFileBytes {
				return empty, governance.ErrFileSize
			}
			body = converted
		}
		if bytes.IndexByte(body, 0) >= 0 || !utf8.Valid(body) {
			return empty, governance.ErrFileFormat
		}
		if len(bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf}))) == 0 {
			return empty, governance.ErrURLEmpty
		}
	default:
		return empty, governance.ErrFileFormat
	}
	return governance.URLFetchedContent{Filename: filename, Data: body}, nil
}

func officePackage(body []byte, required string) bool {
	if !bytes.HasPrefix(body, []byte{'P', 'K', 3, 4}) {
		return false
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return false
	}
	var types, document bool
	for _, entry := range zr.File {
		types = types || entry.Name == "[Content_Types].xml"
		document = document || entry.Name == required
	}
	return types && document
}

func htmlContent(body []byte, contentType, host string) (governance.URLFetchedContent, error) {
	var empty governance.URLFetchedContent
	// 1. 解码静态 HTML。提取正文时不执行脚本，也不请求页面的任何子资源。
	decoded, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return empty, governance.ErrFileFormat
	}
	root, err := html.Parse(decoded)
	if err != nil {
		return empty, governance.ErrFileFormat
	}
	bodyNode := firstElement(root, atom.Body)
	if bodyNode == nil {
		return empty, governance.ErrURLEmpty
	}
	// 2. 优先取 main、article 的正文，保留段落和标题，过滤脚本、表单和导航等元素。
	var markdown string
	for _, tag := range []atom.Atom{atom.Main, atom.Article, atom.Body} {
		var text strings.Builder
		if node := firstElement(bodyNode, tag); node != nil {
			appendVisible(&text, node)
			markdown = normalizeMarkdown(text.String())
			if markdown != "" {
				break
			}
		}
	}
	if markdown == "" {
		return empty, governance.ErrURLEmpty
	}
	if len(markdown) > ingest.MaxFileBytes {
		return empty, governance.ErrFileSize
	}
	var title string
	for _, tag := range []atom.Atom{atom.Title, atom.H1} {
		if node := firstElement(root, tag); node != nil {
			var text strings.Builder
			appendVisible(&text, node)
			title = strings.Join(strings.FieldsFunc(text.String(), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
			if tag == atom.H1 {
				title = strings.TrimPrefix(title, "# ")
			}
			if title != "" {
				break
			}
		}
	}
	if title == "" {
		title = host
	}
	if runes := []rune(title); len(runes) > 200 {
		title = string(runes[:200])
	}
	return governance.URLFetchedContent{Filename: "webpage.md", Title: title, Data: []byte(markdown + "\n")}, nil
}

func firstElement(node *html.Node, tag atom.Atom) *html.Node {
	if hidden(node) {
		return nil
	}
	if node.Type == html.ElementNode && node.DataAtom == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := firstElement(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func hidden(node *html.Node) bool {
	switch node.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Iframe, atom.Nav, atom.Footer, atom.Aside, atom.Form:
		return true
	}
	for _, attr := range node.Attr {
		if attr.Key == "hidden" || (attr.Key == "aria-hidden" && attr.Val == "true") {
			return true
		}
	}
	return false
}

func appendVisible(out *strings.Builder, node *html.Node) {
	if hidden(node) {
		return
	}
	if node.Type == html.TextNode {
		for _, r := range node.Data {
			switch {
			case unicode.IsSpace(r):
				out.WriteByte(' ')
			case !unicode.IsControl(r):
				out.WriteRune(r)
			}
		}
		return
	}
	if node.Type != html.ElementNode {
		return
	}
	heading := -1
	switch node.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		heading = int(node.Data[1] - '0')
	}
	block := heading > 0
	switch node.DataAtom {
	case atom.P, atom.Div, atom.Section, atom.Blockquote, atom.Li, atom.Tr, atom.Pre, atom.Br:
		block = true
	}
	if block {
		out.WriteByte('\n')
	}
	if heading > 0 {
		out.WriteString(strings.Repeat("#", heading) + " ")
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		appendVisible(out, child)
	}
	if node.DataAtom == atom.Td || node.DataAtom == atom.Th {
		out.WriteString(" | ")
	}
	if block {
		out.WriteByte('\n')
	}
}

func normalizeMarkdown(text string) string {
	var out strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || strings.Trim(line, "#|") == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(line)
	}
	return out.String()
}
