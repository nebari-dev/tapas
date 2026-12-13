package chatbridge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// UploadsDir is the folder of the home that holds each conversation's
// uploads: the only files the bridge reads the text of.
const UploadsDir = "chat-uploads"

// Reading the text of a document (RouteExtract).
const (
	// MaxDocument is the largest document whose text is read.
	MaxDocument = 100 << 20
	// MaxText is the most text saved from one document; the rest is cut.
	MaxText = 4 << 20
	// maxUnpacked is the most one part of a DOCX or XLSX may unpack to.
	maxUnpacked = 32 << 20
	// maxColumns is the most columns of a sheet that are read.
	maxColumns = 200
	// pdfMemoryKiB is the most memory pdftotext may map (ulimit -v).
	pdfMemoryKiB = 2 << 20
	// extractAtOnce is how many documents are read at once.
	extractAtOnce = 2
)

// Extractable reports whether the text of a file called name is read
// (RouteExtract): a PDF, DOCX or XLSX.
func Extractable(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".pdf", ".docx", ".xlsx":
		return true
	}
	return false
}

// ExtractBody names an upload whose text is read: its path in the home,
// under UploadsDir.
type ExtractBody struct {
	Path string `json:"path"`
}

// ExtractResult is where the text was saved, beside the file, and whether
// it was cut at MaxText.
type ExtractResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Why a document's text was not read: each is a CodeUnreadable answer.
var (
	errUnreadable = errors.New("The text could not be read: the file may be damaged, protected by a password, or not what its name says.")
	errNoText     = errors.New("No text was found: the file may be scanned, or hold only pictures.")
	errSlow       = errors.New("Reading the text took too long.")
	errUnpacked   = errors.New("The file unpacks to more than Tapas reads.")
	errDocLarge   = fmt.Errorf("The file is larger than %d MiB, the most whose text is read.", MaxDocument>>20)
)

// textNote ends text cut at MaxText.
const textNote = "\n\n[Tapas saved the first 4 MiB of this text; the rest is not read.]\n"

// extract reads the text of an upload and saves it as Markdown beside it.
// It runs in the chat app's pod, as the person whose upload it is, so a
// file made to harm the reader reaches only its own uploader.
func (b *Bridge) extract(w http.ResponseWriter, r *http.Request) {
	var in ExtractBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "The body must be JSON with a path.")
		return
	}
	bad := func() {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "Only a PDF, DOCX or XLSX file among a conversation's uploads is read.")
	}
	p := in.Path
	if b.cfg.Home == "" || !filepath.IsLocal(p) || path.Clean(p) != p || !strings.HasPrefix(p, UploadsDir+"/") || !Extractable(p) {
		bad()
		return
	}
	// From the upload's own folder, as the chat app's lock keeps the home
	// itself closed, and not through a link: the file read is the one
	// uploaded.
	root, name, err := openFolder(b.cfg.Home, p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such file.")
		return
	case errors.Is(err, errLinked):
		bad()
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, CodePiFailed, "The upload's folder could not be opened.")
		return
	}
	defer root.Close()
	fi, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, CodeNotFound, "There is no such file.")
		return
	case err != nil || !fi.Mode().IsRegular():
		bad()
		return
	}
	select {
	case b.extracting <- struct{}{}:
		defer func() { <-b.extracting }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.cfg.ExtractTimeout)
	defer cancel()
	text, truncated, err := b.readText(ctx, root, name, fi.Size())
	if err == nil && strings.TrimSpace(text) == "" {
		err = errNoText
	}
	if err == nil {
		var saved string
		if saved, err = saveText(root, name, text); err == nil {
			writeJSON(w, http.StatusOK, ExtractResult{Text: path.Join(path.Dir(p), saved), Truncated: truncated})
			return
		}
		b.cfg.Log.Error("save a document's text", "err", err)
		writeError(w, http.StatusInternalServerError, CodePiFailed, "The text could not be saved.")
		return
	}
	if ctx.Err() != nil && r.Context().Err() == nil {
		err = errSlow
	}
	writeError(w, http.StatusUnprocessableEntity, CodeUnreadable, err.Error())
}

