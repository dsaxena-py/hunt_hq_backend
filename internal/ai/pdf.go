package ai

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/ledongthuc/pdf"
)

// maxPDFText caps the text taken from a PDF (a resume is a few pages).
const maxPDFText = 200_000

// PDFText is the text of a PDF, page by page. DeepSeek's chat API takes
// text, not PDF files, so resumes are read here.
func PDFText(data []byte) (text string, err error) {
	// The PDF reader panics on some malformed files.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", errors.New("couldn't read this PDF; try saving it again or upload a DOCX")
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("couldn't read this PDF: %w", err)
	}
	var b strings.Builder
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		rows, err := p.GetTextByRow()
		if err != nil {
			continue
		}
		for _, row := range rows {
			var line strings.Builder
			var lastEnd float64
			for j, w := range row.Content {
				// A gap between pieces of text is a space.
				if j > 0 && w.X-lastEnd > w.FontSize*0.15 && !strings.HasSuffix(line.String(), " ") && !strings.HasPrefix(w.S, " ") {
					line.WriteByte(' ')
				}
				line.WriteString(w.S)
				lastEnd = w.X + w.W
			}
			if s := strings.TrimSpace(line.String()); s != "" {
				b.WriteString(s)
				b.WriteByte('\n')
			}
		}
		b.WriteByte('\n')
		if b.Len() > maxPDFText {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > maxPDFText {
		out = out[:maxPDFText]
	}
	return strings.ToValidUTF8(out, ""), nil
}
