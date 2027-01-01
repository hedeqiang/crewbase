package attachments

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// minimalPDF builds a one-page PDF with the given text and a correct xref.
func minimalPDF(text string) []byte {
	stream := fmt.Sprintf("BT /F1 12 Tf 72 712 Td (%s) Tj ET", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

func TestExtractOffice(t *testing.T) {
	docx := zipOf(t, map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body>
		<w:p><w:r><w:t>季度报告</w:t></w:r></w:p><w:p><w:r><w:t>收入</w:t><w:tab/><w:t>120</w:t></w:r></w:p></w:body></w:document>`})
	got, ok, err := Extract("r.docx", mimeDOCX, docx)
	if err != nil || !ok || got != "季度报告\n收入\t120" {
		t.Fatalf("docx = %q %v %v", got, ok, err)
	}
	pptx := zipOf(t, map[string]string{
		"ppt/slides/slide2.xml":  `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>第二页</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide10.xml": `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>第十页</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide1.xml":  `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>标题</a:t></a:r></a:p></p:sld>`,
	})
	got, _, _ = Extract("d.pptx", mimePPTX, pptx)
	if !strings.Contains(got, "## 幻灯片 1\n标题") || strings.Index(got, "第二页") > strings.Index(got, "第十页") {
		t.Fatalf("pptx order = %q", got)
	}
	xlsx := zipOf(t, map[string]string{
		"xl/workbook.xml":          `<workbook><sheets><sheet name="销售"/></sheets></workbook>`,
		"xl/sharedStrings.xml":     `<sst><si><t>地区</t></si><si><r><t>华</t></r><r><t>东</t></r></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="C1"><v>42</v></c></row><row><c r="A2" t="s"><v>1</v></c><c r="B2" t="inlineStr"><is><t>x</t></is></c></row></sheetData></worksheet>`,
	})
	got, _, _ = Extract("s.xlsx", mimeXLSX, xlsx)
	if got != "## 销售\n地区\t\t42\n华东\tx" {
		t.Fatalf("xlsx = %q", got)
	}
	if _, ok, _ := Extract("bad.docx", mimeDOCX, []byte("not a zip")); ok {
		t.Fatal("broken docx must not extract")
	}
}

func TestExtractPDF(t *testing.T) {
	got, ok, err := Extract("a.pdf", "application/pdf", minimalPDF("Hello Crewbase"))
	if err != nil || !ok || !strings.Contains(got, "Hello Crewbase") {
		t.Fatalf("pdf = %q %v %v", got, ok, err)
	}
	if _, ok, _ := Extract("b.pdf", "application/pdf", []byte("%PDF-1.4 garbage")); ok {
		t.Fatal("garbage pdf must not extract")
	}

	// Verify ToUnicode CMap decoding (CJK + Latin) and multi-page formatting.
	cmap := "/CIDInit /ProcSet findresource begin 12 dict begin begincmap " +
		"/CMapName /Test def 1 begincodespacerange <0001> <0004> endcodespacerange " +
		"2 beginbfchar <0001> <4E2D> <0002> <6587> endbfchar endcmap CMapName currentdict /CMap defineresource pop end end"
	cjkStream := "BT /F1 12 Tf 72 712 Td <00010002> Tj ET"
	page2Stream := "BT /F2 12 Tf 72 712 Td (Page Two) Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 7 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cjkStream), cjkStream),
		"<< /Type /Font /Subtype /Type0 /BaseFont /TestCJK /Encoding /Identity-H /ToUnicode 6 0 R /DescendantFonts [<< /Type /Font /Subtype /CIDFontType2 /BaseFont /TestCJK >>] >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap),
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 8 0 R /Resources << /Font << /F2 9 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page2Stream), page2Stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)

	got, ok, err = Extract("cjk.pdf", "application/pdf", b.Bytes())
	if err != nil || !ok || !strings.Contains(got, "中文") || !strings.Contains(got, "第 1 页") || !strings.Contains(got, "Page Two") {
		t.Fatalf("multipage/CJK pdf = %q ok=%v err=%v", got, ok, err)
	}

	// Malformed / truncated PDFs must return cleanly without panicking.
	for _, bad := range [][]byte{
		{},
		[]byte("%PDF-1.7\n%%EOF"),
		[]byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 1 0 R >>\nendobj\nxref\n0 2\n0000000000 65535 f \n0000000009 00000 n \ntrailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n60\n%%EOF"),
	} {
		_, _, _ = Extract("malformed.pdf", "application/pdf", bad)
	}
}