// readText is the text of document p of root, as Markdown, cut at MaxText.
func (b *Bridge) readText(ctx context.Context, root *os.Root, p string, size int64) (string, bool, error) {
	if size > MaxDocument {
		return "", false, errDocLarge
	}
	f, err := root.Open(p)
	if err != nil {
		return "", false, errUnreadable
	}
	defer f.Close()
	out := &capped{}
	switch strings.ToLower(path.Ext(p)) {
	case ".pdf":
		err = b.pdfText(ctx, f, out)
	case ".docx":
		err = officeText(ctx, f, size, out, docxText)
	default:
		err = officeText(ctx, f, size, out, xlsxText)
	}
	if errors.Is(err, errFull) {
		return out.String() + textNote, true, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", false, errSlow
		}
		return "", false, err
	}
	return out.String(), false, nil
}

// errFull stops reading once MaxText is saved.
var errFull = errors.New("text full")

// capped holds at most MaxText bytes, cut at a line where it can be.
type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	room := MaxText - c.Len()
	if len(p) <= room {
		return c.Buffer.Write(p)
	}
	keep := p[:room]
	if i := bytes.LastIndexByte(keep, '\n'); i > 0 {
		keep = keep[:i+1]
	}
	c.Buffer.Write(keep)
	return len(keep), errFull
}

// pdfText runs pdftotext on f, from stdin, with a memory limit, and
// writes its text to out, a page break as a blank line.
func (b *Bridge) pdfText(ctx context.Context, f io.Reader, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "sh", "-c",
		`ulimit -v `+strconv.Itoa(pdfMemoryKiB)+` 2>/dev/null; exec "$0" -q -enc UTF-8 - -`, b.cfg.PDFToText)
	cmd.Stdin = f
	cmd.WaitDelay = 2 * time.Second
	ownGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errUnreadable
	}
	if err := cmd.Start(); err != nil {
		b.cfg.Log.Error("start pdftotext", "err", err)
		return errUnreadable
	}
	_, copyErr := io.Copy(&pageBreaks{out}, stdout)
	if copyErr != nil {
		// Full: pdftotext is stopped, its error does not count.
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return copyErr
	}
	if err := cmd.Wait(); err != nil {
		return errUnreadable
	}
	return nil
}

// pageBreaks writes form feeds, pdftotext's page breaks, as line breaks.
type pageBreaks struct{ w io.Writer }

func (p *pageBreaks) Write(b []byte) (int, error) {
	if _, err := p.w.Write(bytes.ReplaceAll(b, []byte{'\f'}, []byte{'\n'})); err != nil {
		return 0, err
	}
	return len(b), nil
}

// officeText opens f, a zip of size bytes, and has read write its text to out.
func officeText(ctx context.Context, f io.ReaderAt, size int64, out io.Writer, read func(context.Context, *zip.Reader, io.Writer) error) error {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return errUnreadable
	}
	return read(ctx, z, out)
}

// part opens the part called name of z, unpacking at most maxUnpacked
// bytes; nil when there is none.
func part(z *zip.Reader, name string) (*xml.Decoder, func(), error) {
	for _, zf := range z.File {
		if zf.Name != name {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, nil, errUnreadable
		}
		d := xml.NewDecoder(&unpackLimit{r: rc, left: maxUnpacked})
		d.Strict = false
		return d, func() { rc.Close() }, nil
	}
	return nil, func() {}, nil
}

// unpackLimit fails a read past left bytes with errUnpacked.
type unpackLimit struct {
	r    io.Reader
	left int64
}

func (u *unpackLimit) Read(p []byte) (int, error) {
	if u.left <= 0 {
		return 0, errUnpacked
	}
	if int64(len(p)) > u.left {
		p = p[:u.left]
	}
	n, err := u.r.Read(p)
	u.left -= int64(n)
	return n, err
}

// tokens calls each for every token of d, checking ctx as it goes.
func tokens(ctx context.Context, d *xml.Decoder, each func(xml.Token) error) error {
	for i := 0; ; i++ {
		if i%4096 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if errors.Is(err, errUnpacked) {
				return errUnpacked
			}
			return errUnreadable
		}
		if err := each(tok); err != nil {
			return err
		}
	}
}

