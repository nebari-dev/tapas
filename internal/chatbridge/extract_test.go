package chatbridge

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// extractBridge is a bridge on home that reads PDFs with the script
// pdftotext (a shell script's body), or the real one when it is empty.
func extractBridge(t *testing.T, home, pdftotext string, timeout time.Duration) *httptest.Server {
	t.Helper()
	cfg := Config{Home: home, Sessions: t.TempDir(), ExtractTimeout: timeout, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if pdftotext != "" {
		p := filepath.Join(t.TempDir(), "pdftotext")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+pdftotext+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg.PDFToText = p
	}
	b := New(cfg)
	srv := httptest.NewServer(b.Handler())
	t.Cleanup(func() { srv.Close(); b.Close() })
	return srv
}

// put writes data to path of home, making its folders.
func put(t *testing.T, home, path string, data []byte) {
	t.Helper()
	full := filepath.Join(home, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// zipped is a zip of files, by name.
func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// extract asks srv to read path, and answers the status and the answer.
func extract(t *testing.T, srv *httptest.Server, path string) (int, ExtractResult, Error) {
	t.Helper()
	body, _ := json.Marshal(ExtractBody{Path: path})
	resp := post(t, srv.URL+"/v1/extract", string(body))
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var ok ExtractResult
	var e Error
	if resp.StatusCode == http.StatusOK {
		_ = json.Unmarshal(data, &ok)
	} else {
		_ = json.Unmarshal(data, &e)
	}
	return resp.StatusCode, ok, e
}

func readText(t *testing.T, home, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const docxBody = `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Plan</w:t></w:r></w:p>
<w:p><w:r><w:t xml:space="preserve">Sales grew </w:t></w:r><w:r><w:t>in Q3.</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>North first</w:t></w:r></w:p>
<w:tbl>
<w:tr><w:tc><w:p><w:r><w:t>Region</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Sales</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>North|East</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>120</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl>
<w:p><w:r><w:t>Line one</w:t><w:br/><w:t>line two</w:t></w:r></w:p>
</w:body></w:document>`

// A Word file's text is saved beside it as Markdown: headings, list items
// and tables kept.
func TestWordTextIsSavedBeside(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/report.docx", zipped(t, map[string]string{"word/document.xml": docxBody}))
	srv := extractBridge(t, home, "", time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/report.docx")
	if status != http.StatusOK || got.Text != "chat-uploads/c1/report.docx.md" || got.Truncated {
		t.Fatalf("extract: %d %+v %+v", status, got, e)
	}
	want := "# Plan\n\nSales grew in Q3.\n\n- North first\n\n| Region | Sales |\n| --- | --- |\n| North\\|East | 120 |\n\nLine one\nline two\n"
	if text := readText(t, home, got.Text); text != want {
		t.Fatalf("text:\n%q\nwant:\n%q", text, want)
	}
}

const workbook = `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="Sales" sheetId="1" r:id="rId1"/><sheet name="Notes" sheetId="2" r:id="rId2"/></sheets></workbook>`

const workbookRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/worksheets/sheet2.xml"/>
</Relationships>`

const sharedStrings = `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Region</t></si><si><t>Total</t></si><si><r><t>No</t></r><r><t>rth</t></r></si></sst>`

const sheet1 = `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2" t="inlineStr"><is><t>q3</t></is></c><c r="C2"><v>120.5</v></c></row>
<row r="4"><c r="A4" t="b"><v>1</v></c></row>
</sheetData></worksheet>`

const sheet2 = `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="str"><v>checked</v></c></row>
</sheetData></worksheet>`

// Each sheet of a workbook is a table under its name, cells in their
// columns, shared and inline strings read. Empty rows are left out.
func TestSheetsBecomeTables(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/sales.xlsx", zipped(t, map[string]string{
		"xl/workbook.xml": workbook, "xl/_rels/workbook.xml.rels": workbookRels, "xl/sharedStrings.xml": sharedStrings,
		"xl/worksheets/sheet1.xml": sheet1, "xl/worksheets/sheet2.xml": sheet2,
	}))
	srv := extractBridge(t, home, "", time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/sales.xlsx")
	if status != http.StatusOK {
		t.Fatalf("extract: %d %+v", status, e)
	}
	want := "## Sales\n\n| Region |  | Total |\n| --- | --- | --- |\n| North | q3 | 120.5 |\n| TRUE |  |  |\n\n## Notes\n\n| checked |\n| --- |\n"
	if text := readText(t, home, got.Text); text != want {
		t.Fatalf("text:\n%q\nwant:\n%q", text, want)
	}
}

// A PDF goes through pdftotext, from stdin, and its words are saved.
func TestPDFGoesThroughPdftotext(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/deck.pdf", []byte("%PDF-1.4 hello"))
	srv := extractBridge(t, home, `[ "$(cat)" = "%PDF-1.4 hello" ] || exit 9; printf 'Page one\n\fPage two\n'`, time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/deck.pdf")
	if status != http.StatusOK || got.Text != "chat-uploads/c1/deck.pdf.md" {
		t.Fatalf("extract: %d %+v %+v", status, got, e)
	}
	if text := readText(t, home, got.Text); text != "Page one\n\nPage two\n" {
		t.Fatalf("text %q", text)
	}
}

// With poppler installed, a real PDF is read.
func TestRealPdftotext(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not on PATH")
	}
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/one.pdf", []byte(onePagePDF))
	srv := extractBridge(t, home, "", time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/one.pdf")
	if status != http.StatusOK {
		t.Fatalf("extract: %d %+v", status, e)
	}
	if text := readText(t, home, got.Text); !strings.Contains(text, "Quarterly sales") {
		t.Fatalf("text %q", text)
	}
}

const onePagePDF = "%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n" +
	"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 300 100]/Contents 4 0 R/Resources<</Font<</F1 5 0 R>>>>>>endobj\n" +
	"4 0 obj<</Length 44>>stream\nBT /F1 18 Tf 20 40 Td (Quarterly sales) Tj ET\nendstream endobj\n" +
	"5 0 obj<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"

// A file whose text cannot be read still has its upload: the answer says
// why, and nothing is saved.
func TestUnreadableDocumentsSayWhy(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/broken.pdf", []byte("%PDF"))
	put(t, home, "chat-uploads/c1/scan.pdf", []byte("%PDF"))
	put(t, home, "chat-uploads/c1/notzip.docx", []byte("not a zip"))
	put(t, home, "chat-uploads/c1/empty.docx", zipped(t, map[string]string{"word/other.xml": "<x/>"}))
	put(t, home, "chat-uploads/c1/bomb.xlsx", zipped(t, map[string]string{
		"xl/workbook.xml": workbook, "xl/_rels/workbook.xml.rels": workbookRels,
		"xl/sharedStrings.xml": "<sst>" + strings.Repeat(" ", maxUnpacked+1) + "</sst>",
	}))
	srv := extractBridge(t, home, `cat >/dev/null; exit 1`, time.Minute)
	for _, p := range []string{"broken.pdf", "notzip.docx", "empty.docx", "bomb.xlsx"} {
		status, got, e := extract(t, srv, "chat-uploads/c1/"+p)
		if status != http.StatusUnprocessableEntity || e.Code != CodeUnreadable || e.Error == "" {
			t.Errorf("%s: %d %+v %+v", p, status, got, e)
		}
	}
	blank := extractBridge(t, home, `cat >/dev/null; printf '\n\f \n'`, time.Minute)
	if status, _, e := extract(t, blank, "chat-uploads/c1/scan.pdf"); status != http.StatusUnprocessableEntity || !strings.Contains(e.Error, "scanned") {
		t.Errorf("no text: %d %+v", status, e)
	}
	entries, _ := os.ReadDir(filepath.Join(home, "chat-uploads", "c1"))
	for _, en := range entries {
		if strings.HasSuffix(en.Name(), ".md") {
			t.Errorf("saved %s", en.Name())
		}
	}
}

// Only a document among a conversation's uploads is read: no other path,
// no link, nothing outside the home.
func TestExtractReadsOnlyUploads(t *testing.T) {
	home := t.TempDir()
	put(t, home, "notes/plan.docx", zipped(t, map[string]string{"word/document.xml": docxBody}))
	put(t, home, "chat-uploads/c1/notes.txt", []byte("hi"))
	if err := os.Symlink(filepath.Join(home, "notes", "plan.docx"), filepath.Join(home, "chat-uploads", "c1", "link.docx")); err != nil {
		t.Fatal(err)
	}
	srv := extractBridge(t, home, "", time.Minute)
	for _, p := range []string{"notes/plan.docx", "chat-uploads/c1/notes.txt", "chat-uploads/c1/link.docx", "chat-uploads/../notes/plan.docx", "/etc/passwd.pdf", "chat-uploads/c1"} {
		if status, _, e := extract(t, srv, p); status != http.StatusBadRequest || e.Code != CodeBadRequest {
			t.Errorf("%s: %d %+v", p, status, e)
		}
	}
	if status, _, e := extract(t, srv, "chat-uploads/c1/gone.pdf"); status != http.StatusNotFound || e.Code != CodeNotFound {
		t.Errorf("missing: %d %+v", status, e)
	}
}

// pdftotext is stopped at the time limit.
func TestExtractStopsAtTheTimeLimit(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/slow.pdf", []byte("%PDF"))
	srv := extractBridge(t, home, `cat >/dev/null; exec sleep 30`, 300*time.Millisecond)
	start := time.Now()
	status, _, e := extract(t, srv, "chat-uploads/c1/slow.pdf")
	if status != http.StatusUnprocessableEntity || e.Code != CodeUnreadable || !strings.Contains(e.Error, "long") {
		t.Fatalf("slow: %d %+v", status, e)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Text longer than MaxText is cut, and says so.
func TestLongTextIsCut(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/long.pdf", []byte("%PDF"))
	srv := extractBridge(t, home, `cat >/dev/null; head -c 6000000 /dev/zero | tr '\0' a`, time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/long.pdf")
	if status != http.StatusOK || !got.Truncated {
		t.Fatalf("extract: %d %+v %+v", status, got, e)
	}
	text := readText(t, home, got.Text)
	if len(text) > MaxText+200 || !strings.HasSuffix(strings.TrimSpace(text), "the rest is not read.]") {
		t.Fatalf("text of %d bytes ends %q", len(text), text[len(text)-80:])
	}
}

// The text never replaces a file: another name is taken.
func TestTextTakesAFreeName(t *testing.T) {
	home := t.TempDir()
	put(t, home, "chat-uploads/c1/report.docx", zipped(t, map[string]string{"word/document.xml": docxBody}))
	put(t, home, "chat-uploads/c1/report.docx.md", []byte("mine"))
	srv := extractBridge(t, home, "", time.Minute)
	status, got, e := extract(t, srv, "chat-uploads/c1/report.docx")
	if status != http.StatusOK || got.Text != "chat-uploads/c1/report.docx-1.md" {
		t.Fatalf("extract: %d %+v %+v", status, got, e)
	}
	if readText(t, home, "chat-uploads/c1/report.docx.md") != "mine" {
		t.Fatal("replaced a file")
	}
}