func TestMimeOf(t *testing.T) {
	p := pngBytes(t)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"a.png", p, "image/png"},
		{"a.jpg", p, "image/png"},                                  // the bytes win for images
		{"evil.png", []byte("<html>"), "application/octet-stream"}, // not an image
		{"x.pdf", []byte("hello"), "application/octet-stream"},
		{"x.pdf", minimalPDF("x"), "application/pdf"},
		{"notes", []byte("plain words"), "text/plain"},
		{"a.svg", []byte("<svg/>"), "image/svg+xml"},
		{"r.DOCX", []byte("PK"), mimeDOCX},
	}
	for _, c := range cases {
		if got := MimeOf(c.name, c.data); got != c.want {
			t.Errorf("MimeOf(%s) = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestSaveAndResolve(t *testing.T) {
	ws := t.TempDir()
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	a, err := Save(ws, "../../报告.md", []byte("# hi"), now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != "uploads/2026-11-15/报告.md" || a.Mime != "text/markdown" || a.Size != 4 || len(a.SHA256) != 64 {
		t.Fatalf("saved %+v", a)
	}
	same, _ := Save(ws, "报告.md", []byte("# hi"), now)
	if same.Path != a.Path {
		t.Fatalf("identical file should be reused: %s", same.Path)
	}
	other, _ := Save(ws, "报告.md", []byte("# other"), now)
	if other.Path != "uploads/2026-11-15/报告 (1).md" {
		t.Fatalf("name clash: %s", other.Path)
	}
	if _, err := Save(ws, "big.bin", make([]byte, MaxFileBytes+1), now); err == nil {
		t.Fatal("oversized upload accepted")
	}

	got, err := Resolve(ws, a.Path, "报告.md")
	if err != nil || got.SHA256 != a.SHA256 || got.Mime != "text/markdown" {
		t.Fatalf("resolve %+v %v", got, err)
	}
	os.WriteFile(filepath.Join(ws, "secret.txt"), []byte("x"), 0o644)
	for _, bad := range []string{"secret.txt", "uploads/../secret.txt", "../x", "/etc/passwd", "uploads/2026-11-15/missing"} {
		if _, err := Resolve(ws, bad, ""); err == nil {
			t.Errorf("Resolve(%q) accepted", bad)
		}
	}
	// a symlink out of the workspace is refused
	outside := filepath.Join(t.TempDir(), "o.txt")
	os.WriteFile(outside, []byte("outside"), 0o644)
	os.Symlink(outside, filepath.Join(ws, "uploads", "2026-11-15", "link.txt"))
	if _, err := Resolve(ws, "uploads/2026-11-15/link.txt", ""); err == nil {
		t.Fatal("symlink escape accepted")
	}
	// backslash traversal out of uploads/ into workspace root must be rejected
	os.WriteFile(filepath.Join(ws, "secret.txt"), []byte("top-secret"), 0o644)
	for _, bad := range []string{`uploads/..\secret.txt`, `uploads\..\secret.txt`, `uploads/2026-11-15/..\..\secret.txt`} {
		if _, err := Resolve(ws, bad, ""); err == nil {
			t.Fatalf("backslash traversal accepted: %q", bad)
		}
	}
	// symlink inside uploads/ pointing to workspace root (outside uploads/) must be rejected
	os.Symlink(filepath.Join(ws, "secret.txt"), filepath.Join(ws, "uploads", "2026-11-15", "ws-link.txt"))
	if _, err := Resolve(ws, "uploads/2026-11-15/ws-link.txt", ""); err == nil {
		t.Fatal("symlink leaving uploads/ accepted")
	}
}

type fakeAdapter struct {
	llm.Adapter
	accept map[string]bool
}

func (f fakeAdapter) AcceptsFile(_, mime string) bool { return f.accept[mime] }

func TestHydrate(t *testing.T) {
	ws := t.TempDir()
	now := time.Now()
	img, _ := Save(ws, "pic.png", pngBytes(t), now)
	doc, _ := Save(ws, "notes.txt", []byte("line one\nline two"), now)
	pdfA, _ := Save(ws, "a.pdf", minimalPDF("Native PDF"), now)
	gone := llm.Attachment{Path: "uploads/x/gone.txt", Name: "gone.txt", Mime: "text/plain"}
	orig := []llm.Part{{Type: "text", Text: "看看"}}
	for _, at := range []llm.Attachment{img, doc, pdfA, gone} {
		at := at
		orig = append(orig, llm.Part{Type: llm.PartAttachment, Attachment: &at})
	}
	mk := func() llm.Request {
		parts := append([]llm.Part(nil), orig...)
		return llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: parts}}}
	}
	s := NewService()

	// a text-only model: image becomes a note, documents become text
	req := mk()
	s.Hydrate(context.Background(), ws, fakeAdapter{}, "m", &req)
	ps := req.Messages[0].Parts
	if ps[1].Attachment.Data != nil || !strings.Contains(ps[1].Attachment.Text, "cannot view images") {
		t.Fatalf("image for text model: %+v", ps[1].Attachment)
	}
	if !strings.Contains(ps[2].Attachment.Text, "line two") || !strings.Contains(ps[2].Attachment.Text, doc.Path) {
		t.Fatalf("text doc: %q", ps[2].Attachment.Text)
	}
	if !strings.Contains(ps[3].Attachment.Text, "Native PDF") {
		t.Fatalf("pdf text: %q", ps[3].Attachment.Text)
	}
	if !strings.Contains(ps[4].Attachment.Text, "no longer in the workspace") {
		t.Fatalf("missing file: %q", ps[4].Attachment.Text)
	}
	if orig[1].Attachment.Text != "" {
		t.Fatal("hydrate wrote into the shared attachment")
	}

	// a vision + PDF model: bytes, short labels, Alt kept for fallback
	req = mk()
	s.Hydrate(context.Background(), ws, fakeAdapter{accept: map[string]bool{"image/png": true, "application/pdf": true}}, "m", &req)
	ps = req.Messages[0].Parts
	if len(ps[1].Attachment.Data) == 0 || len(ps[3].Attachment.Data) == 0 {
		t.Fatal("native files not loaded")
	}
	if strings.Contains(ps[3].Attachment.Text, "Native PDF") || !strings.Contains(ps[3].Attachment.Alt, "Native PDF") {
		t.Fatalf("native pdf label %q alt %q", ps[3].Attachment.Text, ps[3].Attachment.Alt)
	}
	if ps[2].Attachment.Data != nil {
		t.Fatal("text file should not be sent as bytes")
	}
	est := llm.EstimateRequest(req)
	if est < 1600 {
		t.Fatalf("estimate ignores attachments: %d", est)
	}
}