// attr is the value of the attribute local of e, in any namespace.
func attr(e xml.StartElement, local string) string {
	for _, a := range e.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// cell is s made safe for a Markdown table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}

// tableRow is a Markdown table row of cells.
func tableRow(cells []string) string {
	return "| " + strings.Join(cells, " | ") + " |\n"
}

// separator is the line under a Markdown table's first row.
func separator(n int) string {
	return tableRow(strings.Split(strings.Repeat("---,", n)[:4*n-1], ","))
}

// docxText writes the text of a Word document: a paragraph each, headings
// as #, list items as -, tables as Markdown tables.
func docxText(ctx context.Context, z *zip.Reader, out io.Writer) error {
	d, done, err := part(z, "word/document.xml")
	if err != nil {
		return err
	}
	defer done()
	if d == nil {
		return errUnreadable
	}
	var (
		para, cellText, table strings.Builder
		prefix                string
		inText, inCell        bool
		tableDepth, tableRows int
		blocks                int
		row                   []string
	)
	// block writes s, a blank line before all but the first.
	block := func(s string) error {
		if blocks > 0 {
			s = "\n" + s
		}
		blocks++
		_, err := io.WriteString(out, s)
		return err
	}
	return tokens(ctx, d, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				para.Reset()
				prefix = ""
			case "pStyle":
				prefix = headingPrefix(attr(t, "val"))
			case "numPr":
				if prefix == "" {
					prefix = "- "
				}
			case "t":
				inText = true
			case "tab":
				para.WriteString("\t")
			case "br", "cr":
				para.WriteString("\n")
			case "tbl":
				tableDepth++
				if tableDepth == 1 {
					table.Reset()
					tableRows = 0
				}
			case "tr":
				if tableDepth == 1 {
					row = row[:0]
				}
			case "tc":
				if tableDepth == 1 {
					inCell = true
					cellText.Reset()
				}
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				text := strings.TrimRight(para.String(), " \t\n")
				if tableDepth > 0 {
					if inCell && text != "" {
						if cellText.Len() > 0 {
							cellText.WriteString(" ")
						}
						cellText.WriteString(text)
					}
					return nil
				}
				if strings.TrimSpace(text) == "" {
					return nil
				}
				return block(prefix + text + "\n")
			case "tc":
				if tableDepth == 1 && inCell {
					row = append(row, cell(cellText.String()))
					inCell = false
				}
			case "tr":
				if tableDepth == 1 {
					table.WriteString(tableRow(row))
					if tableRows == 0 {
						table.WriteString(separator(len(row)))
					}
					tableRows++
				}
			case "tbl":
				tableDepth--
				if tableDepth == 0 && tableRows > 0 {
					return block(table.String())
				}
			}
		}
		return nil
	})
}

// headingPrefix is the Markdown that starts a paragraph of Word style
// style: Title and Heading1 to Heading6 as # to ######.
func headingPrefix(style string) string {
	s := strings.ToLower(style)
	if s == "title" {
		return "# "
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(s, "heading")); err == nil && strings.HasPrefix(s, "heading") && n >= 1 && n <= 6 {
		return strings.Repeat("#", n) + " "
	}
	return ""
}

// xlsxText writes each sheet of a workbook as a Markdown table under a
// heading of its name. Numbers are as stored, so a date is its serial
// number.
func xlsxText(ctx context.Context, z *zip.Reader, out io.Writer) error {
	sheets, err := xlsxSheets(ctx, z)
	if err != nil {
		return err
	}
	if len(sheets) == 0 {
		return errUnreadable
	}
	shared, err := xlsxShared(ctx, z)
	if err != nil {
		return err
	}
	for i, s := range sheets {
		rows, width, err := xlsxRows(ctx, z, s.part, shared)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		head := "## " + cell(s.name) + "\n\n"
		if i > 0 {
			head = "\n" + head
		}
		if _, err := io.WriteString(out, head); err != nil {
			return err
		}
		for j, r := range rows {
			for len(r) < width {
				r = append(r, "")
			}
			line := tableRow(r)
			if j == 0 {
				line += separator(width)
			}
			if _, err := io.WriteString(out, line); err != nil {
				return err
			}
		}
	}
	return nil
}

