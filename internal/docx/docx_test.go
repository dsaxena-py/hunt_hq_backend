package docx

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestText(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/document.xml")
	w.Write([]byte(`<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Ada Lovelace</w:t></w:r></w:p><w:p><w:r><w:t xml:space="preserve">Engineer </w:t></w:r><w:r><w:t>&amp; analyst</w:t></w:r></w:p></w:body></w:document>`))
	zw.Close()
	got, err := Text(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got != "Ada Lovelace\nEngineer & analyst" {
		t.Errorf("got %q", got)
	}
	if _, err := Text([]byte("not a zip")); err == nil {
		t.Error("want error for bad file")
	}
}