func TestClipLongText(t *testing.T) {
	ws := t.TempDir()
	long := strings.Repeat("字", MaxTextRunes+10)
	at, _ := Save(ws, "long.txt", []byte(long), time.Now())
	req := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartAttachment, Attachment: &at}}}}}
	NewService().Hydrate(context.Background(), ws, fakeAdapter{}, "m", &req)
	txt := req.Messages[0].Parts[0].Attachment.Text
	if !strings.Contains(txt, "Content truncated") || strings.Count(txt, "字") > MaxTextRunes+20 {
		t.Fatal("long text not clipped")
	}
}

type fakeOCR struct {
	on    bool
	calls int
	fail  bool
}

func (f *fakeOCR) OCRAvailable(context.Context) bool { return f.on }
func (f *fakeOCR) Recognize(_ context.Context, name, mime string, _ []byte) (string, error) {
	f.calls++
	if f.fail {
		return "", fmt.Errorf("service busy")
	}
	return "识别：" + name + " " + mime, nil
}

func TestOCRFallback(t *testing.T) {
	ws := t.TempDir()
	now := time.Now()
	img, _ := Save(ws, "receipt.png", pngBytes(t), now)
	scan, _ := Save(ws, "scan.pdf", minimalPDF(""), now)
	text, _ := Save(ws, "a.pdf", minimalPDF("This PDF has a perfectly good text layer already."), now)
	parts := []llm.Part{}
	for _, at := range []llm.Attachment{img, scan, text} {
		at := at
		parts = append(parts, llm.Part{Type: llm.PartAttachment, Attachment: &at})
	}
	mk := func() llm.Request {
		return llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: append([]llm.Part(nil), parts...)}}}
	}
	o := &fakeOCR{on: true}
	s := NewService()
	s.OCR = func() OCR { return o }

	req := mk()
	s.Hydrate(context.Background(), ws, fakeAdapter{}, "m", &req)
	ps := req.Messages[0].Parts
	if !strings.Contains(ps[0].Attachment.Text, "识别：receipt.png image/png") || !strings.Contains(ps[0].Attachment.Text, "OCR") {
		t.Fatalf("image: %q", ps[0].Attachment.Text)
	}
	if !strings.Contains(ps[1].Attachment.Text, "识别：scan.pdf") {
		t.Fatalf("scanned pdf: %q", ps[1].Attachment.Text)
	}
	if strings.Contains(ps[2].Attachment.Text, "识别") || o.calls != 2 {
		t.Fatalf("text pdf went to OCR (calls %d): %q", o.calls, ps[2].Attachment.Text)
	}
	// cached on disk: the next turn (and a restart) does not recognize again
	s2 := NewService()
	s2.OCR = func() OCR { return o }
	req = mk()
	s2.Hydrate(context.Background(), ws, fakeAdapter{}, "m", &req)
	if o.calls != 2 || !strings.Contains(req.Messages[0].Parts[0].Attachment.Text, "识别") {
		t.Fatalf("cache: calls %d", o.calls)
	}
	// vision models see the image themselves
	o.calls = 0
	os.RemoveAll(filepath.Join(ws, "uploads", ".ocr"))
	req = mk()
	s.Hydrate(context.Background(), ws, fakeAdapter{accept: map[string]bool{"image/png": true}}, "m", &req)
	if o.calls != 1 { // only the scanned PDF
		t.Fatalf("vision model image went to OCR: %d", o.calls)
	}
	// failures are not retried every turn; no key = not called
	ws2 := t.TempDir()
	img2, _ := Save(ws2, "x.png", pngBytes(t), now)
	f := &fakeOCR{on: true, fail: true}
	s3 := NewService()
	s3.OCR = func() OCR { return f }
	for range 3 {
		r := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartAttachment, Attachment: &img2}}}}}
		s3.Hydrate(context.Background(), ws2, fakeAdapter{}, "m", &r)
		if !strings.Contains(r.Messages[0].Parts[0].Attachment.Text, "cannot view images") {
			t.Fatal("failure text")
		}
	}
	if f.calls != 1 {
		t.Fatalf("failed OCR retried: %d", f.calls)
	}
	off := &fakeOCR{}
	s3.OCR = func() OCR { return off }
	img3, _ := Save(ws2, "y.png", append(pngBytes(t), 0), now)
	r := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartAttachment, Attachment: &img3}}}}}
	s3.Hydrate(context.Background(), ws2, fakeAdapter{}, "m", &r)
	if off.calls != 0 {
		t.Fatal("OCR called without a key")
	}
}