type xlsxSheet struct{ name, part string }

// xlsxSheets are the workbook's sheets, in order, with the part each is in.
func xlsxSheets(ctx context.Context, z *zip.Reader) ([]xlsxSheet, error) {
	rels := map[string]string{}
	d, done, err := part(z, "xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	if d != nil {
		err = tokens(ctx, d, func(tok xml.Token) error {
			if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "Relationship" {
				target := attr(t, "Target")
				if strings.HasPrefix(target, "/") {
					target = strings.TrimPrefix(target, "/")
				} else {
					target = path.Join("xl", target)
				}
				rels[attr(t, "Id")] = target
			}
			return nil
		})
	}
	done()
	if err != nil {
		return nil, err
	}
	d, done, err = part(z, "xl/workbook.xml")
	if err != nil || d == nil {
		done()
		return nil, errUnreadable
	}
	defer done()
	var sheets []xlsxSheet
	err = tokens(ctx, d, func(tok xml.Token) error {
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "sheet" {
			if p, ok := rels[attr(t, "id")]; ok {
				sheets = append(sheets, xlsxSheet{name: attr(t, "name"), part: p})
			}
		}
		return nil
	})
	return sheets, err
}

// xlsxShared is the workbook's shared strings, by index.
func xlsxShared(ctx context.Context, z *zip.Reader) ([]string, error) {
	d, done, err := part(z, "xl/sharedStrings.xml")
	if err != nil || d == nil {
		done()
		return nil, err
	}
	defer done()
	var (
		out    []string
		cur    strings.Builder
		inText bool
	)
	err = tokens(ctx, d, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				cur.Reset()
			case "t":
				inText = true
			}
		case xml.CharData:
			if inText {
				cur.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "si":
				out = append(out, cur.String())
			}
		}
		return nil
	})
	return out, err
}

// xlsxRows are the rows of the sheet in part that hold a value, each its
// cells by column, and the widest row's width.
func xlsxRows(ctx context.Context, z *zip.Reader, name string, shared []string) ([][]string, int, error) {
	d, done, err := part(z, name)
	if err != nil || d == nil {
		done()
		return nil, 0, err
	}
	defer done()
	var (
		rows       [][]string
		row        []string
		width      int
		col        int
		kind, val  string
		inValue    bool
		value      strings.Builder
		cellFilled bool
	)
	err = tokens(ctx, d, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row, col = nil, 0
			case "c":
				if ref := attr(t, "r"); ref != "" {
					col = columnOf(ref)
				}
				kind, val, cellFilled = attr(t, "t"), "", false
			case "v", "t":
				inValue = true
				value.Reset()
			}
		case xml.CharData:
			if inValue {
				value.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inValue = false
				val += value.String()
				cellFilled = true
			case "c":
				if cellFilled && col < maxColumns {
					v := cellValue(kind, val, shared)
					for len(row) < col {
						row = append(row, "")
					}
					row = append(row, cell(v))
				}
				col++
			case "row":
				if strings.Join(row, "") != "" {
					rows = append(rows, row)
					width = max(width, len(row))
				}
			}
		}
		return nil
	})
	return rows, width, err
}

// columnOf is the column, from 0, of a cell reference such as AB12.
func columnOf(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A'+1)
		if n > maxColumns {
			return maxColumns
		}
	}
	return n - 1
}

// cellValue is what a cell of type kind holding v shows.
func cellValue(kind, v string, shared []string) string {
	switch kind {
	case "s":
		if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < len(shared) {
			return shared[i]
		}
		return ""
	case "b":
		if v == "1" {
			return "TRUE"
		}
		return "FALSE"
	}
	return v
}

// saveText saves text beside the file at p, as p.md, or p-1.md and so on
// when that is taken, and answers where.
func saveText(root *os.Root, p, text string) (string, error) {
	for i := 0; i < 100; i++ {
		name := p + ".md"
		if i > 0 {
			name = p + "-" + strconv.Itoa(i) + ".md"
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := io.WriteString(f, text); err != nil {
			f.Close()
			_ = root.Remove(name)
			return "", err
		}
		return name, f.Close()
	}
	return "", errors.New("no free name for the text")
}
